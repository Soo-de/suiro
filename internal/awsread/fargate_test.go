package awsread_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

func testFargateProfile(name string) ekstypes.FargateProfile {
	s := aws.String
	return ekstypes.FargateProfile{
		FargateProfileName:  s(name),
		ClusterName:         s("lab"),
		FargateProfileArn:   s("arn:aws:eks:eu-central-1:" + testAccount + ":fargateprofile/lab/" + name + "/x"),
		PodExecutionRoleArn: s("arn:aws:iam::" + testAccount + ":role/pods"),
		Subnets:             []string{"subnet-0a"},
		Tags:                map[string]string{"team": "SENTINEL-fargate"},
		Selectors: []ekstypes.FargateProfileSelector{
			{Namespace: s("jobs-*"), Labels: map[string]string{"tier": "batch"}},
			{Namespace: s("web")},
		},
	}
}

func testWithFargate(names ...string) fakeData {
	d := testFull()
	for _, n := range names {
		d.fargate = append(d.fargate, testFargateProfile(n))
	}
	return d
}

// Criterion 14, with the object's kind, key and body.
func TestReadFargateProfiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := wantWire()
		w.pages["eks:ListFargateProfiles"] = [][]string{{"fp-b"}, {"fp-a"}}
		res, err := testWireRead(t, w)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if got := wantIDs(res, model.KindFargateProfile); !slices.Equal(got, []string{"fp-a", "fp-b"}) {
			t.Fatalf("Fargate profiles %q", got)
		}
		if !slices.IsSortedFunc(res.Objects, func(a, b model.Object) int { return strings.Compare(string(a.Key), string(b.Key)) }) {
			t.Error("objects are not sorted by key")
		}
		for _, o := range res.Objects {
			if o.Kind != model.KindFargateProfile {
				continue
			}
			id := o.Origin.Resource
			if o.Key != model.NewObjectKey(model.KindFargateProfile, "", id) || o.Origin.Source != "aws/prod" {
				t.Errorf("key %s origin %+v", o.Key, o.Origin)
			}
			wantBodyText := `{"FargateProfileName":"` + id + `","ClusterName":"lab",` +
				`"Selectors":[{"Namespace":"jobs","Labels":{"tier":"batch"}}]}`
			if got := wantJSON(t, o.Body); !reflect.DeepEqual(got, wantJSON(t, []byte(wantBodyText))) {
				t.Errorf("body %s, want %s", o.Body, wantBodyText)
			}
		}
		if n := w.wantSends("eks:ListFargateProfiles"); n != 2 {
			t.Errorf("%d list calls, want both pages", n)
		}
		if n := w.wantSends("eks:DescribeFargateProfile"); n != 2 {
			t.Errorf("%d describe calls, want 2", n)
		}
		for _, r := range w.requests {
			if r.action == "eks:ListFargateProfiles" && r.params.Get("maxResults") != "100" {
				t.Errorf("maxResults = %q, want 100", r.params.Get("maxResults"))
			}
		}
	})
}

// testSlowDescribe records how many DescribeFargateProfile calls run at once.
type testSlowDescribe struct {
	*fakeCloud
	now, peak *atomic.Int32
}

func (s testSlowDescribe) DescribeFargateProfile(ctx context.Context, in *eks.DescribeFargateProfileInput, opts ...func(*eks.Options)) (*eks.DescribeFargateProfileOutput, error) {
	n := s.now.Add(1)
	defer s.now.Add(-1)
	for {
		old := s.peak.Load()
		if n <= old || s.peak.CompareAndSwap(old, n) {
			break
		}
	}
	time.Sleep(time.Second)
	return s.fakeCloud.DescribeFargateProfile(ctx, in, opts...)
}

func TestReadDescribesFargateProfilesOneAfterAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := fakeNew(testWithFargate("fp-a", "fp-b", "fp-c"))
		var now, peak atomic.Int32
		clients := awsread.Clients{EC2: f, RDS: f, EKS: testSlowDescribe{f, &now, &peak}}
		r, err := awsread.NewReader(awsread.Config{
			Clients: func(model.AWSSource) awsread.Clients { return clients }, ReadTimeout: time.Hour,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Read(context.Background(), testSource()); err != nil {
			t.Fatalf("Read: %v", err)
		}
		if peak.Load() != 1 {
			t.Errorf("%d describe calls in flight, want 1", peak.Load())
		}
	})
}

