package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// testBinaryFiles is a folder of two workloads and its registrations folder.
var testBinaryFiles = map[string]string{
	"repo/api/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: payments}
spec: {template: {metadata: {labels: {app: api}}, spec: {containers: [{name: app}]}}}
`,
	"repo/front/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata: {name: front, namespace: shop}
spec: {template: {metadata: {labels: {app: front}}, spec: {containers: [{name: app}]}}}
`,
	"registrations/environments/lab.yaml": `apiVersion: suiro/v1
kind: Environment
name: lab
`,
	"registrations/applications/payments/api.yaml": `apiVersion: suiro/v1
kind: Application
name: api
team: payments
environment: lab
source: {repoURL: "https://github.com/acme/shop", path: api, targetRevision: main, render: plain}
destination: {namespace: payments}
`,
	"registrations/applications/shop/front.yaml": `apiVersion: suiro/v1
kind: Application
name: front
team: shop
environment: lab
source: {repoURL: "https://github.com/acme/shop", path: front, targetRevision: main, render: plain}
destination: {namespace: shop}
`,
}

// The built program serves as its own render worker, which only a main that
// calls render.WorkerMain does.
func TestBuiltBinaryAnalyzesAFolder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	tmp := t.TempDir()
	for name, content := range testBinaryFiles {
		full := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(tmp, "suiro")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, ".") //nolint:gosec // builds this package into the test's folder
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	run := exec.CommandContext(ctx, binary, "analyze", //nolint:gosec // the binary built above
		"--dir", filepath.Join(tmp, "repo"),
		"--registrations", filepath.Join(tmp, "registrations"),
		"--format", "json")
	var stdout, stderr bytes.Buffer
	run.Stdout, run.Stderr = &stdout, &stderr
	if err := run.Run(); err != nil {
		t.Fatalf("suiro analyze --dir: %v\nstderr: %s", err, stderr.String())
	}
	var a model.Analysis
	if err := json.Unmarshal(stdout.Bytes(), &a); err != nil {
		t.Fatalf("stdout is not an analysis: %v\n%s", err, stdout.String())
	}
	if a.Status != model.AnalysisDone || a.Environment != "lab" {
		t.Errorf("status %q, environment %q; problems %+v", a.Status, a.Environment, a.Problems)
	}
	for _, want := range []model.EndpointKey{"k8s:apps/Deployment/payments/api", "k8s:apps/Deployment/shop/front"} {
		if !slices.ContainsFunc(a.Endpoints, func(e model.Endpoint) bool { return e.Key == want }) {
			t.Errorf("no endpoint %s", want)
		}
	}
}
