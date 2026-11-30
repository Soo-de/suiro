package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

type cliResult struct {
	code           int
	stdout, stderr string
}

// runCLI runs one command line and checks what holds for every run: the error
// is nil or a *StatusError, and ExitNoResult leaves stdout empty.
func runCLI(t *testing.T, args ...string) cliResult {
	t.Helper()
	var out, errOut bytes.Buffer
	err := RunCLI(context.Background(), args, &out, &errOut)
	var status *StatusError
	if err != nil && !errors.As(err, &status) {
		t.Fatalf("RunCLI(%q) returned %T %v, want nil or *StatusError", args, err, err)
	}
	r := cliResult{code: ExitCode(err), stdout: out.String(), stderr: errOut.String()}
	if r.code == ExitNoResult && r.stdout != "" {
		t.Errorf("RunCLI(%q) exits %d with stdout %q, want it empty", args, r.code, r.stdout)
	}
	return r
}

// hasLine reports whether s has a line starting with prefix.
func hasLine(s, prefix string) bool {
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// wantNoResult checks a run that analyzed nothing: exit 2, empty stdout and a
// "suiro:" line on stderr.
func wantNoResult(t *testing.T, r cliResult) {
	t.Helper()
	if r.code != ExitNoResult {
		t.Errorf("exit %d, want %d; stderr %q", r.code, ExitNoResult, r.stderr)
	}
	if r.stdout != "" {
		t.Errorf("stdout %q, want empty", r.stdout)
	}
	if !hasLine(r.stderr, "suiro:") {
		t.Errorf("stderr %q has no line starting %q", r.stderr, "suiro:")
	}
}

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "bundle.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeBundle(t *testing.T, b model.Bundle) string {
	t.Helper()
	return writeFile(t, marshal(t, b))
}

// decodeStrict reads data as one JSON value of v's type, with no unknown
// field and nothing after it.
func decodeStrict(t *testing.T, data string, v any) {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		t.Fatalf("decode %T: %v in %q", v, err, data)
	}
	if err := d.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		t.Fatalf("more than one JSON value after %T: %v", v, err)
	}
}

// decodeAnalysis reads stdout as one Analysis that passes Validate.
func decodeAnalysis(t *testing.T, stdout string) model.Analysis {
	t.Helper()
	var a model.Analysis
	decodeStrict(t, stdout, &a)
	if err := a.Validate(); err != nil {
		t.Fatalf("analysis does not validate: %v", err)
	}
	return a
}

const apiManifests = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: payments}
spec: {template: {metadata: {labels: {app: api}}, spec: {containers: [{name: app}]}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: worker, namespace: payments}
spec: {template: {metadata: {labels: {app: worker}}, spec: {containers: [{name: app}]}}}
`

const frontManifests = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: front, namespace: shop}
spec: {template: {metadata: {labels: {app: front}}, spec: {containers: [{name: app}]}}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: closed, namespace: shop}
spec: {podSelector: {}, policyTypes: [Ingress]}
`

// validBuilder holds two git sources of two objects each, with no profile,
// rules or before side.
func validBuilder(t *testing.T) *testutil.Bundle {
	t.Helper()
	return testutil.NewBundle("lab").
		Git(testutil.Snapshot(t, model.ReadKey{Source: "payments/api"}, "api.yaml", apiManifests), "payments").
		Git(testutil.Snapshot(t, model.ReadKey{Source: "shop/front"}, "front.yaml", frontManifests), "shop")
}

func validBundle(t *testing.T) model.Bundle {
	t.Helper()
	return validBuilder(t).Build(t)
}
