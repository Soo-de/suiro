package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/cloudcollector"
	"github.com/Soo-de/suiro/internal/clusterread"
	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	testWireAPI    model.EndpointKey = "k8s:apps/Deployment/payments/api"
	testWireWorker model.EndpointKey = "k8s:apps/Deployment/payments/worker"
	testWireAWS                      = "aws: {region: \"eu-central-1\", vpcID: \"vpc-1\"}"
)

// testWireManifests admits to api only pods of namespaces labelled
// team=payments. No source declares the namespace itself, so its labels come
// from the cluster read.
const testWireManifests = testAPIManifests + `---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: api-ingress, namespace: payments}
spec:
  podSelector: {matchLabels: {app: api}}
  policyTypes: [Ingress]
  ingress:
    - from:
        - namespaceSelector: {matchLabels: {team: payments}}
`

// testWireRegistrations is testLiveRegistrations with lines added to lab.
func testWireRegistrations(lines ...string) string {
	env := "  - name: \"lab\"\n"
	for _, l := range lines {
		env += "    " + l + "\n"
	}
	return strings.Replace(testLiveRegistrations("deploy"), "  - name: \"lab\"\n", env, 1)
}

// testWireServe serves c over gRPC and returns its address.
func testWireServe(t *testing.T, c rpc.Collector) string {
	t.Helper()
	srv, err := newGitCollectorServer(c, testGRPCLimit)
	if err != nil {
		t.Fatal(err)
	}
	ln := testListen(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	stop := grpcStop{timeout: time.Second, release: func() {}, cutOff: "stop cut off running calls"}
	go func() { done <- serveGRPCWith(ctx, ln, srv, stop, testNewLogger(&testLogBuf{})) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			_ = err
		case <-time.After(15 * time.Second):
			t.Error("serveGRPCWith did not return at cleanup")
		}
	})
	return ln.Addr().String()
}

// testWireCluster is a fake Kubernetes API with one namespace, payments.
type testWireCluster struct {
	mu   sync.Mutex
	team string
}

func (c *testWireCluster) setTeam(team string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.team = team
}

func (c *testWireCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/namespaces" {
		http.NotFound(w, r)
		return
	}
	c.mu.Lock()
	team := c.team
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "v1", "kind": "NamespaceList", "metadata": map[string]any{},
		"items": []any{map[string]any{"metadata": map[string]any{
			"name":   "payments",
			"labels": map[string]any{"kubernetes.io/metadata.name": "payments", "team": team},
		}}},
	})
}

type testWireNoAWS struct{}

func (testWireNoAWS) Read(context.Context, model.Source) (awsread.Result, error) {
	return awsread.Result{}, fmt.Errorf("no aws source is expected")
}

