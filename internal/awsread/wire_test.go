package awsread_test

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
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

// The wire shapes are those of AWS's API reference: the EC2 and RDS query
// protocols answer XML, EKS answers REST JSON.

type fakeReply struct {
	status  int
	body    string
	errType string // x-amzn-errortype, EKS only
	err     error  // a transport failure
}

type fakeRequest struct {
	action, host string
	params       url.Values
}

// fakeWire is the HTTPClient under SDKClients.
type fakeWire struct {
	// pages holds the items of each list action, one slice per page.
	pages map[string][][]string
	// reply overrides the answer to the nth send of an action; nil keeps it.
	reply func(action string, n int) *fakeReply
	// refuse, if set, answers by the access key that signed the request, in
	// place of reply; nil keeps the answer.
	refuse func(action, key string) *fakeReply
	// hang blocks an action until its request is cancelled.
	hang string
	// delay is how long each answer takes.
	delay time.Duration

	mu        sync.Mutex
	requests  []fakeRequest
	now, peak int
}

// wantWire answers one VPC with one object of every kind.
func wantWire() *fakeWire {
	one := func(item string) [][]string { return [][]string{{item}} }
	return &fakeWire{pages: map[string][][]string{
		"ec2:DescribeVpcs":              one("<vpcId>vpc-0aaa</vpcId><cidrBlock>10.0.0.0/16</cidrBlock><isDefault>false</isDefault><ownerId>" + testAccount + "</ownerId>"),
		"ec2:DescribeSubnets":           one(wantSubnetXML("subnet-0a")),
		"ec2:DescribeRouteTables":       one("<routeTableId>rtb-0a</routeTableId><vpcId>vpc-0aaa</vpcId>"),
		"ec2:DescribeSecurityGroups":    one("<groupId>sg-0a</groupId><vpcId>vpc-0aaa</vpcId>"),
		"ec2:DescribeNetworkAcls":       one("<networkAclId>acl-0a</networkAclId><vpcId>vpc-0aaa</vpcId>"),
		"ec2:DescribeNetworkInterfaces": one("<networkInterfaceId>eni-0a</networkInterfaceId><subnetId>subnet-0a</subnetId>"),
		"ec2:DescribeNatGateways":       one("<natGatewayId>nat-0a</natGatewayId><subnetId>subnet-0a</subnetId><state>available</state>"),
		"ec2:DescribeInstances":         one("<instanceId>i-0a</instanceId><subnetId>subnet-0a</subnetId>"),
		"rds:DescribeDBInstances":       one(wantDBXML("orders")),
		"eks:ListNodegroups":            one("ng-a"),
	}}
}

func wantSubnetXML(id string) string {
	return "<subnetId>" + id + "</subnetId><vpcId>vpc-0aaa</vpcId>"
}

func wantDBXML(id string) string {
	return "<DBInstanceIdentifier>" + id + "</DBInstanceIdentifier><DBSubnetGroup><VpcId>vpc-0aaa</VpcId></DBSubnetGroup>"
}

var testEC2Sets = map[string]string{
	"DescribeVpcs": "vpcSet", "DescribeSubnets": "subnetSet", "DescribeRouteTables": "routeTableSet",
	"DescribeSecurityGroups": "securityGroupInfo", "DescribeNetworkAcls": "networkAclSet",
	"DescribeNetworkInterfaces": "networkInterfaceSet", "DescribeNatGateways": "natGatewaySet",
	"DescribeInstances": "reservationSet",
}

