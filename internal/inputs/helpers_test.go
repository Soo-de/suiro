package inputs_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testExampleRegistrations is the YAML example of model.RegistrationsFile,
// copied verbatim.
const testExampleRegistrations = `apiVersion: suiro/v1
kind: Registrations
environments:
  - name: prod
    aws: {region: eu-central-1, vpcID: vpc-0abc, clusterName: prod}
    cluster: {}
applications:
  - name: payments-api
    team: payments
    environment: prod
    source:
      repoURL: https://github.com/acme/payments
      path: deploy/chart
      targetRevision: main
      render: helm
      helm: {valueFiles: [values-prod.yaml]}
    destination: {namespace: payments}
`

// testApp is one application entry of a plain-render registrations fixture.
type testApp struct {
	team, name, env, repo, path, namespace string
}

// testRegistrations writes a registrations file declaring envs (without aws
// or cluster) and apps. Every string is quoted, so YAML 1.1 reads it as one.
func testRegistrations(envs []string, apps ...testApp) string {
	var b strings.Builder
	b.WriteString("apiVersion: suiro/v1\nkind: Registrations\nenvironments:\n")
	for _, e := range envs {
		fmt.Fprintf(&b, "  - name: %q\n", e)
	}
	b.WriteString("applications:\n")
	for _, a := range apps {
		fmt.Fprintf(&b, "  - name: %q\n    team: %q\n    environment: %q\n", a.name, a.team, a.env)
		fmt.Fprintf(&b, "    source: {repoURL: %q, path: %q, targetRevision: main, render: plain}\n", a.repo, a.path)
		fmt.Fprintf(&b, "    destination: {namespace: %q}\n", a.namespace)
	}
	return b.String()
}

// testReplace replaces the one occurrence of old in s, failing t when the
// fixture does not hold it exactly once.
func testReplace(t *testing.T, s, old, replacement string) string {
	t.Helper()
	if n := strings.Count(s, old); n != 1 {
		t.Fatalf("fixture holds %q %d times, want once", old, n)
	}
	return strings.Replace(s, old, replacement, 1)
}

func testLoad(t *testing.T, yaml string) *inputs.Registrations {
	t.Helper()
	r, err := inputs.LoadRegistrations([]byte(yaml))
	if err != nil {
		t.Fatalf("LoadRegistrations: %v\n%s", err, yaml)
	}
	return r
}

func testSources(t *testing.T, r *inputs.Registrations, env string, p model.ClusterProfile) []model.Source {
	t.Helper()
	got, err := r.Sources(env, p)
	if err != nil {
		t.Fatalf("Sources(%q): %v", env, err)
	}
	return got
}

func testSourceIDs(sources []model.Source) []model.SourceID {
	ids := make([]model.SourceID, len(sources))
	for i, s := range sources {
		ids[i] = s.ID
	}
	return ids
}
