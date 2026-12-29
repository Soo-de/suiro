package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Account numbers are the documentation's.
const (
	testCloudAccount = "123456789012"
	testCloudRole    = "arn:aws:iam::" + testCloudAccount + ":role/suiro-role-marker"
)

// testCloudEnv puts the process outside any cluster and keeps the SDK away
// from the machine's files, keys and instance metadata.
func testCloudEnv(t *testing.T) {
	t.Helper()
	none := filepath.Join(t.TempDir(), "absent")
	for key, value := range map[string]string{
		"KUBERNETES_SERVICE_HOST": "", "KUBERNETES_SERVICE_PORT": "",
		"AWS_REGION": "", "AWS_DEFAULT_REGION": "", "AWS_PROFILE": "",
		"AWS_ACCESS_KEY_ID": "", "AWS_SECRET_ACCESS_KEY": "", "AWS_SESSION_TOKEN": "",
		"AWS_CONFIG_FILE": none, "AWS_SHARED_CREDENTIALS_FILE": none,
		"AWS_EC2_METADATA_DISABLED": "true", "AWS_ENDPOINT_URL": "",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI": "", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "",
		"AWS_WEB_IDENTITY_TOKEN_FILE": "", "AWS_ROLE_ARN": "",
	} {
		t.Setenv(key, value)
	}
}

func testCloudConfig() config.CloudCollector {
	return config.CloudCollector{
		Limits:       config.Limits{ObjectLimit: 1000, MessageLimit: testGRPCLimit},
		GRPCAddr:     "127.0.0.1:0",
		ReadTimeout:  10 * time.Second,
		PollInterval: 30 * time.Second,
		Heartbeat:    time.Second,
		ReadWorkers:  2,
	}
}

// testCloudRun starts the program and returns its address and a func that
// cancels it and wants nil.
func testCloudRun(t *testing.T, cfg config.CloudCollector, logs *testLogBuf) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- RunCloudCollector(ctx, cfg, testNewLogger(logs)) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("RunCloudCollector = %v, want nil", err)
				}
			case <-time.After(15 * time.Second):
				t.Error("RunCloudCollector did not return")
			}
		})
	}
	t.Cleanup(stop)
	addr, _ := logs.waitFor(t, "serving")["addr"].(string)
	return addr, stop
}

// testCloudSettled reads statuses until every id left "connecting".
func testCloudSettled(t *testing.T, w *testGitWatching, ids ...model.SourceID) map[model.SourceID]model.SourceStatus {
	t.Helper()
	last := map[model.SourceID]model.SourceStatus{}
	for {
		s := w.next(t)
		if s.State != model.SourceConnecting {
			last[s.Source] = s
		}
		if !slices.ContainsFunc(ids, func(id model.SourceID) bool { _, ok := last[id]; return !ok }) {
			return last
		}
	}
}

func testCloudClusterSource() model.Source {
	return model.Source{ID: "cluster/lab", Kind: model.SourceCluster, Environment: "lab", Cluster: &model.ClusterSource{}}
}

// Criterion 39.
func TestRunCloudCollectorServesAndStops(t *testing.T) {
	testCloudEnv(t)
	logs := &testLogBuf{}
	addr, stop := testCloudRun(t, testCloudConfig(), logs)
	if !slices.ContainsFunc(logs.lines(t), func(l map[string]any) bool { return l["level"] == "WARN" }) {
		t.Error("no warning outside a cluster")
	}

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, svc := range []string{"", "suiro.v1.CollectorService"} {
		resp, err := grpc_health_v1.NewHealthClient(conn).Check(context.Background(), &grpc_health_v1.HealthCheckRequest{Service: svc})
		if err != nil || resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			t.Errorf("health %q = %v, %v, want SERVING", svc, resp.GetStatus(), err)
		}
	}
	client := testGitCollectorClient(t, addr)
	if _, err := client.GetSnapshot(context.Background(), model.ReadKey{Source: "cluster/lab"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot = %v, want ErrUnknownSource", err)
	}
	w := testGitStartWatch(t, client, []model.Source{testCloudClusterSource()})
	s := testCloudSettled(t, w, "cluster/lab")["cluster/lab"]
	if s.State != model.SourceReadError || s.Message != "cloudcollector: not running in a Kubernetes cluster" {
		t.Errorf("cluster status = %+v, want read-error, not running in a cluster", s)
	}
	stop()
	wantRefused(t, addr)
}

// testCloudCall is one request the fake AWS endpoint got.
type testCloudCall struct{ service, action, key, role string }

// testCloudAWS answers AssumeRole with keys of its own and denies every read,
// unless vpc is set.
type testCloudAWS struct {
	vpc bool // answer reads: a VPC with two subnets and nothing else

	mu    sync.Mutex
	calls []testCloudCall
}

