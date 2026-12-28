package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/store/storetest"
)

// The Explainer works from the analysis's header: the stored endpoints and
// findings stay behind, and the body is the Explainer's detail all the same.
func TestKeptDetailAnalysisHasNoEndpointsOrFindings(t *testing.T) {
	ex := detailOK()
	s := detailSetup(t, ex, time.Second)
	lab := storetest.Lab()
	lab.Findings = testListFindings(true, false)
	ctx := context.Background()
	id, err := s.store.SaveAnalysis(ctx, lab.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.store.Analysis(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Endpoints) == 0 || len(stored.Findings) == 0 {
		t.Fatalf("stored analysis has %d endpoints and %d findings, want both",
			len(stored.Endpoints), len(stored.Findings))
	}

	status, body := detailGet(t, s, pathsID(id),
		detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767"))
	if status != http.StatusOK || !handlerSameJSON(t, body, detailValue()) {
		t.Fatalf("status = %d, body %s; want 200 and the Explainer's detail", status, body)
	}
	if ex.analysis.Endpoints != nil || ex.analysis.Findings != nil {
		t.Errorf("Explain got endpoints %+v and findings %+v, want nil", ex.analysis.Endpoints, ex.analysis.Findings)
	}
	if ex.analysis.ID != id || ex.analysis.Environment != stored.Environment ||
		ex.analysis.Fingerprint != stored.Fingerprint {
		t.Errorf("Explain got analysis %d of %q, %s; want the stored one",
			ex.analysis.ID, ex.analysis.Environment, ex.analysis.Fingerprint)
	}
}
