package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/api/apitest"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// handlerLister is a fake EnvironmentLister.
type handlerLister struct {
	envs []api.Environment
	err  error
}

func (l handlerLister) Environments(context.Context) ([]api.Environment, error) {
	return l.envs, l.err
}

// handlerSources is a fake SourceLister: err when set, else the items of the
// environment, else an unknown-environment error.
type handlerSources struct {
	items map[string][]api.RegisteredSource
	err   error
}

func (s handlerSources) Sources(_ context.Context, env string) (api.SourceList, error) {
	if s.err != nil {
		return api.SourceList{}, s.err
	}
	if items, ok := s.items[env]; ok {
		return api.SourceList{Items: items}, nil
	}
	return api.SourceList{}, fmt.Errorf("%w: %q", api.ErrEnvironmentNotFound, env)
}

// handlerExplainer is a fake Explainer that is never expected to answer.
type handlerExplainer struct{}

func (handlerExplainer) Explain(context.Context, model.Analysis, model.PathKey) (model.PathDetail, error) {
	return model.PathDetail{}, api.ErrExplainUnavailable
}

// handlerSetup is a handler over a memory store holding Lab and Failed.
type handlerSetup struct {
	h      http.Handler
	store  *memory.Store
	log    *bytes.Buffer
	lab    model.AnalysisID
	failed model.AnalysisID
}

// handlerOptions returns valid Options over s with the given lister.
func handlerOptions(s api.AnalysisReader, l api.EnvironmentLister, log io.Writer) api.Options {
	return api.Options{
		Analyses:       s,
		Environments:   l,
		Sources:        handlerSources{},
		Explainer:      handlerExplainer{},
		ExplainTimeout: time.Second,
		Log:            slog.New(slog.NewTextHandler(log, nil)),
	}
}

// newHandlerSetup builds the handler over a store with Lab and Failed saved.
func newHandlerSetup(t *testing.T, l api.EnvironmentLister) handlerSetup {
	t.Helper()
	ctx := context.Background()
	s := memory.New(time.Now)
	lab, err := s.SaveAnalysis(ctx, storetest.Lab().ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	failed, err := s.SaveAnalysis(ctx, storetest.Failed().ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	log := &bytes.Buffer{}
	h, err := api.NewHandler(handlerOptions(s, l, log))
	if err != nil {
		t.Fatal(err)
	}
	return handlerSetup{h: h, store: s, log: log, lab: lab, failed: failed}
}

// handlerGet serves GET target and checks the response against operation.
func handlerGet(t *testing.T, h http.Handler, operation, target string) (int, []byte, http.Header) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	res := rec.Result()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	apitest.CheckResponse(t, operation, res.StatusCode, res.Header, body)
	return res.StatusCode, body, res.Header
}

// handlerSameJSON reports whether body and want encode the same JSON value.
func handlerSameJSON(t *testing.T, body []byte, want any) bool {
	t.Helper()
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err := json.Unmarshal(body, &a); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if err := json.Unmarshal(data, &b); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(a, b)
}

// handlerProblem decodes an error body.
func handlerProblem(t *testing.T, body []byte) api.Error {
	t.Helper()
	var e api.Error
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

// handlerBackendFailure is an error whose text must never reach a response.
func handlerBackendFailure() error { return errors.New("secret-backend-failure") }