func (w *fakeWire) Do(req *http.Request) (*http.Response, error) {
	service, _, _ := strings.Cut(req.URL.Host, ".")
	var params url.Values
	var op string
	if service == "eks" {
		params = req.URL.Query()
		parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		switch {
		case len(parts) == 2:
			op = "DescribeCluster"
		case len(parts) == 3 && parts[2] == "node-groups":
			op = "ListNodegroups"
		case len(parts) == 4 && parts[2] == "node-groups":
			op = "DescribeNodegroup"
			params.Set("name", parts[3])
		case len(parts) == 3 && parts[2] == "fargate-profiles":
			op = "ListFargateProfiles"
		case len(parts) == 4 && parts[2] == "fargate-profiles":
			op = "DescribeFargateProfile"
			params.Set("name", parts[3])
		case len(parts) == 4 && parts[2] == "addons":
			op = "DescribeAddon"
		default:
			op = req.URL.Path
		}
	} else {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if params, err = url.ParseQuery(string(raw)); err != nil {
			return nil, err
		}
		op = params.Get("Action")
	}
	action := service + ":" + op

	w.mu.Lock()
	w.requests = append(w.requests, fakeRequest{action, req.URL.Host, params})
	n := 0
	for _, r := range w.requests {
		if r.action == action {
			n++
		}
	}
	w.now++
	w.peak = max(w.peak, w.now)
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.now--
		w.mu.Unlock()
	}()

	if w.hang == action {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	if w.delay > 0 {
		time.Sleep(w.delay)
	}
	var reply *fakeReply
	if w.reply != nil {
		reply = w.reply(action, n)
	}
	if w.refuse != nil {
		// Signature Version 4: "Credential=<access key ID>/<scope>".
		_, signed, _ := strings.Cut(req.Header.Get("Authorization"), "Credential=")
		key, _, _ := strings.Cut(signed, "/")
		reply = w.refuse(action, key)
	}
	if reply == nil {
		r := w.answer(service, op, params)
		reply = &r
	}
	if reply.err != nil {
		return nil, reply.err
	}
	header := http.Header{}
	if service == "eks" {
		header.Set("Content-Type", "application/json")
	} else {
		header.Set("Content-Type", "text/xml")
	}
	if reply.errType != "" {
		header.Set("X-Amzn-Errortype", reply.errType)
	}
	return &http.Response{
		StatusCode: reply.status, Header: header, Request: req,
		Body: io.NopCloser(strings.NewReader(reply.body)),
	}, nil
}

// answer serves a page; the token of page i is "page-i".
func (w *fakeWire) answer(service, op string, params url.Values) fakeReply {
	ok := func(body string) fakeReply { return fakeReply{status: 200, body: body} }
	switch op {
	case "DescribeCluster":
		return ok(`{"cluster":{"name":"lab","version":"1.33","resourcesVpcConfig":{"vpcId":"vpc-0aaa","subnetIds":["subnet-0a"],"securityGroupIds":[],"clusterSecurityGroupId":"sg-0a"}}}`)
	case "DescribeNodegroup":
		return ok(`{"nodegroup":{"nodegroupName":` + strconv.Quote(params.Get("name")) + `,"clusterName":"lab","subnets":["subnet-0a"]}}`)
	case "DescribeFargateProfile":
		return ok(`{"fargateProfile":{"fargateProfileName":` + strconv.Quote(params.Get("name")) + `,"clusterName":"lab",` +
			`"fargateProfileArn":"arn:aws:eks:eu-central-1:` + testAccount + `:fargateprofile/lab/x/y",` +
			`"podExecutionRoleArn":"arn:aws:iam::` + testAccount + `:role/pods","subnets":["subnet-0a"],` +
			`"selectors":[{"namespace":"jobs","labels":{"tier":"batch"}}]}}`)
	case "DescribeAddon":
		return ok(`{"addon":{"addonName":"vpc-cni","addonVersion":"v1.19.0-eksbuild.1"}}`)
	}
	pages := w.pages[service+":"+op]
	token := params.Get(map[string]string{"ec2": "NextToken", "rds": "Marker", "eks": "nextToken"}[service])
	i, _ := strconv.Atoi(strings.TrimPrefix(token, "page-"))
	var items []string
	if i < len(pages) {
		items = pages[i]
	}
	next := ""
	if i+1 < len(pages) {
		next = "page-" + strconv.Itoa(i+1)
	}
	var b strings.Builder
	switch service {
	case "eks":
		quoted := make([]string, len(items))
		for k, it := range items {
			quoted[k] = strconv.Quote(it)
		}
		list := "nodegroups"
		if op == "ListFargateProfiles" {
			list = "fargateProfileNames"
		}
		b.WriteString(`{"` + list + `":[` + strings.Join(quoted, ",") + `]`)
		if next != "" {
			b.WriteString(`,"nextToken":"` + next + `"`)
		}
		b.WriteString(`}`)
	case "rds":
		b.WriteString("<" + op + "Response><" + op + "Result><DBInstances>")
		for _, it := range items {
			b.WriteString("<DBInstance>" + it + "</DBInstance>")
		}
		b.WriteString("</DBInstances>")
		if next != "" {
			b.WriteString("<Marker>" + next + "</Marker>")
		}
		b.WriteString("</" + op + "Result></" + op + "Response>")
	default:
		set := testEC2Sets[op]
		b.WriteString("<" + op + "Response><requestId>r</requestId><" + set + ">")
		for _, it := range items {
			if op == "DescribeInstances" {
				it = "<reservationId>r-0a</reservationId><instancesSet><item>" + it + "</item></instancesSet>"
			}
			b.WriteString("<item>" + it + "</item>")
		}
		b.WriteString("</" + set + ">")
		if next != "" {
			b.WriteString("<nextToken>" + next + "</nextToken>")
		}
		b.WriteString("</" + op + "Response>")
	}
	return ok(b.String())
}

