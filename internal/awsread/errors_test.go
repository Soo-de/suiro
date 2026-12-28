package awsread_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"

	"github.com/Soo-de/suiro/internal/awsread"
)

const (
	testDenied      = "awsread: AWS denied access"
	testUnaccepted  = "awsread: the AWS credentials are missing or were not accepted"
	testNoAnswerFmt = " got no usable answer from AWS (check the network and the region)"
)

func wantNoResult(t *testing.T, res awsread.Result) {
	t.Helper()
	if res.Objects != nil || res.Problems != nil {
		t.Errorf("a result beside the error: %+v", res)
	}
}

func TestErrorTexts(t *testing.T) {
	for err, want := range map[error]string{
		awsread.ErrAccessDenied:      testDenied,
		awsread.ErrCredentials:       testUnaccepted,
		awsread.ErrThrottled:         "awsread: AWS throttled the read",
		awsread.ErrReadTimeout:       "awsread: read timed out",
		awsread.ErrVPCNotFound:       "awsread: the VPC was not found in this region and account",
		awsread.ErrClusterNotFound:   "awsread: the EKS cluster was not found in this region and account",
		awsread.ErrClusterOutsideVPC: "awsread: the EKS cluster belongs to another VPC",
	} {
		if err.Error() != want {
			t.Errorf("%q, want %q", err.Error(), want)
		}
	}
}

// Criteria 21 and 22, over the wire.
func TestWireAccessDenied(t *testing.T) {
	tests := []struct {
		name   string
		denied []string
		want   string
	}{
		{"subnets and databases", []string{"ec2:DescribeSubnets", "rds:DescribeDBInstances"},
			"ec2:DescribeSubnets, rds:DescribeDBInstances"},
		{"the VPC too", []string{"ec2:DescribeVpcs", "ec2:DescribeSubnets", "rds:DescribeDBInstances"},
			"ec2:DescribeSubnets, ec2:DescribeVpcs, rds:DescribeDBInstances"},
		{"the VPC alone", []string{"ec2:DescribeVpcs"}, "ec2:DescribeVpcs"},
		{"an EKS call", []string{"eks:DescribeAddon"}, "eks:DescribeAddon"},
	}
	codes := map[string]string{"ec2": "UnauthorizedOperation", "rds": "AccessDenied", "eks": "AccessDeniedException"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for range 5 {
				synctest.Test(t, func(t *testing.T) {
					w := wantWire()
					w.reply = func(a string, _ int) *fakeReply {
						for _, d := range tt.denied {
							if d == a {
								service, _, _ := strings.Cut(a, ":")
								return wantFailure(a, 403, codes[service], "not allowed")
							}
						}
						return nil
					}
					res, err := testWireRead(t, w)
					want := testDenied + ": missing permission " + tt.want
					if !errors.Is(err, awsread.ErrAccessDenied) || err.Error() != want {
						t.Errorf("got %v, want %q", err, want)
					}
					wantNoResult(t, res)
					for _, a := range testListActions[:9] {
						if w.wantSends(a) == 0 {
							t.Errorf("%s was not called", a)
						}
					}
				})
			}
		})
	}
}

// Rule 3: every access-denied code, a permission named once.
func TestAccessDeniedCodes(t *testing.T) {
	for _, code := range []string{"UnauthorizedOperation", "AccessDenied", "AccessDeniedException", "NotAuthorized"} {
		t.Run(code, func(t *testing.T) {
			d := testFull()
			second := d.nodegroups[0]
			second.NodegroupName = aws.String("ng-b")
			d.nodegroups = append(d.nodegroups, second)
			f := fakeNew(d)
			f.fail = func(a string, _ int) error {
				if a == "eks:DescribeNodegroup" {
					return fakeAPIError(code, "no")
				}
				return nil
			}
			res, err := testRead(t, f, testSource())
			want := testDenied + ": missing permission eks:DescribeNodegroup"
			if !errors.Is(err, awsread.ErrAccessDenied) || err.Error() != want {
				t.Errorf("got %v, want %q", err, want)
			}
			wantNoResult(t, res)
		})
	}
}

