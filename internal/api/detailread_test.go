package api_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// detailReadSpy records the Paths calls made to the store it wraps.
type detailReadSpy struct {
	api.AnalysisReader
	calls []sumCall
	err   error
}

func (r *detailReadSpy) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	r.calls = append(r.calls, sumCall{f, p})
	if r.err != nil {
		return store.PathPage{}, r.err
	}
	return r.AnalysisReader.Paths(ctx, id, f, p)
}

// detailReadSetup serves a, saved in a memory store, through a spy.
func detailReadSetup(t *testing.T, a testutil.Listed) (http.Handler, *detailReadSpy, *detailExplainer, string) {
	t.Helper()
	s := memory.New(time.Now)
	id, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	spy := &detailReadSpy{AnalysisReader: s}
	ex := detailOK()
	o := handlerOptions(spy, handlerLister{}, &bytes.Buffer{})
	o.Explainer = ex
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	return h, spy, ex, "/api/v1/analyses/" + pathsID(id)
}

func TestGetPathDetailReadsOnlyTheAskedKey(t *testing.T) {
	a := sumAnalysis(12000)
	// The last path lies well past the first page.
	for _, key := range []model.PathKey{a.Paths[0].Key, a.Paths[len(a.Paths)-1].Key} {
		h, spy, ex, base := detailReadSetup(t, a)
		q := detailQuery(key.Source, key.Destination, fmt.Sprintf("tcp/%d", key.Ports.From))
		status, body, _ := handlerGet(t, h, "getPathDetail", base+"/paths/detail?"+q)
		if status != http.StatusOK {
			t.Fatalf("status = %d; body %s", status, body)
		}
		if ex.called() != 1 || ex.key != key {
			t.Errorf("Explain called %d times with %v, want once with %v", ex.called(), ex.key, key)
		}
		if len(spy.calls) != 1 {
			t.Fatalf("%d path reads, want 1", len(spy.calls))
		}
		c := spy.calls[0]
		want := store.PathFilter{Source: key.Source, Destination: key.Destination, Ports: &key.Ports}
		if !reflect.DeepEqual(c.filter, want) {
			t.Errorf("filter = %+v ports %+v, want %+v ports %+v", c.filter, c.filter.Ports, want, want.Ports)
		}
		if c.page.Limit < 0 || c.page.Limit > sumPageLimit {
			t.Errorf("limit = %d", c.page.Limit)
		}
	}
}

func TestGetPathDetailAsksWithTheFirstPort(t *testing.T) {
	h, spy, _, base := detailReadSetup(t, storetest.Lab())
	q := detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")
	if status, body, _ := handlerGet(t, h, "getPathDetail", base+"/paths/detail?"+q); status != http.StatusOK {
		t.Fatalf("status = %d; body %s", status, body)
	}
	want := model.PortRange{Protocol: model.ProtocolTCP, From: 30000, To: 30000}
	if len(spy.calls) != 1 || spy.calls[0].filter.Ports == nil || *spy.calls[0].filter.Ports != want {
		t.Errorf("calls = %+v, want one for ports %+v", spy.calls, want)
	}
}

// Ports that only overlap a path, even from its first port, are not its key.
func TestGetPathDetailOverlapIsNotTheKey(t *testing.T) {
	for _, ports := range []string{"tcp/30000", "tcp/30000-30001", "tcp/30000-65535", "tcp/32767", "tcp/29000-30000"} {
		t.Run(ports, func(t *testing.T) {
			h, _, ex, base := detailReadSetup(t, storetest.Lab())
			q := detailQuery(storetest.LabWeb, storetest.LabAPI, ports)
			status, body, _ := handlerGet(t, h, "getPathDetail", base+"/paths/detail?"+q)
			pathsWantProblem(t, status, body, 404, "path-not-found", "")
			if ex.called() != 0 {
				t.Errorf("Explain called %d times", ex.called())
			}
		})
	}
}

func TestGetPathDetailRefusals(t *testing.T) {
	tests := []struct {
		name     string
		analysis testutil.Listed
		query    string
		status   int
		code     string
	}{
		{
			"protocol all", storetest.Lab(),
			detailQuery(storetest.LabWeb, storetest.LabAPI, "all/0-65535"), 400, "invalid-parameter",
		},
		{
			"unknown endpoint", storetest.Lab(),
			detailQuery("k8s:apps/Deployment/shop/nope", storetest.LabAPI, "tcp/80"), 404, "endpoint-not-found",
		},
		{
			"failed analysis", storetest.Failed(),
			detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/80"), 409, "analysis-failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _, ex, base := detailReadSetup(t, tt.analysis)
			status, body, _ := handlerGet(t, h, "getPathDetail", base+"/paths/detail?"+tt.query)
			pathsWantProblem(t, status, body, tt.status, tt.code, "")
			if ex.called() != 0 {
				t.Errorf("Explain called %d times", ex.called())
			}
		})
	}
}

func TestGetPathDetailPathReadError(t *testing.T) {
	h, spy, ex, base := detailReadSetup(t, storetest.Lab())
	spy.err = handlerBackendFailure()
	q := detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")
	status, body, _ := handlerGet(t, h, "getPathDetail", base+"/paths/detail?"+q)
	pathsWantProblem(t, status, body, 500, "internal-error", "")
	if ex.called() != 0 || bytes.Contains(body, []byte("secret-backend-failure")) {
		t.Errorf("Explain called %d times; body %s", ex.called(), body)
	}
}

// No request asks the store for more than 5,000 paths at once.
func TestNoRequestAsksForMoreThanOnePage(t *testing.T) {
	a := sumAnalysis(12000)
	first := a.Paths[0].Key
	targets := []struct{ operation, suffix string }{
		{"getAnalysis", ""},
		{"listPaths", "/paths?namespace=shop"},
		{"listPaths", "/paths?namespace=shop&limit=1000"},
		{"listPaths", "/paths?namespace=shop&limit=100000000"},
		{"getPathDetail", "/paths/detail?" + detailQuery(first.Source, first.Destination, "tcp/1")},
	}
	for _, tt := range targets {
		h, spy, _, base := detailReadSetup(t, a)
		handlerGet(t, h, tt.operation, base+tt.suffix)
		for _, c := range spy.calls {
			if c.page.Limit < 0 || c.page.Limit > sumPageLimit {
				t.Errorf("%s%s: asked for %d paths", tt.operation, tt.suffix, c.page.Limit)
			}
		}
	}
}