// wantFailure is an AWS error answer in the service's own shape.
func wantFailure(action string, status int, code, message string) *fakeReply {
	switch service, _, _ := strings.Cut(action, ":"); service {
	case "eks":
		return &fakeReply{status: status, errType: code, body: `{"message":` + strconv.Quote(message) + `}`}
	case "rds":
		return &fakeReply{status: status, body: "<ErrorResponse><Error><Type>Sender</Type><Code>" + code +
			"</Code><Message>" + message + "</Message></Error><RequestId>req-7f3a</RequestId></ErrorResponse>"}
	default:
		return &fakeReply{status: status, body: "<Response><Errors><Error><Code>" + code +
			"</Code><Message>" + message + "</Message></Error></Errors><RequestID>req-7f3a</RequestID></Response>"}
	}
}

// wantAlways answers one action with the same failure every time.
func wantAlways(action string, r *fakeReply) func(string, int) *fakeReply {
	return func(a string, _ int) *fakeReply {
		if a == action {
			return r
		}
		return nil
	}
}

func (w *fakeWire) wantSends(action string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, r := range w.requests {
		if r.action == action {
			n++
		}
	}
	return n
}

// testCredentials builds static credentials at run time.
func testCredentials() aws.CredentialsProvider {
	return aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: strings.Repeat("K", 20), SecretAccessKey: strings.Repeat("s", 40)}, nil
	})
}

func testWireReader(t *testing.T, w *fakeWire, timeout time.Duration) *awsread.Reader {
	t.Helper()
	cfg := aws.Config{HTTPClient: w, Credentials: testCredentials()}
	r, err := awsread.NewReader(awsread.Config{Clients: awsread.SDKClients(cfg), ReadTimeout: timeout})
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	return r
}

func testWireRead(t *testing.T, w *fakeWire) (awsread.Result, error) {
	t.Helper()
	return testWireReader(t, w, time.Hour).Read(context.Background(), testSource())
}

func wantIDs(res awsread.Result, kind model.ObjectKind) []string {
	var ids []string
	for _, o := range res.Objects {
		if o.Kind == kind {
			ids = append(ids, o.Origin.Resource)
		}
	}
	return ids
}

var testListActions = []string{
	"ec2:DescribeVpcs", "ec2:DescribeSubnets", "ec2:DescribeRouteTables", "ec2:DescribeSecurityGroups",
	"ec2:DescribeNetworkAcls", "ec2:DescribeNetworkInterfaces", "ec2:DescribeNatGateways",
	"ec2:DescribeInstances", "rds:DescribeDBInstances", "eks:ListNodegroups",
}