func (f *testCloudAWS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	params, _ := url.ParseQuery(string(raw))
	// Signature Version 4: "Credential=<key ID>/<date>/<region>/<service>/aws4_request".
	_, signed, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
	scope := strings.Split(strings.Split(signed, ",")[0], "/")
	call := testCloudCall{action: params.Get("Action"), key: scope[0], role: params.Get("RoleArn")}
	if len(scope) > 3 {
		call.service = scope[3]
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/xml")
	if call.service == "sts" {
		_, _ = io.WriteString(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials>`+
			"<AccessKeyId>"+strings.Repeat("Q", 20)+"</AccessKeyId><SecretAccessKey>"+strings.Repeat("q", 40)+"</SecretAccessKey>"+
			"<SessionToken>session</SessionToken><Expiration>"+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+"</Expiration>"+
			"</Credentials></AssumeRoleResult></AssumeRoleResponse>")
		return
	}
	if f.vpc {
		_, _ = io.WriteString(w, testCloudVPCAnswer(call.service, params))
		return
	}
	w.WriteHeader(http.StatusForbidden)
	body := "<Error><Code>AccessDenied</Code><Message>SENTINEL " + testCloudRole + "</Message></Error>"
	if call.service == "ec2" {
		_, _ = io.WriteString(w, "<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>SENTINEL "+
			testCloudRole+"</Message></Error></Errors></Response>")
		return
	}
	_, _ = io.WriteString(w, "<ErrorResponse>"+body+"</ErrorResponse>")
}

// testCloudVPCAnswer is an answer of the EC2 or RDS query protocol.
func testCloudVPCAnswer(service string, params url.Values) string {
	action := params.Get("Action")
	if service == "rds" {
		return "<" + action + "Response><" + action + "Result><DBInstances></DBInstances></" + action + "Result></" + action + "Response>"
	}
	set := map[string]string{
		"DescribeVpcs": "vpcSet", "DescribeSubnets": "subnetSet", "DescribeRouteTables": "routeTableSet",
		"DescribeSecurityGroups": "securityGroupInfo", "DescribeNetworkAcls": "networkAclSet",
		"DescribeNetworkInterfaces": "networkInterfaceSet", "DescribeNatGateways": "natGatewaySet",
		"DescribeInstances": "reservationSet",
	}[action]
	vpc := "<vpcId>" + params.Get("Filter.1.Value.1") + "</vpcId>"
	items := ""
	switch action {
	case "DescribeVpcs":
		items = "<item>" + vpc + "<cidrBlock>10.0.0.0/16</cidrBlock></item>"
	case "DescribeSubnets":
		items = "<item><subnetId>subnet-0a</subnetId>" + vpc + "</item><item><subnetId>subnet-0b</subnetId>" + vpc + "</item>"
	}
	return "<" + action + "Response><requestId>r</requestId><" + set + ">" + items + "</" + set + "></" + action + "Response>"
}

// The object limit setting reaches the program's reads.
func TestRunCloudCollectorObjectLimit(t *testing.T) {
	for _, c := range []struct {
		name           string
		limit, objects int
		problems       []model.Problem
	}{
		{"within the limit", 3, 3, nil},
		{"over the limit", 2, 0, []model.Problem{{
			Reason: model.ReasonSnapshotLimit, Subject: "aws/lab",
			Message: "more objects than the snapshot object limit",
		}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			testCloudEnv(t)
			srv := httptest.NewServer(&testCloudAWS{vpc: true})
			t.Cleanup(srv.Close)
			t.Setenv("AWS_ENDPOINT_URL", srv.URL)
			t.Setenv("AWS_REGION", "eu-central-1")
			t.Setenv("AWS_ACCESS_KEY_ID", strings.Repeat("P", 20))
			t.Setenv("AWS_SECRET_ACCESS_KEY", strings.Repeat("p", 40))
			cfg := testCloudConfig()
			cfg.ObjectLimit = c.limit
			addr, _ := testCloudRun(t, cfg, &testLogBuf{})

			client := testGitCollectorClient(t, addr)
			w := testGitStartWatch(t, client, []model.Source{{
				ID: "aws/lab", Kind: model.SourceAWS, Environment: "lab",
				AWS: &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-0aaa"},
			}})
			s := testCloudSettled(t, w, "aws/lab")["aws/lab"]
			if s.State != model.SourceConnected || len(s.Reads) != 1 {
				t.Fatalf("status = %+v, want connected with one read", s)
			}
			snap, err := client.GetSnapshot(context.Background(), model.ReadKey{Source: "aws/lab"})
			if err != nil {
				t.Fatalf("GetSnapshot: %v", err)
			}
			if len(snap.Objects) != c.objects || !slices.Equal(snap.Problems, c.problems) {
				t.Errorf("%d objects, problems %+v, want %d and %+v", len(snap.Objects), snap.Problems, c.objects, c.problems)
			}
		})
	}
}

// Criteria 8 and 19 through the program: the roles file picks the identity by
// environment, from the SDK's injected settings.
func TestRunCloudCollectorIdentityByEnvironment(t *testing.T) {
	testCloudEnv(t)
	fake := &testCloudAWS{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	podKey := strings.Repeat("P", 20)
	t.Setenv("AWS_ENDPOINT_URL", srv.URL)
	t.Setenv("AWS_REGION", "eu-central-1")
	t.Setenv("AWS_ACCESS_KEY_ID", podKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", strings.Repeat("p", 40))

	cfg := testCloudConfig()
	cfg.AWSRolesFile = testLiveWriteFile(t, "roles.yaml", "prod: "+testCloudRole+"\n")
	logs := &testLogBuf{}
	addr, _ := testCloudRun(t, cfg, logs)

	source := func(env string) model.Source {
		return model.Source{
			ID: model.SourceID("aws/" + env), Kind: model.SourceAWS, Environment: env,
			AWS: &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-" + env},
		}
	}
	for env, wantKey := range map[string]string{"prod": strings.Repeat("Q", 20), "dev": podKey} {
		fake.mu.Lock()
		fake.calls = nil
		fake.mu.Unlock()
		src := source(env)
		w := testGitStartWatch(t, testGitCollectorClient(t, addr), []model.Source{src})
		s := testCloudSettled(t, w, src.ID)[src.ID]
		w.cancel()
		if s.State != model.SourceAccessError || s.Reason != model.ReasonAccessDenied {
			t.Errorf("%s status = %+v, want access-error/access-denied", env, s)
		}
		for _, secret := range []string{testCloudAccount, "arn:", "SENTINEL"} {
			if strings.Contains(s.Message, secret) {
				t.Errorf("%s message %q holds %q", env, s.Message, secret)
			}
		}
		fake.mu.Lock()
		calls := slices.Clone(fake.calls)
		fake.mu.Unlock()
		assumed, reads := 0, 0
		for _, c := range calls {
			if c.service == "sts" {
				assumed++
				if c.key != podKey || c.role != testCloudRole {
					t.Errorf("%s: AssumeRole of %q signed by %q", env, c.role, c.key)
				}
				continue
			}
			reads++
			if c.key != wantKey {
				t.Errorf("%s: %s:%s signed with %q, want %q", env, c.service, c.action, c.key, wantKey)
			}
		}
		if reads == 0 || (env == "dev" && assumed != 0) {
			t.Errorf("%s: %d reads, %d STS calls", env, reads, assumed)
		}
	}
	for _, l := range logs.lines(t) {
		for _, v := range l {
			if text, ok := v.(string); ok && (strings.Contains(text, testCloudAccount) || strings.Contains(text, "SENTINEL")) {
				t.Errorf("the log holds %q", text)
			}
		}
	}
}

// Criteria 22 and 24 at program start.
func TestRunCloudCollectorRolesStartupErrors(t *testing.T) {
	const marker = "suiro-role-marker"
	for _, c := range []struct {
		name, data, region string
		want               []string // the error holds one of these; "" = the file
	}{
		{"bad ARN", "prod: arn:aws:iam::" + testCloudAccount + ":user/" + marker + "\n", "eu-central-1", []string{"prod", ""}},
		{"wrong shape", "- " + testCloudRole + "\n", "eu-central-1", []string{""}},
		{"duplicate key", "prod: " + testCloudRole + "\nprod: " + testCloudRole + "\n", "eu-central-1", []string{"prod", ""}},
		{"no region", "prod: " + testCloudRole + "\n", "", []string{"AWS_REGION"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			testCloudEnv(t)
			t.Setenv("AWS_REGION", c.region)
			cfg := testCloudConfig()
			cfg.AWSRolesFile = testLiveWriteFile(t, "roles.yaml", c.data)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			logs := &testLogBuf{}
			err := RunCloudCollector(ctx, cfg, testNewLogger(logs))
			if err == nil {
				t.Fatal("RunCloudCollector returned nil, want a failed start")
			}
			if !slices.ContainsFunc(c.want, func(w string) bool {
				if w == "" {
					w = cfg.AWSRolesFile
				}
				return strings.Contains(err.Error(), w)
			}) {
				t.Errorf("error %q, want one of %q (\"\" is the file)", err, c.want)
			}
			if strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), testCloudAccount) {
				t.Errorf("error %q holds a value of the file", err)
			}
			if logs.find(t, "serving") != nil {
				t.Error("the program logged serving")
			}
		})
	}
	t.Run("missing file", func(t *testing.T) {
		testCloudEnv(t)
		cfg := testCloudConfig()
		cfg.AWSRolesFile = filepath.Join(t.TempDir(), "absent-roles.yaml")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := RunCloudCollector(ctx, cfg, testNewLogger(&testLogBuf{}))
		if err == nil || !strings.Contains(err.Error(), cfg.AWSRolesFile) {
			t.Errorf("error = %v, want one naming %s", err, cfg.AWSRolesFile)
		}
	})
}
