package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

var testBundleSourcesAt = time.Date(2026, 12, 8, 9, 13, 52, 0, time.UTC)

// testBundleSourcesRead is a read of id with a commit and finish time.
func testBundleSourcesRead(t *testing.T, id model.SourceID, pr int) model.Snapshot {
	t.Helper()
	s := testutil.Snapshot(t, model.ReadKey{Source: id, PullRequest: pr}, "a.yaml", testAPIManifests)
	s.Revision, s.ReadFinishedAt = "R", testBundleSourcesAt
	return s
}

func testBundleSourcesList(t *testing.T, srv *httptest.Server, env string) []api.RegisteredSource {
	t.Helper()
	var l api.SourceList
	testServerGet(t, srv, "listSources", "/api/v1/environments/"+env+"/sources", &l)
	return l.Items
}

func TestBundleSourcesRead(t *testing.T) {
	unread := testutil.Snapshot(t, model.ReadKey{Source: "shop/front"}, "f.yaml", testFrontManifests)
	b := testutil.NewBundle("lab").
		Git(testBundleSourcesRead(t, "payments/api", 0), "payments").
		Git(unread, "shop").
		Problem(testProblem(model.ReasonSourceUnread, "shop/front")).
		Build(t)
	b.Snapshots = b.Snapshots[:1]
	if b.Snapshots[0].Key.Source != "payments/api" {
		t.Fatalf("fixture: kept snapshot of %s", b.Snapshots[0].Key.Source)
	}
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{"lab.json": b}))

	items := testBundleSourcesList(t, srv, "lab")
	if len(items) != 2 || items[0].ID != "payments/api" || items[1].ID != "shop/front" {
		t.Fatalf("items = %+v, want payments/api and shop/front", items)
	}
	if items[0].Revision != "R" || !items[0].ReadAt.Equal(testBundleSourcesAt) {
		t.Errorf("payments/api = %+v, want revision R and its finish time", items[0])
	}
	if items[1].Revision != "" || !items[1].ReadAt.IsZero() {
		t.Errorf("shop/front = %+v, want no revision or readAt", items[1])
	}
	for _, it := range items {
		if it.State != "" || it.Reason != "" || it.Message != "" {
			t.Errorf("%s has state %q, reason %q, message %q; bundle mode has none", it.ID, it.State, it.Reason, it.Message)
		}
	}
}

// bundleHandler refuses an aws source, so this goes through bundleSources.
func TestBundleSourcesIgnoreAWS(t *testing.T) {
	aws := testutil.Snapshot(t, model.ReadKey{Source: "aws/lab"}, "aws", "")
	b := testutil.NewBundle("lab").
		Git(testBundleSourcesRead(t, "payments/api", 0), "payments").
		Git(testBundleSourcesRead(t, "shop/front", 0), "shop").
		AWS(aws).Build(t)
	got := bundleSources(b)
	if len(got) != 2 || got[0].ID != "payments/api" || got[1].ID != "shop/front" {
		t.Errorf("bundleSources = %+v, want the two git sources", got)
	}
}

func TestBundleSourcesPullRequestReadIsNotShown(t *testing.T) {
	pr := testPullRequest
	b := testutil.NewBundle("lab").PullRequest(pr).
		Git(testBundleSourcesRead(t, "payments/api", pr.Number), "payments").
		Git(testBundleSourcesRead(t, "shop/front", pr.Number), "shop").
		Build(t)
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{"review.json": b}))
	items := testBundleSourcesList(t, srv, "review")
	if len(items) != 2 {
		t.Fatalf("items = %+v, want two", items)
	}
	for _, it := range items {
		if it.Revision != "" || !it.ReadAt.IsZero() {
			t.Errorf("%s = %+v, want no revision or readAt for a pull request read", it.ID, it)
		}
	}
}

func TestBundleSourcesUnknownEnvironment(t *testing.T) {
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{"lab.json": testValidBundle(t)}))
	resp, err := srv.Client().Get(srv.URL + "/api/v1/environments/staging/sources")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var p struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNotFound || p.Code != "environment-not-found" {
		t.Errorf("status %d code %q, want 404 environment-not-found", resp.StatusCode, p.Code)
	}
}

func TestBundleSourcesNoGit(t *testing.T) {
	got := bundleSources(model.Bundle{Environment: "lab", Sources: []model.Source{
		{ID: "aws/lab", Kind: model.SourceAWS, Environment: "lab", AWS: &model.AWSSource{}},
	}})
	if len(got) != 0 {
		t.Errorf("bundleSources = %+v, want none", got)
	}
}
