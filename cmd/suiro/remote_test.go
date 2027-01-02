package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
)

type fakeRemoteLister []api.Environment

func (l fakeRemoteLister) Environments(context.Context) ([]api.Environment, error) { return l, nil }

type fakeRemoteSources struct{}

func (fakeRemoteSources) Sources(context.Context, string) (api.SourceList, error) {
	return api.SourceList{}, fmt.Errorf("%w: not served", api.ErrEnvironmentNotFound)
}

type fakeRemoteExplainer struct{}

func (fakeRemoteExplainer) Explain(context.Context, model.Analysis, model.PathKey) (model.PathDetail, error) {
	return model.PathDetail{}, errors.New("not used")
}

func TestRemoteServerFromEnvironmentVariable(t *testing.T) {
	h, err := api.NewHandler(api.Options{
		Analyses:     memory.New(time.Now),
		Environments: fakeRemoteLister{{Name: "from-the-variable"}},
		Sources:      fakeRemoteSources{},
		Explainer:    fakeRemoteExplainer{}, ExplainTimeout: time.Second,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Setenv("SUIRO_SERVER_URL", srv.URL)

	var out, errOut bytes.Buffer
	if err := run([]string{"environments", "--format", "json"}, &out, &errOut); err != nil {
		t.Fatalf("run environments: %v; stderr %q", err, errOut.String())
	}
	var got bytes.Buffer
	if err := json.Compact(&got, out.Bytes()); err != nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	if want := `{"items":[{"name":"from-the-variable"}]}`; got.String() != want {
		t.Errorf("stdout %q, want %q", got.String(), want)
	}
}

func TestRemoteBadServerVariableLeavesVersionAlone(t *testing.T) {
	t.Setenv("SUIRO_SERVER_URL", "nonsense")
	var out, errOut bytes.Buffer
	if err := run([]string{"version"}, &out, &errOut); err != nil || out.Len() == 0 || errOut.Len() != 0 {
		t.Errorf("run version: %v, stdout %q, stderr %q", err, out.String(), errOut.String())
	}
}
