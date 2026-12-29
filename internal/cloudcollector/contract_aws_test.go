package cloudcollector_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/cloudcollector"
	"github.com/Soo-de/suiro/internal/model"
)

// Account numbers are the documentation's. Keys are built at run time.
const (
	testAccount  = "123456789012"
	testRoleProd = "arn:aws:iam::" + testAccount + ":role/suiro-prod"
	testRoleDev  = "arn:aws:iam::" + testAccount + ":role/team/suiro-dev"
)

func testPodKey() string { return strings.Repeat("P", 20) }

func testPodCredentials() aws.CredentialsProvider {
	return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: testPodKey(), SecretAccessKey: strings.Repeat("p", 40)}, nil
	})
}

// testAssumedKey and testSessionToken are what AssumeRole of role hands out.
func testAssumedKey(role string) string {
	if role == testRoleProd {
		return strings.Repeat("Q", 20)
	}
	return strings.Repeat("R", 20)
}

func testSessionToken(role string) string { return "session-of-" + testAssumedKey(role) }

type testFailure struct {
	status        int
	code, message string
}

type testAWSCall struct {
	service, action, region string
	key, token              string // of the signature
	params                  url.Values
}

// testFakeAWS answers STS and the AWS calls of a read of a VPC without an EKS
// cluster; a VPC holds nothing but itself.
type testFakeAWS struct {
	fail  func(action, key string) *testFailure
	noVPC bool

	mu    sync.Mutex
	calls []testAWSCall
}

func testNewFakeAWS() *testFakeAWS { return &testFakeAWS{} }

func (f *testFakeAWS) recorded() []testAWSCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

var testEC2Sets = map[string]string{
	"DescribeVpcs": "vpcSet", "DescribeSubnets": "subnetSet", "DescribeRouteTables": "routeTableSet",
	"DescribeSecurityGroups": "securityGroupInfo", "DescribeNetworkAcls": "networkAclSet",
	"DescribeNetworkInterfaces": "networkInterfaceSet", "DescribeNatGateways": "natGatewaySet",
	"DescribeInstances": "reservationSet",
}