// Criteria 12 and 42.
func TestWireRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := wantWire()
		// A second page of the two lists that ask for managed resources; the
		// object repeats, so it is read once.
		managed := []string{"ec2:DescribeInstances", "ec2:DescribeNetworkInterfaces"}
		for _, a := range managed {
			w.pages[a] = [][]string{w.pages[a][0], w.pages[a][0]}
		}
		res, err := testWireRead(t, w)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(res.Objects) != 12 {
			t.Errorf("%d objects, want one of each of 12 kinds: %+v", len(res.Objects), res.Objects)
		}
		seen := map[string]bool{}
		for _, r := range w.requests {
			seen[r.action] = true
			if slices.Contains(managed, r.action) {
				if got := r.params.Get("IncludeManagedResources"); got != "true" {
					t.Errorf("%s (token %q): IncludeManagedResources = %q, want true", r.action, r.params.Get("NextToken"), got)
				}
			} else if r.params.Has("IncludeManagedResources") {
				t.Errorf("%s carries IncludeManagedResources", r.action)
			}
			service, _, _ := strings.Cut(r.action, ":")
			if want := service + ".eu-central-1.amazonaws.com"; r.host != want {
				t.Errorf("%s went to %s, want %s", r.action, r.host, want)
			}
			if slices.Contains(testListActions, r.action) {
				size := map[string]string{"ec2": "MaxResults", "rds": "MaxRecords", "eks": "maxResults"}[service]
				if got := r.params.Get(size); got != "100" {
					t.Errorf("%s: %s = %q, want 100", r.action, size, got)
				}
			}
			if service == "ec2" {
				p := r.params
				if p.Get("Filter.1.Name") != "vpc-id" || p.Get("Filter.1.Value.1") != "vpc-0aaa" ||
					p.Has("Filter.1.Value.2") || p.Has("Filter.2.Name") {
					t.Errorf("%s: filters %v", r.action, p)
				}
			}
		}
		for _, a := range managed {
			if n := w.wantSends(a); n != 2 {
				t.Errorf("%s: %d sends, want both pages", a, n)
			}
		}
		for _, a := range testListActions {
			if !seen[a] {
				t.Errorf("%s was not called", a)
			}
		}
		if w.requests[0].action != "ec2:DescribeVpcs" {
			t.Errorf("first call %s, want ec2:DescribeVpcs", w.requests[0].action)
		}
	})
}

// Criteria 13 and 14.
func TestWirePages(t *testing.T) {
	tests := []struct {
		name  string
		pages [][]string
		want  []string
	}{
		{"an empty middle page with a token", [][]string{{wantSubnetXML("subnet-0a")}, {}, {wantSubnetXML("subnet-0c")}}, []string{"subnet-0a", "subnet-0c"}},
		{"an object on two pages", [][]string{{wantSubnetXML("subnet-0a"), wantSubnetXML("subnet-0b")}, {wantSubnetXML("subnet-0b")}}, []string{"subnet-0a", "subnet-0b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := wantWire()
				w.pages["ec2:DescribeSubnets"] = tt.pages
				res, err := testWireRead(t, w)
				if err != nil {
					t.Fatalf("Read: %v", err)
				}
				if got := wantIDs(res, model.KindSubnet); !slices.Equal(got, tt.want) {
					t.Errorf("subnets %q, want %q", got, tt.want)
				}
			})
		})
	}
	t.Run("databases and node groups", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := wantWire()
			w.pages["rds:DescribeDBInstances"] = [][]string{{wantDBXML("a")}, {}, {wantDBXML("b")}}
			w.pages["eks:ListNodegroups"] = [][]string{{"ng-a"}, {}, {"ng-b"}}
			res, err := testWireRead(t, w)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got := wantIDs(res, model.KindDBInstance); !slices.Equal(got, []string{"a", "b"}) {
				t.Errorf("databases %q", got)
			}
			if got := wantIDs(res, model.KindNodegroup); !slices.Equal(got, []string{"ng-a", "ng-b"}) {
				t.Errorf("node groups %q", got)
			}
		})
	})
}

// Criterion 46. The fake wraps each instance of a page in its own reservation.
func TestWireReservations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := wantWire()
		w.pages["ec2:DescribeInstances"] = [][]string{{
			"<instanceId>i-0a</instanceId><subnetId>subnet-0a</subnetId>",
			"<instanceId>i-0b</instanceId><subnetId>subnet-0a</subnetId>",
		}}
		res, err := testWireRead(t, w)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if got := wantIDs(res, model.KindInstance); !slices.Equal(got, []string{"i-0a", "i-0b"}) {
			t.Errorf("instances %q", got)
		}
	})
}

