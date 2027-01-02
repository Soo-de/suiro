package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

var testLiveSourcesReadAt = time.Date(2026, 12, 8, 9, 13, 52, 0, time.UTC)

func testLiveSourcesGit(id model.SourceID, path string) model.Source {
	team, name, _ := strings.Cut(string(id), "/")
	return model.Source{
		ID: id, Kind: model.SourceGit, Environment: "lab",
		Owner: model.Owner{Team: team, Application: name},
		Git: &model.GitSource{
			RepoURL: "https://github.com/acme/lab", Path: path, TargetRevision: "main",
			Render: model.RenderPlain, Namespace: team,
		},
	}
}

// testLiveSourcesSet is a liveSet whose view answers v, or err.
func testLiveSourcesSet(v inputs.View, err error) liveSet {
	return liveSet{view: func(string) (inputs.View, error) { return v, err }}
}

func TestLiveSourcesOnlyGit(t *testing.T) {
	v := inputs.View{Environment: "lab", Sources: []inputs.SourceView{
		{Source: model.Source{ID: "aws/lab", Kind: model.SourceAWS, Environment: "lab", AWS: &model.AWSSource{}}},
		{Source: testLiveSourcesGit("shop/storefront", "deploy/storefront")},
		{Source: model.Source{ID: "cluster/lab", Kind: model.SourceCluster, Environment: "lab", Cluster: &model.ClusterSource{}}},
		{Source: testLiveSourcesGit("data/orders-db", "deploy/orders-db")},
	}}
	got, err := testLiveSourcesSet(v, nil).Sources(context.Background(), "lab")
	if err != nil {
		t.Fatal(err)
	}
	ids := []model.SourceID{}
	for _, s := range got.Items {
		ids = append(ids, s.ID)
		want := api.NewRegisteredSource(testLiveSourcesGit(s.ID, s.Path))
		if s.Team != want.Team || s.Application != want.Application || s.RepoURL != want.RepoURL ||
			s.TargetRevision != want.TargetRevision || s.Render != want.Render || s.Namespace != want.Namespace {
			t.Errorf("%s: registration fields = %+v", s.ID, s)
		}
	}
	slices.Sort(ids)
	if want := []model.SourceID{"data/orders-db", "shop/storefront"}; !slices.Equal(ids, want) {
		t.Errorf("sources = %q, want %q", ids, want)
	}
}

func TestLiveSourcesStateMapping(t *testing.T) {
	tests := []struct {
		name        string
		state       model.SourceState
		reason      model.ReasonCode
		message     string
		wantState   model.SourceState
		wantReason  model.ReasonCode
		wantMessage string
	}{
		{"no report", "", "", "", model.SourceConnecting, "", ""},
		{"connecting", model.SourceConnecting, "", "ignored", model.SourceConnecting, "", ""},
		{"connected", model.SourceConnected, "", "ignored", model.SourceConnected, "", ""},
		{"access error", model.SourceAccessError, model.ReasonAccessDenied, "M", model.SourceAccessError, model.ReasonAccessDenied, "M"},
		{"read error without reason", model.SourceReadError, "", "M", model.SourceReadError, "", "M"},
		{"unknown state", "paused", model.ReasonCode("X"), "M", model.SourceReadError, model.ReasonCode("X"), "M"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := inputs.View{Sources: []inputs.SourceView{{
				Source: testLiveSourcesGit("t/a", "a"), State: tt.state, Reason: tt.reason, Message: tt.message,
			}}}
			got, err := testLiveSourcesSet(v, nil).Sources(context.Background(), "lab")
			if err != nil || len(got.Items) != 1 {
				t.Fatalf("Sources = %+v, %v", got, err)
			}
			g := got.Items[0]
			if g.State != tt.wantState || g.Reason != tt.wantReason || g.Message != tt.wantMessage {
				t.Errorf("state, reason, message = %q, %q, %q; want %q, %q, %q",
					g.State, g.Reason, g.Message, tt.wantState, tt.wantReason, tt.wantMessage)
			}
		})
	}
}

func TestLiveSourcesRevisionAndReadAt(t *testing.T) {
	v := inputs.View{Sources: []inputs.SourceView{
		{Source: testLiveSourcesGit("t/a", "a"), Revision: "R", ReadAt: testLiveSourcesReadAt},
		{Source: testLiveSourcesGit("t/b", "b")},
	}}
	got, err := testLiveSourcesSet(v, nil).Sources(context.Background(), "lab")
	if err != nil || len(got.Items) != 2 {
		t.Fatalf("Sources = %+v, %v", got, err)
	}
	byID := map[model.SourceID]api.RegisteredSource{got.Items[0].ID: got.Items[0], got.Items[1].ID: got.Items[1]}
	if a := byID["t/a"]; a.Revision != "R" || !a.ReadAt.Equal(testLiveSourcesReadAt) {
		t.Errorf("t/a = %+v, want revision and readAt copied", a)
	}
	if b := byID["t/b"]; b.Revision != "" || !b.ReadAt.IsZero() {
		t.Errorf("t/b = %+v, want no revision or readAt", b)
	}
}

func TestLiveSourcesUnknownEnvironment(t *testing.T) {
	err := fmt.Errorf("view: %w", inputs.ErrUnknownEnvironment)
	_, got := testLiveSourcesSet(inputs.View{}, err).Sources(context.Background(), "staging")
	if !errors.Is(got, api.ErrEnvironmentNotFound) {
		t.Errorf("error = %v, want one wrapping api.ErrEnvironmentNotFound", got)
	}
}

func TestLiveSourcesNoGit(t *testing.T) {
	v := inputs.View{Sources: []inputs.SourceView{
		{Source: model.Source{ID: "aws/lab", Kind: model.SourceAWS, Environment: "lab", AWS: &model.AWSSource{}}},
	}}
	got, err := testLiveSourcesSet(v, nil).Sources(context.Background(), "lab")
	if err != nil || len(got.Items) != 0 {
		t.Errorf("Sources = %+v, %v; want empty and no error", got, err)
	}
}

func TestLiveSourcesEndToEnd(t *testing.T) {
	regs := strings.Replace(testLiveRegistrations("deploy/api"), "  - name: \"lab\"\n", "  - name: \"lab\"\n  - name: \"bare\"\n", 1)
	r := testLiveStart(t, testLiveConfig(t, regs))

	var lab api.SourceList
	if err := json.Unmarshal(r.get(t, "listSources", "/api/v1/environments/lab/sources", http.StatusOK), &lab); err != nil {
		t.Fatal(err)
	}
	if len(lab.Items) != 1 || lab.Items[0].ID != "lab/payments/api" || lab.Items[0].Path != "deploy/api" {
		t.Errorf("lab items = %+v, want lab/payments/api", lab.Items)
	}
	body := r.get(t, "listSources", "/api/v1/environments/bare/sources", http.StatusOK)
	if string(body) != "{\"items\":[]}" && string(body) != "{\"items\":[]}\n" {
		t.Errorf("bare body = %s, want an empty list", body)
	}
	body = r.get(t, "listSources", "/api/v1/environments/nowhere/sources", http.StatusNotFound)
	var p struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &p); err != nil || p.Code != "environment-not-found" {
		t.Errorf("404 body = %s, want code environment-not-found", body)
	}
}