func (f *testFakeAWS) Do(req *http.Request) (*http.Response, error) {
	service, rest, _ := strings.Cut(req.URL.Host, ".")
	region, _, _ := strings.Cut(rest, ".")
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	params, err := url.ParseQuery(string(raw))
	if err != nil {
		return nil, err
	}
	action := params.Get("Action")
	// Signature Version 4: "Credential=<access key ID>/<scope>".
	_, signed, _ := strings.Cut(req.Header.Get("Authorization"), "Credential=")
	key, _, _ := strings.Cut(signed, "/")
	f.mu.Lock()
	f.calls = append(f.calls, testAWSCall{service, action, region, key, req.Header.Get("X-Amz-Security-Token"), params})
	f.mu.Unlock()

	status, body := 200, ""
	var failure *testFailure
	if f.fail != nil {
		failure = f.fail(action, key)
	}
	switch {
	case failure != nil && service == "ec2":
		status = failure.status
		body = "<Response><Errors><Error><Code>" + failure.code + "</Code><Message>" + failure.message +
			"</Message></Error></Errors><RequestID>r</RequestID></Response>"
	case failure != nil:
		status = failure.status
		body = "<ErrorResponse><Error><Type>Sender</Type><Code>" + failure.code + "</Code><Message>" +
			failure.message + "</Message></Error><RequestId>r</RequestId></ErrorResponse>"
	case service == "sts":
		role := params.Get("RoleArn")
		body = `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials>` +
			"<AccessKeyId>" + testAssumedKey(role) + "</AccessKeyId>" +
			"<SecretAccessKey>" + strings.Repeat("q", 40) + "</SecretAccessKey>" +
			"<SessionToken>" + testSessionToken(role) + "</SessionToken>" +
			"<Expiration>" + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + "</Expiration>" +
			"</Credentials></AssumeRoleResult><ResponseMetadata><RequestId>r</RequestId></ResponseMetadata></AssumeRoleResponse>"
	case service == "rds":
		body = "<" + action + "Response><" + action + "Result><DBInstances></DBInstances></" + action + "Result></" + action + "Response>"
	default:
		set := testEC2Sets[action]
		item := ""
		if action == "DescribeVpcs" && !f.noVPC {
			item = "<item><vpcId>" + params.Get("Filter.1.Value.1") + "</vpcId><cidrBlock>10.0.0.0/16</cidrBlock></item>"
		}
		body = "<" + action + "Response><requestId>r</requestId><" + set + ">" + item + "</" + set + "></" + action + "Response>"
	}
	return &http.Response{
		StatusCode: status, Request: req, Header: http.Header{"Content-Type": {"text/xml"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}, nil
}

func testVPCSource(env, region, vpc string) model.Source {
	return model.Source{
		ID: model.SourceID("aws/" + env), Kind: model.SourceAWS, Environment: env,
		AWS: &model.AWSSource{Region: region, VPCID: vpc},
	}
}

func testRoleReaders(t *testing.T, fake *testFakeAWS, roles map[string]string) *cloudcollector.AWSReaders {
	t.Helper()
	r, err := cloudcollector.NewAWSReaders(testAWSConfig(fake), roles, time.Minute)
	if err != nil {
		t.Fatalf("NewAWSReaders: %v", err)
	}
	return r
}

// Criterion 19.
func TestIdentityByEnvironment(t *testing.T) {
	roles := map[string]string{"prod": testRoleProd}

	t.Run("with a role", func(t *testing.T) {
		fake := testNewFakeAWS()
		r := testRoleReaders(t, fake, roles)
		res, err := r.Read(context.Background(), testVPCSource("prod", "eu-central-1", "vpc-0aaa"))
		if err != nil || len(res.Objects) != 1 {
			t.Fatalf("Read = %d objects, %v", len(res.Objects), err)
		}
		assumed, other := 0, 0
		for _, c := range fake.recorded() {
			if c.service == "sts" {
				assumed++
				if c.action != "AssumeRole" || c.key != testPodKey() || c.params.Get("RoleArn") != testRoleProd ||
					c.params.Get("RoleSessionName") != "suiro-cloud-collector" {
					t.Errorf("STS call %s signed by %q with %v", c.action, c.key, c.params)
				}
				continue
			}
			other++
			if c.key != testAssumedKey(testRoleProd) || c.token != testSessionToken(testRoleProd) {
				t.Errorf("%s:%s signed with %q, token %q, want the assumed keys", c.service, c.action, c.key, c.token)
			}
		}
		if assumed == 0 || other == 0 {
			t.Errorf("%d STS calls, %d reads", assumed, other)
		}
	})
	t.Run("without a role", func(t *testing.T) {
		fake := testNewFakeAWS()
		r := testRoleReaders(t, fake, roles)
		if _, err := r.Read(context.Background(), testVPCSource("dev", "eu-central-1", "vpc-0bbb")); err != nil {
			t.Fatalf("Read: %v", err)
		}
		calls := fake.recorded()
		if len(calls) == 0 {
			t.Fatal("no AWS call")
		}
		for _, c := range calls {
			if c.service == "sts" || c.key != testPodKey() || c.token != "" {
				t.Errorf("%s:%s signed with %q, want the pod's own keys and no STS", c.service, c.action, c.key)
			}
		}
	})
	t.Run("no roles and no region", func(t *testing.T) {
		if _, err := cloudcollector.NewAWSReaders(aws.Config{Credentials: testPodCredentials()}, nil, time.Minute); err != nil {
			t.Errorf("NewAWSReaders: %v", err)
		}
	})
}

// Criterion 20. The environments differ by VPC (EC2 calls name it) and, in the
// second case, by region too, which tells their RDS calls apart.
func TestRolesNeverShareKeys(t *testing.T) {
	for _, tc := range []struct{ name, devRegion string }{
		{"one region", "eu-central-1"},
		{"two regions", "eu-west-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := testNewFakeAWS()
			r := testRoleReaders(t, fake, map[string]string{"prod": testRoleProd, "dev": testRoleDev})
			sources := []model.Source{
				testVPCSource("prod", "eu-central-1", "vpc-0aaa"),
				testVPCSource("dev", tc.devRegion, "vpc-0bbb"),
				testVPCSource("own", "eu-central-1", "vpc-0ccc"),
			}
			const rounds = 8
			var wg sync.WaitGroup
			for range rounds {
				for _, src := range sources {
					wg.Go(func() {
						if _, err := r.Read(context.Background(), src); err != nil {
							t.Errorf("%s: %v", src.ID, err)
						}
					})
				}
			}
			wg.Wait()

			keyOfVPC := map[string]string{
				"vpc-0aaa": testAssumedKey(testRoleProd),
				"vpc-0bbb": testAssumedKey(testRoleDev),
				"vpc-0ccc": testPodKey(),
			}
			rds := map[string]int{}
			for _, c := range fake.recorded() {
				switch c.service {
				case "ec2":
					vpc := c.params.Get("Filter.1.Value.1")
					if c.key != keyOfVPC[vpc] {
						t.Errorf("%s of %s signed with %q, want %q", c.action, vpc, c.key, keyOfVPC[vpc])
					}
				case "rds":
					rds[c.key]++
					if tc.devRegion != "eu-central-1" && (c.region == tc.devRegion) != (c.key == testAssumedKey(testRoleDev)) {
						t.Errorf("rds in %s signed with %q", c.region, c.key)
					}
				}
			}
			for _, key := range keyOfVPC {
				if rds[key] != rds[testPodKey()] || rds[key] == 0 {
					t.Errorf("RDS calls per key = %v, want the same for each of the three", rds)
					break
				}
			}
		})
	}
}

// Criterion 21.
func TestAssumeRoleDenied(t *testing.T) {
	fake := testNewFakeAWS()
	fake.fail = func(action, _ string) *testFailure {
		if action == "AssumeRole" {
			return &testFailure{403, "AccessDenied", "SENTINEL User: arn:aws:iam::" + testAccount +
				":user/SENTINEL is not authorized to perform: sts:AssumeRole on resource: " + testRoleProd}
		}
		return nil
	}
	r := testRoleReaders(t, fake, map[string]string{"prod": testRoleProd})
	src := testVPCSource("prod", "eu-central-1", "vpc-0aaa")
	_, err := r.Read(context.Background(), src)
	if !errors.Is(err, awsread.ErrAccessDenied) && !errors.Is(err, awsread.ErrCredentials) {
		t.Errorf("Read = %v, want an access error", err)
	}

	st := testWantStatus(t, testOptions{aws: r}, src)
	if st.State != model.SourceAccessError || st.Reason != model.ReasonAccessDenied {
		t.Errorf("status = %s/%q (%q), want access-error/access-denied", st.State, st.Reason, st.Message)
	}
	testWantScrubbed(t, st)
	for _, c := range fake.recorded() {
		if c.service != "sts" {
			t.Errorf("%s:%s was called after the role was denied", c.service, c.action)
		}
	}
}

// Criterion 22.
func TestParseRoles(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		got, err := cloudcollector.ParseRoles([]byte("# roles\nprod: " + testRoleProd + "\ndev: " + testRoleDev + "\n"))
		if err != nil || len(got) != 2 || got["prod"] != testRoleProd || got["dev"] != testRoleDev {
			t.Errorf("ParseRoles = %v, %v", got, err)
		}
	})
	t.Run("empty file", func(t *testing.T) {
		got, err := cloudcollector.ParseRoles(nil)
		if err != nil || len(got) != 0 {
			t.Errorf("ParseRoles = %v, %v, want no roles", got, err)
		}
	})
	const value = "SENTINEL" + testAccount
	for _, tc := range []struct {
		name, data string
		names      []string // one of them is in the error, when set
	}{
		{"not an ARN", "prod: " + value, []string{"prod", "file"}},
		{"user ARN", "prod: arn:aws:iam::" + testAccount + ":user/SENTINEL", []string{"prod", "file"}},
		{"duplicate key", "prod: " + testRoleProd + "\nprod: arn:aws:iam::" + testAccount + ":role/SENTINEL", []string{"prod", "file"}},
		{"a list", "- " + value, nil},
		{"a scalar", value, nil},
		{"a nested map", "prod:\n  arn: " + value, []string{"prod", "file"}},
		{"a list value", "prod: [" + value + "]", []string{"prod", "file"}},
		{"a number", "prod: " + testAccount, []string{"prod", "file"}},
		{"broken YAML", "prod: [" + value, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cloudcollector.ParseRoles([]byte(tc.data))
			if err == nil {
				t.Fatalf("ParseRoles = %v, want an error", got)
			}
			for _, s := range []string{"SENTINEL", testAccount, "arn:aws"} {
				if strings.Contains(err.Error(), s) {
					t.Errorf("error %q holds %q", err, s)
				}
			}
			if tc.names != nil && !slices.ContainsFunc(tc.names, func(n string) bool { return strings.Contains(err.Error(), n) }) {
				t.Errorf("error %q names none of %q", err, tc.names)
			}
		})
	}
}