// Rules 4 to 6.
func TestErrorCodes(t *testing.T) {
	const action = "ec2:DescribeRouteTables"
	type test struct {
		code, want string
		is         error
	}
	var tests []test
	for _, code := range []string{"AuthFailure", "UnrecognizedClientException", "InvalidClientTokenId", "ExpiredToken",
		"ExpiredTokenException", "InvalidToken", "SignatureDoesNotMatch", "IncompleteSignature"} {
		tests = append(tests, test{code, testUnaccepted, awsread.ErrCredentials})
	}
	for _, code := range []string{"Throttling", "ThrottlingException", "RequestLimitExceeded", "TooManyRequestsException"} {
		tests = append(tests, test{code, "awsread: AWS throttled the read: " + action, awsread.ErrThrottled})
	}
	long := strings.Repeat("a", 65)
	tests = append(tests,
		test{"InvalidParameterValue", "awsread: " + action + " failed: InvalidParameterValue", nil},
		test{"InvalidVpcID.NotFound", "awsread: " + action + " failed: InvalidVpcID.NotFound", nil},
		test{long[:64], "awsread: " + action + " failed: " + long[:64], nil},
		test{long, "awsread: " + action + " failed", nil},
		test{"Has Space", "awsread: " + action + " failed", nil},
		test{"Id" + testAccount, "awsread: " + action + " failed", nil},
		test{"", "awsread: " + action + " failed", nil},
	)
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			f := fakeNew(testFull())
			f.fail = func(a string, _ int) error {
				if a == action {
					return fakeAPIError(tt.code, "AWS words")
				}
				return nil
			}
			res, err := testRead(t, f, testSource())
			if err == nil || err.Error() != tt.want || (tt.is != nil && !errors.Is(err, tt.is)) {
				t.Errorf("got %v, want %q", err, tt.want)
			}
			wantNoResult(t, res)
		})
	}
}

// Criterion 23.
func TestErrorsDropAWSText(t *testing.T) {
	blob := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("encoded authorization message ", 5)))
	message := "User: arn:aws:sts::" + testAccount + ":assumed-role/r/s is not authorized, account " + testAccount +
		". Encoded authorization failure message: " + blob
	for _, code := range []string{"UnauthorizedOperation", "AuthFailure", "InvalidParameterValue", "RequestLimitExceeded"} {
		for _, action := range []string{"ec2:DescribeSubnets", "rds:DescribeDBInstances", "eks:DescribeCluster"} {
			t.Run(code+" "+action, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					w := wantWire()
					w.reply = wantAlways(action, wantFailure(action, 400, code, message))
					_, err := testWireRead(t, w)
					if err == nil {
						t.Fatal("no error")
					}
					for _, s := range []string{"arn:", testAccount, blob, "assumed-role", "Encoded", "req-7f3a"} {
						if strings.Contains(err.Error(), s) {
							t.Errorf("the error holds %q: %v", s, err)
						}
					}
				})
			})
		}
	}
}

// Criterion 24.
func TestCredentialsErrors(t *testing.T) {
	t.Run("STS denies the fetch", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := wantWire()
			cfg := aws.Config{HTTPClient: w, Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{}, &smithy.OperationError{ServiceID: "STS", OperationName: "AssumeRole",
					Err: fakeAPIError("AccessDenied", "arn:aws:iam::"+testAccount+":role/x")}
			})}
			r, err := awsread.NewReader(awsread.Config{Clients: awsread.SDKClients(cfg), ReadTimeout: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			res, err := r.Read(context.Background(), testSource())
			if !errors.Is(err, awsread.ErrCredentials) || errors.Is(err, awsread.ErrAccessDenied) || err.Error() != testUnaccepted {
				t.Errorf("got %v, want %q", err, testUnaccepted)
			}
			wantNoResult(t, res)
			if len(w.requests) != 0 {
				t.Errorf("%d requests sent without credentials", len(w.requests))
			}
		})
	})
	t.Run("EC2 answers AuthFailure", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := wantWire()
			w.reply = wantAlways("ec2:DescribeVpcs", wantFailure("ec2:DescribeVpcs", 401, "AuthFailure", "m"))
			res, err := testWireRead(t, w)
			if !errors.Is(err, awsread.ErrCredentials) || errors.Is(err, awsread.ErrAccessDenied) || err.Error() != testUnaccepted {
				t.Errorf("got %v, want %q", err, testUnaccepted)
			}
			wantNoResult(t, res)
		})
	})
}

// fakeRefreshing is a provider that takes part in the SDK's refresh lifecycle,
// as the STS, web identity and container providers do. Every fetch gives a new
// access key, and its credentials look valid for an hour.
type fakeRefreshing struct{ fetches atomic.Int32 }

func (p *fakeRefreshing) Retrieve(ctx context.Context) (aws.Credentials, error) {
	n := p.fetches.Add(1)
	c, err := testCredentials().Retrieve(ctx)
	c.AccessKeyID = testFetchedKey(n)
	c.CanExpire, c.Expires = true, time.Now().Add(time.Hour)
	return c, err
}

func (p *fakeRefreshing) UsesRefreshLifecycle() bool { return true }