// Criterion 15.
func TestReadFargateDenied(t *testing.T) {
	for _, action := range []string{"eks:ListFargateProfiles", "eks:DescribeFargateProfile"} {
		t.Run(action, func(t *testing.T) {
			f := fakeNew(testWithFargate("fp-a", "fp-b"))
			f.fail = func(a string, _ int) error {
				if a == action {
					return fakeAPIError("AccessDeniedException", "no")
				}
				return nil
			}
			res, err := testRead(t, f, testSource())
			want := testDenied + ": missing permission " + action
			if !errors.Is(err, awsread.ErrAccessDenied) || err.Error() != want {
				t.Errorf("got %v, want %q", err, want)
			}
			wantNoResult(t, res)
		})
	}
}

// Criterion 16.
func TestReadFargateGone(t *testing.T) {
	t.Run("profile between list and describe", func(t *testing.T) {
		d := testWithFargate("fp-a")
		d.goneFargate = []string{"fp-gone"}
		res, err := testRead(t, fakeNew(d), testSource())
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if got := wantIDs(res, model.KindFargateProfile); !slices.Equal(got, []string{"fp-a"}) || len(res.Objects) != 13 {
			t.Errorf("profiles %q, %d objects", got, len(res.Objects))
		}
		if len(res.Problems) != 0 {
			t.Errorf("problems %+v", res.Problems)
		}
	})
	t.Run("cluster at the list", func(t *testing.T) {
		f := fakeNew(testWithFargate("fp-a"))
		f.fail = func(a string, _ int) error {
			if a == "eks:ListFargateProfiles" {
				return &ekstypes.ResourceNotFoundException{}
			}
			return nil
		}
		res, err := testRead(t, f, testSource())
		if !errors.Is(err, awsread.ErrClusterNotFound) {
			t.Errorf("got %v, want ErrClusterNotFound", err)
		}
		wantNoResult(t, res)
	})
}

// Criterion 17.
func TestReadWithoutFargate(t *testing.T) {
	t.Run("no cluster name", func(t *testing.T) {
		f := fakeNew(testWithFargate("fp-a"))
		src := testSource()
		src.AWS.ClusterName = ""
		res, err := testRead(t, f, src)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if n := f.wantCount("eks:ListFargateProfiles") + f.wantCount("eks:DescribeFargateProfile"); n != 0 {
			t.Errorf("%d Fargate calls", n)
		}
		if got := wantIDs(res, model.KindFargateProfile); len(got) != 0 {
			t.Errorf("profiles %q", got)
		}
	})
	t.Run("cluster without profiles", func(t *testing.T) {
		f := fakeNew(testFull())
		res, err := testRead(t, f, testSource())
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(res.Objects) != 12 || len(res.Problems) != 0 {
			t.Errorf("%d objects, problems %+v", len(res.Objects), res.Problems)
		}
		if n := f.wantCount("eks:ListFargateProfiles"); n != 1 {
			t.Errorf("%d list calls, want 1", n)
		}
		if n := f.wantCount("eks:DescribeFargateProfile"); n != 0 {
			t.Errorf("%d describe calls, want 0", n)
		}
	})
}

// Criterion 18.
func TestReadFargateSubnetsMakeNoSecondPass(t *testing.T) {
	d := testWithFargate("fp-a")
	d.fargate[0].Subnets = []string{"subnet-not-read"}
	f := fakeNew(d)
	res, err := testRead(t, f, testSource())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if n := f.wantCount("ec2:DescribeVpcs"); n != 1 {
		t.Errorf("%d passes, want 1", n)
	}
	if got := wantIDs(res, model.KindFargateProfile); !slices.Equal(got, []string{"fp-a"}) || len(res.Problems) != 0 {
		t.Errorf("profiles %q, problems %+v", got, res.Problems)
	}
}

func TestReadFargateProfileWithoutID(t *testing.T) {
	d := testWithFargate("fp-a")
	d.fargate[0].FargateProfileName = nil
	f := fakeNew(d)
	clients := awsread.Clients{EC2: f, RDS: f, EKS: fakeNameless{f}}
	r, err := awsread.NewReader(awsread.Config{
		Clients: func(model.AWSSource) awsread.Clients { return clients }, ReadTimeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Read(context.Background(), testSource())
	const want = "awsread: eks:DescribeFargateProfile returned an object without an ID"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	wantNoResult(t, res)
}