// Criterion 23.
func TestRoleARNPattern(t *testing.T) {
	const account = "arn:aws:iam::" + testAccount + ":"
	name64 := strings.Repeat("n", 64)
	for _, tc := range []struct {
		arn string
		ok  bool
	}{
		{account + "role/reader", true},
		{account + "role/a_+=,.@-Z9", true},
		{account + "role/a!#$%&()*:;<>?[]^`{|}~/b\"c/reader", true},
		{account + "role/" + name64, true},
		{account + "role/path/" + name64, true},
		{"arn:aws-cn:iam::" + testAccount + ":role/reader", true},
		{"arn:aws-us-gov:iam::" + testAccount + ":role/reader", true},
		{account + "role/" + name64 + "n", false},
		{account + "role/path/" + name64 + "n", false},
		{account + "role/read!er", false},
		{account + "role/read er", false},
		{account + "role/pa th/reader", false},
		{account + "role/reader/", false},
		{account + "role/", false},
		{account + "user/reader", false},
		{"arn:aws:iam::" + testAccount[:11] + ":role/reader", false},
		{"arn:aws:iam::" + testAccount + "3:role/reader", false},
		{"arn:gcp:iam::" + testAccount + ":role/reader", false},
		{"arn:aws:sts::" + testAccount + ":role/reader", false},
		{"arn:aws:iam:eu-central-1:" + testAccount + ":role/reader", false},
		{"x" + account + "role/reader", false},
	} {
		// A JSON string is a double-quoted YAML scalar.
		got, err := cloudcollector.ParseRoles([]byte("prod: " + strconv.Quote(tc.arn) + "\n"))
		switch {
		case tc.ok && (err != nil || got["prod"] != tc.arn):
			t.Errorf("%s: ParseRoles = %v, %v, want it accepted", tc.arn, got, err)
		case !tc.ok && err == nil:
			t.Errorf("%s: accepted, want it refused", tc.arn)
		}
	}
}

// Criterion 24.
func TestRolesNeedARegion(t *testing.T) {
	cfg := testAWSConfig(testNewFakeAWS())
	cfg.Region = ""
	_, err := cloudcollector.NewAWSReaders(cfg, map[string]string{"prod": testRoleProd}, time.Minute)
	if err == nil {
		t.Fatal("NewAWSReaders accepted roles without a region")
	}
	if !strings.Contains(err.Error(), "AWS_REGION") {
		t.Errorf("error %q does not name AWS_REGION", err)
	}
	if strings.Contains(err.Error(), testAccount) {
		t.Errorf("error %q holds an ARN", err)
	}
}
