package app

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// wantGitCollector reads lab's sources and returns them, their only collector
// and the body.
func (r *testLiveRun) wantGitCollector(t *testing.T) (api.SourceList, api.Collector, string) {
	t.Helper()
	body := r.get(t, "listSources", "/api/v1/environments/lab/sources", http.StatusOK)
	var l api.SourceList
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Collectors) != 1 || l.Collectors[0].Name != "git-collector" || len(l.Items) != 1 {
		t.Fatalf("sources = %s, want one source and git-collector", body)
	}
	return l, l.Collectors[0], string(body)
}

func TestContractCollectorReportsLive(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy/api")))
	w := r.git.nextWatch(t)

	l, c, body := r.wantGitCollector(t)
	if c.Silent || strings.Contains(body, "lastHeardAt") || l.Items[0].State != model.SourceConnecting {
		t.Errorf("before any report: %s", body)
	}

	before := time.Now()
	w.emit(model.SourceStatus{Source: "lab/payments/api", State: model.SourceConnected})
	after := time.Now()
	_, c, body = r.wantGitCollector(t)
	if c.Silent || c.LastHeardAt.Before(before) || c.LastHeardAt.After(after) {
		t.Errorf("after a report: %+v, want heard between %s and %s", c, before, after)
	}
	if _, offset := c.LastHeardAt.Zone(); offset != 0 || !strings.Contains(body, `Z"}]`) {
		t.Errorf("lastHeardAt is not in UTC: %s", body)
	}
}

// The sources answer carries each collector of the view as it is.
func TestContractLiveSourcesCollectors(t *testing.T) {
	heard := time.Date(2026, 12, 8, 9, 20, 11, 0, time.UTC)
	v := inputs.View{Environment: "lab", Collectors: []inputs.CollectorView{
		{Name: "cloud-collector", Silent: true},
		{Name: "git-collector", Silent: true, LastHeardAt: heard},
	}}
	got, err := testLiveSourcesSet(v, nil).Sources(context.Background(), "lab")
	if err != nil {
		t.Fatal(err)
	}
	want := []api.Collector{
		{Name: "cloud-collector", Silent: true},
		{Name: "git-collector", Silent: true, LastHeardAt: heard},
	}
	if !slices.Equal(got.Collectors, want) {
		t.Errorf("collectors = %+v, want %+v", got.Collectors, want)
	}
}