// testWireCloud runs cloud-collector over the fake API and returns the service
// and its gRPC address.
func testWireCloud(t *testing.T, cluster *testWireCluster) (*collector.Service, string) {
	t.Helper()
	srv := httptest.NewServer(cluster)
	t.Cleanup(srv.Close)
	nsReader, err := clusterread.NewReader(&rest.Config{Host: srv.URL}, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := cloudcollector.NewReader(cloudcollector.ReaderConfig{
		AWS: testWireNoAWS{}, Cluster: nsReader,
		Limits: collector.Limits{Objects: 1000, Message: testGRPCLimit},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := cloudcollector.NewService(cloudcollector.ServiceConfig{
		Reader: reader, PollInterval: 30 * time.Second, Heartbeat: testGitHeartbeat, Workers: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc, testGitServeService(t, svc)
}

// testWireVerdict is the verdict of every path from worker to api, "" when
// there is none or they differ.
func testWireVerdict(t *testing.T, r *testLiveRun, id model.AnalysisID) model.Verdict {
	t.Helper()
	var l api.PathList
	body := r.get(t, "listPaths", fmt.Sprintf("/api/v1/analyses/%d/paths?namespace=payments", id), http.StatusOK)
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	var out model.Verdict
	for _, p := range l.Items {
		if p.Key.Source != testWireWorker || p.Key.Destination != testWireAPI {
			continue
		}
		if out != "" && out != p.Verdict {
			return ""
		}
		out = p.Verdict
	}
	return out
}

// testWireStart runs the server against a real cloud-collector and publishes
// the git read.
func testWireStart(t *testing.T, addr string, staleAfter time.Duration) *testLiveRun {
	t.Helper()
	cfg := testLiveConfig(t, testWireRegistrations("cluster: {}"))
	cfg.Live.CloudCollectorAddr = addr
	cfg.Live.MessageLimit = testGRPCLimit
	cfg.Live.Heartbeat = 7 * time.Second
	cfg.Live.StaleAfter = staleAfter
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "cni: calico\nnetworkPolicyEnforcement: \"on\"\n")
	r := testLiveStart(t, cfg)
	w := r.git.nextWatch(t)
	r.awaitWorker(t)
	r.git.publish(w, testutil.Snapshot(t, model.ReadKey{Source: "lab/payments/api"}, "api.yaml", testWireManifests))
	return r
}

// Criterion 38: the NetworkPolicy semantics are Kubernetes': a
// namespaceSelector admits pods by their namespace's labels.
func TestCloudWiringNamespaceLabelChangeShowsInTheNextAnalysis(t *testing.T) {
	cluster := &testWireCluster{team: "other"}
	svc, addr := testWireCloud(t, cluster)
	r := testWireStart(t, addr, time.Hour)

	var first model.AnalysisID
	r.clock.fireUntil(t, inputs.QuietPeriod, "a baseline that denies worker to api", func() bool {
		e := r.lab(t)
		if e.Baseline == nil || testWireVerdict(t, r, e.Baseline.ID) != model.Deny {
			return false
		}
		first = e.Baseline.ID
		return true
	})
	s := testLiveSummary(t, r, first)
	if !slices.ContainsFunc(s.Inputs, func(in model.SnapshotRef) bool { return in.Key.Source == "cluster/lab" }) {
		t.Errorf("inputs %+v lack the cluster read", s.Inputs)
	}
	if slices.ContainsFunc(s.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonClusterReadStale }) {
		t.Errorf("a fresh read is reported stale: %+v", s.Problems)
	}

	cluster.setTeam("payments")
	if err := svc.Refresh(context.Background(), "cluster/lab"); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	r.clock.fireUntil(t, inputs.QuietPeriod, "a new baseline that allows worker to api", func() bool {
		e := r.lab(t)
		return e.Baseline != nil && e.Baseline.ID != first && testWireVerdict(t, r, e.Baseline.ID) == model.Allow
	})
}

// The server's stale limit reaches the analysis: a cluster read older than it
// is reported.
func TestCloudWiringServerHandsOnTheStaleLimit(t *testing.T) {
	_, addr := testWireCloud(t, &testWireCluster{team: "payments"})
	r := testWireStart(t, addr, time.Nanosecond)
	r.clock.fireUntil(t, inputs.QuietPeriod, "a baseline with cluster-read-stale", func() bool {
		r.clock.fire(r.cfg.Live.Heartbeat)
		e := r.lab(t)
		return e.Baseline != nil && slices.ContainsFunc(testLiveSummary(t, r, e.Baseline.ID).Problems, func(p model.Problem) bool {
			return p.Reason == model.ReasonClusterReadStale && p.Subject == "cluster/lab"
		})
	})
}

// testWireLogged reports whether the server's log holds text.
func testWireLogged(r *testLiveRun, text string) bool {
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	return strings.Contains(r.log.buf.String(), text)
}

func testWireAwaitLog(t *testing.T, r *testLiveRun, text string) {
	t.Helper()
	r.clock.fireUntil(t, inputs.QuietPeriod, "the log to hold "+text, func() bool { return testWireLogged(r, text) })
}

// testWireWantNoAWS fails when a Watch so far carried an aws source.
func testWireWantNoAWS(t *testing.T, c *fakeLiveCollector) {
	t.Helper()
	for {
		select {
		case w := <-c.watches:
			for _, s := range w.sources {
				if s.Kind != model.SourceCluster {
					t.Errorf("cloud-collector watches %s of kind %s", s.ID, s.Kind)
				}
			}
		default:
			return
		}
	}
}

// Criterion 36 with an address: each collector watches its own kinds.
func TestCloudWiringClusterEnvironmentWithAnAddress(t *testing.T) {
	cloud := fakeLiveNewCollector()
	cfg := testLiveConfig(t, testWireRegistrations("cluster: {}"))
	cfg.Live.CloudCollectorAddr = testWireServe(t, cloud)
	r := testLiveStart(t, cfg)

	got := cloud.nextWatch(t).sources
	if len(got) != 1 || got[0].ID != "cluster/lab" || got[0].Kind != model.SourceCluster || got[0].Cluster == nil {
		t.Errorf("cloud-collector watches %+v, want cluster/lab", got)
	}
	git := r.git.nextWatch(t).sources
	if len(git) != 1 || git[0].ID != "lab/payments/api" {
		t.Errorf("git-collector watches %+v, want lab/payments/api", git)
	}
	r.lab(t)
	if testWireLogged(r, "no collector reads") || testWireLogged(r, "cannot analyze") {
		t.Error("the registration was refused")
	}
}

// Criterion 36 without an address.
func TestCloudWiringClusterEnvironmentWithoutAnAddress(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testWireRegistrations("cluster: {}")))
	testWireAwaitLog(t, r, "no collector reads cluster/lab")
}

// Criterion 37: the refusal is about the kind, with or without an address.
func TestCloudWiringAWSEnvironmentIsRefused(t *testing.T) {
	const refusal = "this build cannot analyze aws sources yet: aws/lab"
	t.Run("with an address", func(t *testing.T) {
		cloud := fakeLiveNewCollector()
		cfg := testLiveConfig(t, testWireRegistrations(testWireAWS))
		cfg.Live.CloudCollectorAddr = testWireServe(t, cloud)
		r := testLiveStart(t, cfg)
		testWireAwaitLog(t, r, refusal)
		testWireWantNoAWS(t, cloud)
	})
	t.Run("without an address", func(t *testing.T) {
		r := testLiveStart(t, testLiveConfig(t, testWireRegistrations(testWireAWS)))
		testWireAwaitLog(t, r, refusal)
	})
	t.Run("the last valid version stays in force", func(t *testing.T) {
		cloud := fakeLiveNewCollector()
		cfg := testLiveConfig(t, testWireRegistrations("cluster: {}"))
		cfg.Live.CloudCollectorAddr = testWireServe(t, cloud)
		r := testLiveStart(t, cfg)
		if got := cloud.nextWatch(t).sources; len(got) != 1 || got[0].ID != "cluster/lab" {
			t.Fatalf("cloud-collector watches %+v, want cluster/lab", got)
		}
		r.git.nextWatch(t)
		r.awaitWorker(t)

		testutil.WriteRegistrations(t, cfg.Live.RegistrationsDir, testWireRegistrations("cluster: {}", testWireAWS))
		testWireAwaitLog(t, r, refusal)
		r.lab(t)
		testWireWantNoAWS(t, cloud)
	})
}
