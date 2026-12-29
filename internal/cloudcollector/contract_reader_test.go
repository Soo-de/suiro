package cloudcollector_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"k8s.io/client-go/rest"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/awsread/recorded"
	"github.com/Soo-de/suiro/internal/cloudcollector"
	"github.com/Soo-de/suiro/internal/clusterread"
	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/model"
)

func testRecording(t *testing.T) *recorded.Recording {
	t.Helper()
	data, err := os.ReadFile("../awsread/testdata/lab-vpc.json")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := recorded.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func testRecordedSource(rec *recorded.Recording, env string) model.Source {
	a := rec.AWSSource("eu-central-1")
	return model.Source{ID: model.SourceID("aws/" + env), Kind: model.SourceAWS, Environment: env, AWS: &a}
}

// testWantStatus reads one source through a service and returns its first
// status that is not "connecting".
func testWantStatus(t *testing.T, o testOptions, src model.Source) model.SourceStatus {
	t.Helper()
	s := testNewService(t, o)
	run := testWatch(t, s, src)
	return run.until(t, src.ID, func(st model.SourceStatus) bool { return st.State != model.SourceConnecting })
}

type testFailingAWS struct{ err error }

func (f testFailingAWS) Read(context.Context, model.Source) (awsread.Result, error) {
	return awsread.Result{}, f.err
}

type testFailingCluster struct{ err error }

func (f testFailingCluster) Read(context.Context, model.SourceID) ([]model.Object, error) {
	return nil, f.err
}

func TestNewReader(t *testing.T) {
	ok := cloudcollector.ReaderConfig{AWS: testFailingAWS{}, Limits: collector.Limits{Objects: 1, Message: 1}}
	if _, err := cloudcollector.NewReader(ok); err != nil {
		t.Errorf("limits of 1, no cluster, no clock: %v", err)
	}
	for name, mod := range map[string]func(*cloudcollector.ReaderConfig){
		"no AWS":       func(c *cloudcollector.ReaderConfig) { c.AWS = nil },
		"object limit": func(c *cloudcollector.ReaderConfig) { c.Limits.Objects = 0 },
		"size limit":   func(c *cloudcollector.ReaderConfig) { c.Limits.Message = 0 },
	} {
		cfg := ok
		mod(&cfg)
		if _, err := cloudcollector.NewReader(cfg); err == nil {
			t.Errorf("%s: NewReader accepted it", name)
		}
	}
}

// A nil Now is time.Now, and snapshots have no revision.
func TestReaderDefaults(t *testing.T) {
	src := testNewSources()
	r, err := cloudcollector.NewReader(cloudcollector.ReaderConfig{
		AWS: testAWS{src}, Cluster: testCluster{src}, Limits: collector.Limits{Objects: 10, Message: 1 << 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []model.Source{testAWSSource("prod"), testClusterSource("prod")} {
		rev, err := r.Resolve(context.Background(), source)
		if err != nil || rev != "" {
			t.Errorf("%s: Resolve = %q, %v, want no revision", source.ID, rev, err)
		}
		before := time.Now()
		snap, err := r.ReadAt(context.Background(), source, rev)
		if err != nil {
			t.Fatalf("%s: ReadAt: %v", source.ID, err)
		}
		if snap.Revision != "" || snap.ContractVersion != model.ContractVersion {
			t.Errorf("%s: revision %q, contract %d", source.ID, snap.Revision, snap.ContractVersion)
		}
		if snap.ReadStartedAt.Before(before) || snap.ReadFinishedAt.After(time.Now()) ||
			snap.ReadFinishedAt.Before(snap.ReadStartedAt) {
			t.Errorf("%s: times %v to %v", source.ID, snap.ReadStartedAt, snap.ReadFinishedAt)
		}
	}
}

// The aws result's problems are the snapshot's.
func TestAWSProblemsReachTheSnapshot(t *testing.T) {
	want := []model.Problem{{Reason: model.ReasonNumberTooLarge, Subject: "aws/prod", Message: "too large"}}
	r, err := cloudcollector.NewReader(cloudcollector.ReaderConfig{
		AWS: testProblemAWS(want), Limits: collector.Limits{Objects: 10, Message: 1 << 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := r.ReadAt(context.Background(), testAWSSource("prod"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snap.Problems, want) || len(snap.Objects) != 0 {
		t.Errorf("problems %+v, objects %d", snap.Problems, len(snap.Objects))
	}
}

type testProblemAWS []model.Problem

func (p testProblemAWS) Read(context.Context, model.Source) (awsread.Result, error) {
	return awsread.Result{Problems: p}, nil
}

// Criterion 8: each row of the error table.
func TestErrorStatus(t *testing.T) {
	for _, tc := range []struct {
		err    error
		state  model.SourceState
		reason model.ReasonCode
	}{
		{fmt.Errorf("%w: ec2:DescribeSubnets", awsread.ErrAccessDenied), model.SourceAccessError, model.ReasonAccessDenied},
		{awsread.ErrCredentials, model.SourceAccessError, model.ReasonAccessDenied},
		{clusterread.ErrAccessDenied, model.SourceAccessError, model.ReasonAccessDenied},
		{clusterread.ErrUnauthorized, model.SourceAccessError, model.ReasonAccessDenied},
		{awsread.ErrVPCNotFound, model.SourceReadError, ""},
		{awsread.ErrClusterNotFound, model.SourceReadError, ""},
		{awsread.ErrClusterOutsideVPC, model.SourceReadError, ""},
		{fmt.Errorf("%w: ec2:DescribeVpcs", awsread.ErrThrottled), model.SourceReadError, ""},
		{awsread.ErrReadTimeout, model.SourceReadError, ""},
		{clusterread.ErrReadTimeout, model.SourceReadError, ""},
		{clusterread.ErrNotInCluster, model.SourceReadError, ""},
		{errors.New("something else"), model.SourceReadError, ""},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			src := testAWSSource("prod")
			o := testOptions{aws: testFailingAWS{tc.err}}
			if strings.HasPrefix(tc.err.Error(), "clusterread: ") {
				src, o = testClusterSource("prod"), testOptions{cluster: testFailingCluster{tc.err}}
			}
			st := testWantStatus(t, o, src)
			if st.State != tc.state || st.Reason != tc.reason {
				t.Errorf("status = %s/%q, want %s/%q", st.State, st.Reason, tc.state, tc.reason)
			}
			own := strings.HasPrefix(tc.err.Error(), "awsread: ") || strings.HasPrefix(tc.err.Error(), "clusterread: ")
			if own && st.Message != tc.err.Error() {
				t.Errorf("message = %q, want our own text %q", st.Message, tc.err)
			}
		})
	}
}

func TestClusterSourceOutsideACluster(t *testing.T) {
	st := testWantStatus(t, testOptions{noCluster: true}, testClusterSource("prod"))
	if st.State != model.SourceReadError || st.Reason != "" {
		t.Errorf("status = %s/%q, want read-error", st.State, st.Reason)
	}
	if want := "cloudcollector: not running in a Kubernetes cluster"; st.Message != want {
		t.Errorf("message = %q, want %q", st.Message, want)
	}
}

// testPlanted must appear in no status.
var testPlanted = []string{"123456789012", "arn:", "SENTINEL"}

const testPlantedText = "SENTINEL User: arn:aws:sts::123456789012:assumed-role/SENTINEL/x is not authorized"

func testWantScrubbed(t *testing.T, st model.SourceStatus) {
	t.Helper()
	for _, s := range testPlanted {
		if strings.Contains(st.Message, s) {
			t.Errorf("message %q holds %q", st.Message, s)
		}
	}
	if st.Message == "" {
		t.Error("an error status has no message")
	}
}

// Criterion 8: nothing AWS says reaches a status.
func TestStatusHoldsNoAWSText(t *testing.T) {
	for _, tc := range []struct {
		name     string
		action   string
		status   int
		code     string
		state    model.SourceState
		reason   model.ReasonCode
		contains string
	}{
		{"denied", "DescribeSubnets", 403, "UnauthorizedOperation", model.SourceAccessError, model.ReasonAccessDenied, "ec2:DescribeSubnets"},
		{"credentials", "DescribeVpcs", 401, "AuthFailure", model.SourceAccessError, model.ReasonAccessDenied, ""},
		{"other", "DescribeVpcs", 400, "InvalidParameterValue", model.SourceReadError, "", ""},
		{"no such VPC", "", 0, "", model.SourceReadError, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := testNewFakeAWS()
			fake.fail = func(action, _ string) *testFailure {
				if action == tc.action {
					return &testFailure{tc.status, tc.code, testPlantedText}
				}
				return nil
			}
			fake.noVPC = tc.action == ""
			readers, err := cloudcollector.NewAWSReaders(testAWSConfig(fake), nil, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			st := testWantStatus(t, testOptions{aws: readers}, testVPCSource("prod", "eu-central-1", "vpc-0aaa"))
			if st.State != tc.state || st.Reason != tc.reason {
				t.Errorf("status = %s/%q (%q), want %s/%q", st.State, st.Reason, st.Message, tc.state, tc.reason)
			}
			if !strings.Contains(st.Message, tc.contains) {
				t.Errorf("message %q does not name %q", st.Message, tc.contains)
			}
			testWantScrubbed(t, st)
		})
	}
}

// Criterion 8: nothing the Kubernetes API says reaches a status.
func TestStatusHoldsNoClusterText(t *testing.T) {
	for _, tc := range []struct {
		code   int
		api    string
		state  model.SourceState
		reason model.ReasonCode
	}{
		{401, "Unauthorized", model.SourceAccessError, model.ReasonAccessDenied},
		{403, "Forbidden", model.SourceAccessError, model.ReasonAccessDenied},
		{500, "InternalError", model.SourceReadError, ""},
	} {
		t.Run(tc.api, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.code)
				_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","code":%d,"reason":%q,"message":%q}`,
					tc.code, tc.api, testPlantedText)
			}))
			defer srv.Close()
			cluster, err := clusterread.NewReader(&rest.Config{Host: srv.URL, TLSClientConfig: rest.TLSClientConfig{Insecure: true}}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			st := testWantStatus(t, testOptions{cluster: cluster}, testClusterSource("prod"))
			if st.State != tc.state || st.Reason != tc.reason {
				t.Errorf("status = %s/%q, want %s/%q", st.State, st.Reason, tc.state, tc.reason)
			}
			testWantScrubbed(t, st)
			if strings.Contains(st.Message, "127.0.0.1") {
				t.Errorf("message %q holds an address", st.Message)
			}
		})
	}
}

// Criterion 12.
func TestRecordedVPCThroughTheService(t *testing.T) {
	rec := testRecording(t)
	reader, err := awsread.NewReader(awsread.Config{Clients: rec.Clients, ReadTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	src := testRecordedSource(rec, "prod")
	direct, err := reader.Read(context.Background(), src)
	if err != nil {
		t.Fatalf("direct Read: %v", err)
	}
	if len(direct.Objects) == 0 {
		t.Fatal("the recording holds no objects")
	}
	s := testNewService(t, testOptions{aws: reader})
	run := testWatch(t, s, src)
	run.state(t, src.ID, model.SourceConnected)
	snap := testSnapshot(t, s, src.ID)
	if !reflect.DeepEqual(snap.Objects, direct.Objects) {
		t.Errorf("service holds %d objects, the direct read %d, or they differ", len(snap.Objects), len(direct.Objects))
	}
	if len(snap.Problems) != len(direct.Problems) {
		t.Errorf("problems %+v, want %+v", snap.Problems, direct.Problems)
	}
	if d, err := model.ComputeDigest(model.Snapshot{Objects: direct.Objects, Problems: direct.Problems}); err != nil || d != snap.Digest {
		t.Errorf("digest %s, want %s (%v)", snap.Digest, d, err)
	}
}

// testAWSConfig is the pod's own identity over a fake AWS.
func testAWSConfig(fake *testFakeAWS) aws.Config {
	return aws.Config{Region: "eu-central-1", HTTPClient: fake, Credentials: testPodCredentials()}
}
