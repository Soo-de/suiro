package api_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

const testExpiredDetail = "The full map of this analysis was removed because of its age. " +
	"Its summary is still in the list of analyses."

// testExpiredReader counts the store calls of a request and returns
// ErrMapExpired from one of them: the failAt-th of method.
type testExpiredReader struct {
	api.AnalysisReader
	method          string
	failAt          int
	analysis, paths int
}

func (r *testExpiredReader) fail(method string, n int) error {
	if r.method == method && r.failAt == n {
		return fmt.Errorf("postgres: analysis: %w", store.ErrMapExpired)
	}
	return nil
}

func (r *testExpiredReader) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	r.analysis++
	if err := r.fail("Analysis", r.analysis); err != nil {
		return model.Analysis{}, err
	}
	return r.AnalysisReader.Analysis(ctx, id)
}

func (r *testExpiredReader) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	r.paths++
	if err := r.fail("Paths", r.paths); err != nil {
		return store.PathPage{}, err
	}
	return r.AnalysisReader.Paths(ctx, id, f, p)
}

// testExpiredGet serves one request over reader, with an explainer that
// answers.
func testExpiredGet(t *testing.T, reader api.AnalysisReader, operation, target string) (int, []byte, string) {
	t.Helper()
	log := &bytes.Buffer{}
	o := handlerOptions(reader, handlerLister{}, log)
	o.Explainer = detailOK()
	h, err := api.NewHandler(o)
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ := handlerGet(t, h, operation, target)
	return status, body, log.String()
}

// 410 map-expired whichever store call of the request says so.
func TestExpiredMapAnswersGone(t *testing.T) {
	s := memory.New(time.Now)
	save := func(a model.Analysis) string {
		id, err := s.SaveAnalysis(t.Context(), a)
		if err != nil {
			t.Fatal(err)
		}
		return "/api/v1/analyses/" + pathsID(id)
	}
	big := save(sumAnalysis(12000).ToModel(t))
	lab := save(storetest.Lab().ToModel(t))
	failed := save(storetest.Failed().ToModel(t))
	missing := model.EndpointKey("k8s:apps/Deployment/shop/nope")
	paths := func(base, query string) string { return base + "/paths?" + query }
	detail := func(source, destination model.EndpointKey, ports string) string {
		return lab + "/paths/detail?" + detailQuery(source, destination, ports)
	}
	for _, c := range []struct{ name, operation, target string }{
		{"summary", "getAnalysis", lab},
		{"summary of many pages", "getAnalysis", big},
		{"summary of a failed one", "getAnalysis", failed},
		{"a page of paths", "listPaths", paths(lab, "namespace=shop")},
		{"an empty page", "listPaths", paths(lab, "namespace=ops")},
		{"an unknown endpoint", "listPaths", paths(lab, "endpoint="+pathsQ(missing))},
		{"a known pair without paths", "listPaths",
			paths(lab, "source="+pathsQ(storetest.LabAPI)+"&destination="+pathsQ(storetest.LabAPI))},
		{"paths of a failed one", "listPaths", paths(failed, "endpoint="+pathsQ(storetest.LabAPI))},
		{"a detail", "getPathDetail", detail(storetest.LabWeb, storetest.LabAPI, "tcp/30000-32767")},
		{"a detail without the path", "getPathDetail", detail(storetest.LabWeb, storetest.LabAPI, "tcp/1")},
		{"a detail of an unknown endpoint", "getPathDetail", detail(missing, storetest.LabAPI, "tcp/1")},
		{"a detail of a failed one", "getPathDetail",
			failed + "/paths/detail?" + detailQuery(storetest.LabWeb, storetest.LabAPI, "tcp/1")},
	} {
		t.Run(c.name, func(t *testing.T) {
			// One run without a failure says which calls the request makes.
			count := &testExpiredReader{AnalysisReader: s}
			testExpiredGet(t, count, c.operation, c.target)
			if count.analysis+count.paths == 0 {
				t.Fatal("setup: the request reads nothing")
			}
			if c.name == "summary of many pages" && count.paths < 2 {
				t.Fatalf("setup: %d path reads, want several", count.paths)
			}
			for method, calls := range map[string]int{"Analysis": count.analysis, "Paths": count.paths} {
				for n := 1; n <= calls; n++ {
					reader := &testExpiredReader{AnalysisReader: s, method: method, failAt: n}
					status, body, log := testExpiredGet(t, reader, c.operation, c.target)
					if status != http.StatusGone {
						t.Errorf("%s call %d: status %d, want 410; %s", method, n, status, body)
						continue
					}
					e := handlerProblem(t, body)
					if e.Code != "map-expired" || e.Detail != testExpiredDetail || e.Status != http.StatusGone {
						t.Errorf("%s call %d: %+v", method, n, e)
					}
					if log != "" {
						t.Errorf("%s call %d: logged %q", method, n, log)
					}
				}
			}
		})
	}
}

func TestExpiredMapParameterErrorsComeFirst(t *testing.T) {
	for _, c := range []struct{ operation, target string }{
		{"listPaths", "/api/v1/analyses/1/paths?namespace=shop&limit=0"},
		{"listPaths", "/api/v1/analyses/1/paths"},
		{"getPathDetail", "/api/v1/analyses/1/paths/detail?source=a"},
		{"getAnalysis", "/api/v1/analyses/zero"},
	} {
		reader := &testExpiredReader{AnalysisReader: memory.New(time.Now), method: "Analysis", failAt: 1}
		status, body, _ := testExpiredGet(t, reader, c.operation, c.target)
		if status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400; %s", c.target, status, body)
		}
	}
}

func TestSpecDocumentsMapExpired(t *testing.T) {
	doc := loadSpec(t)
	if doc.Components.Examples["MapExpired"] == nil {
		t.Error("components.examples.MapExpired is missing")
	}
	var found []string
	for _, e := range responseExamples(t, doc) {
		body, ok := e.value.(map[string]any)
		if e.status == http.StatusGone && ok && body["code"] == "map-expired" {
			found = append(found, e.op.id)
			if body["detail"] != testExpiredDetail {
				t.Errorf("%s: detail %q", e, body["detail"])
			}
		}
	}
	slices.Sort(found)
	if want := []string{"getAnalysis", "getPathDetail", "listPaths"}; !slices.Equal(found, want) {
		t.Errorf("map-expired examples on %v, want %v", found, want)
	}
	code := doc.Components.Schemas["Error"].Value.Properties["code"].Value.Description
	if !strings.Contains(code, "map-expired") {
		t.Errorf("Error.code does not list map-expired: %s", code)
	}
}