// Criterion 45: the first page is answered, the second never is.
func TestWireLaterPageFails(t *testing.T) {
	lists := []struct {
		action, denied string
		pages          [][]string
	}{
		{"ec2:DescribeSubnets", "UnauthorizedOperation", [][]string{{wantSubnetXML("subnet-0a")}, {wantSubnetXML("subnet-0b")}}},
		{"rds:DescribeDBInstances", "AccessDenied", [][]string{{wantDBXML("a")}, {wantDBXML("b")}}},
		{"eks:ListNodegroups", "AccessDeniedException", [][]string{{"ng-a"}, {"ng-b"}}},
	}
	for _, list := range lists {
		throttle := map[string]string{"ec2": "RequestLimitExceeded", "rds": "Throttling", "eks": "ThrottlingException"}
		service, _, _ := strings.Cut(list.action, ":")
		failures := []struct {
			name   string
			status int
			code   string
			want   string
			sends  int // the first page and every attempt at the second
		}{
			{"HTTP 500", 500, "InternalError", "awsread: " + list.action + " failed: InternalError", 6},
			{"throttled", 400, throttle[service], "awsread: AWS throttled the read: " + list.action, 6},
			{"denied", 403, list.denied, testDenied + ": missing permission " + list.action, 2},
		}
		for _, f := range failures {
			t.Run(list.action+" "+f.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					w := wantWire()
					w.pages[list.action] = list.pages
					w.reply = func(a string, n int) *fakeReply {
						if a == list.action && n > 1 {
							return wantFailure(a, f.status, f.code, "m")
						}
						return nil
					}
					res, err := testWireRead(t, w)
					if err == nil || err.Error() != f.want {
						t.Errorf("got %v, want %q", err, f.want)
					}
					wantNoResult(t, res)
					if n := w.wantSends(list.action); n != f.sends {
						t.Errorf("%d sends, want %d", n, f.sends)
					}
				})
			})
		}
	}
}

// Criterion 15.
func TestWireCallsInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := wantWire()
		w.delay = time.Second
		if _, err := testWireRead(t, w); err != nil {
			t.Fatalf("Read: %v", err)
		}
		if w.peak > 4 {
			t.Errorf("%d calls in flight, want at most 4", w.peak)
		}
	})
}

// Criteria 16 and 17, with each service's throttling answer.
func TestWireThrottling(t *testing.T) {
	tests := []struct {
		action string
		status int
		code   string
	}{
		{"ec2:DescribeSubnets", 503, "RequestLimitExceeded"},
		{"rds:DescribeDBInstances", 400, "Throttling"},
		{"eks:DescribeCluster", 429, "ThrottlingException"},
	}
	for _, tt := range tests {
		t.Run("twice "+tt.action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := wantWire()
				w.reply = func(a string, n int) *fakeReply {
					if a == tt.action && n <= 2 {
						return wantFailure(a, tt.status, tt.code, "slow down")
					}
					return nil
				}
				res, err := testWireRead(t, w)
				if err != nil {
					t.Fatalf("Read: %v", err)
				}
				if len(res.Objects) != 12 {
					t.Errorf("%d objects, want 12", len(res.Objects))
				}
				if n := w.wantSends(tt.action); n != 3 {
					t.Errorf("%d sends, want 3", n)
				}
			})
		})
		t.Run("always "+tt.action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := wantWire()
				w.reply = wantAlways(tt.action, wantFailure(tt.action, tt.status, tt.code, "slow down"))
				res, err := testWireRead(t, w)
				want := "awsread: AWS throttled the read: " + tt.action
				if !errors.Is(err, awsread.ErrThrottled) || err.Error() != want {
					t.Errorf("got %v, want %q", err, want)
				}
				if res.Objects != nil || res.Problems != nil {
					t.Errorf("a result beside the error: %+v", res)
				}
				if n := w.wantSends(tt.action); n != 5 {
					t.Errorf("%d sends, want 5", n)
				}
			})
		})
	}
}