// testFetchedKey is the access key ID of the nth fetch.
func testFetchedKey(n int32) string { return fmt.Sprintf("%s%04d", strings.Repeat("K", 16), n) }

// Criterion 43: AWS calls credentials expired that still look valid. EKS names
// the code ExpiredTokenException. The read that meets the answer may succeed or
// be ErrCredentials; the provider is asked again, and the next read succeeds
// only when signed with a key AWS did not reject.
func TestExpiredCredentialsAreFetchedAgain(t *testing.T) {
	answers := []struct{ action, code string }{
		{"ec2:DescribeVpcs", "ExpiredToken"},
		{"eks:DescribeCluster", "ExpiredTokenException"},
	}
	for _, answer := range answers {
		for _, cached := range []bool{false, true} {
			for _, always := range []bool{false, true} {
				name := answer.action + " plain provider"
				if cached {
					name = answer.action + " CredentialsCache"
				}
				if always {
					name += " always expired"
				}
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						source := &fakeRefreshing{}
						var provider aws.CredentialsProvider = source
						if cached {
							provider = aws.NewCredentialsCache(source)
						}
						w := wantWire()
						// AWS refuses the first key, or every key. One call meets that
						// answer first; after that read the first key is dead for all.
						var dead atomic.Bool
						w.refuse = func(a, key string) *fakeReply {
							first := key == testFetchedKey(1)
							if a == answer.action && (always || first) || first && dead.Load() {
								return wantFailure(a, 400, answer.code, "expired")
							}
							return nil
						}
						cfg := aws.Config{HTTPClient: w, Credentials: provider}
						r, err := awsread.NewReader(awsread.Config{Clients: awsread.SDKClients(cfg), ReadTimeout: time.Hour})
						if err != nil {
							t.Fatal(err)
						}
						wantRefused := func(res awsread.Result, err error) {
							t.Helper()
							if !errors.Is(err, awsread.ErrCredentials) || err.Error() != testUnaccepted {
								t.Errorf("got %v, want %q", err, testUnaccepted)
							}
							wantNoResult(t, res)
						}

						res, err := r.Read(context.Background(), testSource())
						switch {
						case always || err != nil:
							wantRefused(res, err)
						case len(res.Objects) != 12:
							t.Errorf("first read: %d objects, want 12", len(res.Objects))
						}
						if always {
							return
						}
						dead.Store(true)
						res, err = r.Read(context.Background(), testSource())
						if err != nil || len(res.Objects) != 12 {
							t.Errorf("second read: %d objects, %v", len(res.Objects), err)
						}
						if n := source.fetches.Load(); n < 2 {
							t.Errorf("credentials fetched %d times, want the provider asked again", n)
						}
					})
				})
			}
		}
	}
}

// Rule 2 and criterion 25.
func TestNoUsableAnswer(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused by testhost")}
	tests := []struct {
		name, action string
		reply        fakeReply
	}{
		{"refused at once", "ec2:DescribeVpcs", fakeReply{err: refused}},
		{"refused later", "rds:DescribeDBInstances", fakeReply{err: refused}},
		{"XML cut off", "ec2:DescribeSubnets", fakeReply{status: 200, body: "<DescribeSubnetsResponse><subnetSet><item>"}},
		{"not JSON", "eks:DescribeCluster", fakeReply{status: 200, body: "<html>"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := wantWire()
				w.reply = wantAlways(tt.action, &tt.reply)
				res, err := testWireRead(t, w)
				if want := "awsread: " + tt.action + testNoAnswerFmt; err == nil || err.Error() != want {
					t.Errorf("got %v, want %q", err, want)
				}
				wantNoResult(t, res)
			})
		})
	}
}

// A denial outranks the read timeout, and the caller's context outranks both.
func TestErrorPrecedence(t *testing.T) {
	denied := func() *fakeWire {
		w := wantWire()
		w.reply = wantAlways("ec2:DescribeSubnets", wantFailure("ec2:DescribeSubnets", 403, "UnauthorizedOperation", "m"))
		w.hang = "rds:DescribeDBInstances"
		return w
	}
	t.Run("denied then timed out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, err := testWireReader(t, denied(), time.Minute).Read(context.Background(), testSource())
			if !errors.Is(err, awsread.ErrAccessDenied) {
				t.Errorf("got %v, want ErrAccessDenied", err)
			}
		})
	})
	t.Run("denied then cancelled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(time.Second, cancel)
			_, err := testWireReader(t, denied(), time.Minute).Read(ctx, testSource())
			if !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
				t.Errorf("got %v, want context.Canceled", err)
			}
		})
	})
}
