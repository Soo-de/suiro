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

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

type testCLIResult struct {
	code           int
	stdout, stderr string
}

// runCLI runs one command line and checks what holds for every run: the error
// is nil or a *StatusError, and ExitNoResult leaves stdout empty.
func testRunCLI(t *testing.T, args ...string) testCLIResult {
	t.Helper()
	var out, errOut bytes.Buffer
	err := RunCLI(context.Background(), config.CLI{}, args, &out, &errOut)
	var status *StatusError
	if err != nil && !errors.As(err, &status) {
		t.Fatalf("RunCLI(%q) returned %T %v, want nil or *StatusError", args, err, err)
	}
	r := testCLIResult{code: ExitCode(err), stdout: out.String(), stderr: errOut.String()}
	if r.code == ExitNoResult && r.stdout != "" {
		t.Errorf("RunCLI(%q) exits %d with stdout %q, want it empty", args, r.code, r.stdout)
	}
	return r
}

// hasLine reports whether s has a line starting with prefix.
func testHasLine(s, prefix string) bool {
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// wantNoResult checks a run that analyzed nothing: exit 2, empty stdout and a
// "suiro:" line on stderr.
func wantNoResult(t *testing.T, r testCLIResult) {
	t.Helper()
	if r.code != ExitNoResult {
		t.Errorf("exit %d, want %d; stderr %q", r.code, ExitNoResult, r.stderr)
	}
	if r.stdout != "" {
		t.Errorf("stdout %q, want empty", r.stdout)
	}
	if !testHasLine(r.stderr, "suiro:") {
		t.Errorf("stderr %q has no line starting %q", r.stderr, "suiro:")
	}
}

func testWriteFile(t *testing.T, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "bundle.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func testMarshal(t *testing.T, v any) []byte {
	t.Helper()
	if b, ok := v.(model.Bundle); ok {
		return testutil.BundleJSON(t, b)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testWriteBundle(t *testing.T, b model.Bundle) string {
	t.Helper()
	return testWriteFile(t, testMarshal(t, b))
}

// decodeStrict reads data as one JSON value of v's type, with no unknown
// field and nothing after it.
func testDecodeStrict(t *testing.T, data string, v any) {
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
func testDecodeAnalysis(t *testing.T, stdout string) testutil.Listed {
	t.Helper()
	a := testutil.DecodeListed(t, []byte(stdout))
	if err := a.Validate(); err != nil {
		t.Fatalf("analysis does not validate: %v", err)
	}
	return a
}

const testAPIManifests = `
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

const testFrontManifests = `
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
func testValidBuilder(t *testing.T) *testutil.Bundle {
	t.Helper()
	return testutil.NewBundle("lab").
		Git(testutil.Snapshot(t, model.ReadKey{Source: "payments/api"}, "api.yaml", testAPIManifests), "payments").
		Git(testutil.Snapshot(t, model.ReadKey{Source: "shop/front"}, "front.yaml", testFrontManifests), "shop")
}

func testValidBundle(t *testing.T) model.Bundle {
	t.Helper()
	return testValidBuilder(t).Build(t)
}