// The attempt limit holds whatever the config asks for, and SDKClients leaves
// the config alone. Criterion 44 is the Retryer case.
func TestSDKClientsAttempts(t *testing.T) {
	retryer := func() aws.Retryer {
		return retry.NewStandard(func(o *retry.StandardOptions) { o.MaxAttempts = 20 })
	}
	tests := []struct {
		name     string
		attempts int
		retryer  func() aws.Retryer
	}{
		{"RetryMaxAttempts", 20, nil},
		{"Retryer", 0, retryer},
		{"both", 20, retryer},
	}
	throttles := map[string]string{
		"ec2:DescribeVpcs": "RequestLimitExceeded", "rds:DescribeDBInstances": "Throttling",
		"eks:DescribeCluster": "ThrottlingException",
	}
	for _, tt := range tests {
		for action, code := range throttles {
			t.Run(tt.name+" "+action, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					w := wantWire()
					w.reply = wantAlways(action, wantFailure(action, 400, code, "m"))
					cfg := aws.Config{HTTPClient: w, Credentials: testCredentials(), Region: "us-east-1",
						RetryMaxAttempts: tt.attempts, Retryer: tt.retryer}
					r, err := awsread.NewReader(awsread.Config{Clients: awsread.SDKClients(cfg), ReadTimeout: time.Hour})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := r.Read(context.Background(), testSource()); !errors.Is(err, awsread.ErrThrottled) {
						t.Errorf("got %v", err)
					}
					if n := w.wantSends(action); n != 5 {
						t.Errorf("%d sends, want 5", n)
					}
					if cfg.Region != "us-east-1" || cfg.RetryMaxAttempts != tt.attempts {
						t.Errorf("the config changed: region %q, attempts %d", cfg.Region, cfg.RetryMaxAttempts)
					}
					service, _, _ := strings.Cut(action, ":")
					want := service + ".eu-central-1.amazonaws.com"
					if i := slices.IndexFunc(w.requests, func(r fakeRequest) bool { return r.action == action }); i < 0 || w.requests[i].host != want {
						t.Errorf("not sent to %s, the source's region", want)
					}
				})
			})
		}
	}
}

// Criterion 18.
func TestWireReadTimeout(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*fakeWire)
	}{
		{"during the backoff", func(w *fakeWire) {
			w.reply = wantAlways("ec2:DescribeSubnets", wantFailure("ec2:DescribeSubnets", 503, "RequestLimitExceeded", "m"))
		}},
		{"during the VPC call", func(w *fakeWire) { w.hang = "ec2:DescribeVpcs" }},
		{"during a later call", func(w *fakeWire) { w.hang = "eks:DescribeAddon" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := wantWire()
				tt.setup(w)
				res, err := testWireReader(t, w, 100*time.Millisecond).Read(context.Background(), testSource())
				if !errors.Is(err, awsread.ErrReadTimeout) || errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("got %v, want ErrReadTimeout only", err)
				}
				if res.Objects != nil || res.Problems != nil {
					t.Errorf("a result beside the error: %+v", res)
				}
			})
		})
	}
}

// Criterion 19: the caller's own context error, as is.
func TestWireCallerContext(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := wantWire()
			w.hang = "ec2:DescribeSubnets"
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(time.Second, cancel)
			_, err := testWireReader(t, w, time.Hour).Read(ctx, testSource())
			if !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
				t.Errorf("got %v, want context.Canceled", err)
			}
		})
	})
	t.Run("deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := wantWire()
			w.hang = "ec2:DescribeSubnets"
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, err := testWireReader(t, w, time.Hour).Read(ctx, testSource())
			if !errors.Is(err, context.DeadlineExceeded) || errors.Unwrap(err) != nil {
				t.Errorf("got %v, want context.DeadlineExceeded", err)
			}
		})
	})
}

// Criterion 20.
func TestWireServerError(t *testing.T) {
	for _, action := range []string{"ec2:DescribeSubnets", "rds:DescribeDBInstances", "eks:DescribeNodegroup"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := wantWire()
				code := "InternalError"
				w.reply = wantAlways(action, wantFailure(action, 500, code, "boom"))
				res, err := testWireRead(t, w)
				if want := "awsread: " + action + " failed: " + code; err == nil || err.Error() != want {
					t.Errorf("got %v, want %q", err, want)
				}
				if res.Objects != nil || res.Problems != nil {
					t.Errorf("a result beside the error: %+v", res)
				}
			})
		})
	}
}
