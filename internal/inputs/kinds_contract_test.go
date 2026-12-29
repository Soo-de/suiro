package inputs_test

// Registration against the source kinds the analyzer reads (criteria 36, 37).

import (
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

func testBuildKinds() []model.SourceKind {
	return []model.SourceKind{model.SourceGit, model.SourceCluster}
}

const (
	wantAWSRefusal = "this build cannot analyze aws sources yet: aws/prod"
	testProdEnv    = "environments/prod.yaml"
)

func testKindsSetup(t *testing.T, layers string) *testReadsHarness {
	t.Helper()
	yaml := testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"), fakeApp("d", "dev"))
	if layers != "" {
		yaml = fakeLayers(t, yaml, "prod", layers)
	}
	h := testReadsSetup(t, yaml)
	h.cfg.Kinds = testBuildKinds()
	return h
}

// Criterion 36.
func TestKindsClusterWithAnAddressIsAccepted(t *testing.T) {
	h := testKindsSetup(t, fakeClusterLayer)
	h.start(t)
	w := h.cloud.nextWatch(t)
	if got := w.ids(); !slices.Equal(got, []model.SourceID{"cluster/prod"}) {
		t.Errorf("cloud Watch = %q, want cluster/prod", got)
	}
	if f := testRegDirReadsFile(t, h, testProdEnv); f.Refused != "" || !f.InForce() {
		t.Errorf("%s = %+v, want in force", testProdEnv, f)
	}
}

func TestKindsClusterWithoutAnAddressIsRefused(t *testing.T) {
	h := testKindsSetup(t, fakeClusterLayer)
	h.cfg.Cloud = nil
	h.open(t)
	f := testRegDirReadsFile(t, h, testProdEnv)
	if !strings.Contains(f.Refused, "no collector reads cluster/prod") || f.InForce() {
		t.Errorf("%s = %+v, want refused with no collector", testProdEnv, f)
	}
	if got := h.r.Environments(); !slices.Equal(got, []string{"dev"}) {
		t.Errorf("Environments = %q, want dev", got)
	}
}

// Criterion 37: the kind is checked before the missing collector.
func TestKindsAWSIsRefused(t *testing.T) {
	for _, address := range []bool{true, false} {
		name := "with an address"
		if !address {
			name = "without an address"
		}
		t.Run(name, func(t *testing.T) {
			h := testKindsSetup(t, fakeAWSLayer)
			if !address {
				h.cfg.Cloud = nil
			}
			h.open(t)
			f := testRegDirReadsFile(t, h, testProdEnv)
			if !strings.Contains(f.Refused, wantAWSRefusal) || strings.Contains(f.Refused, "no collector") || f.InForce() {
				t.Errorf("%s = %+v, want refused with %q", testProdEnv, f, wantAWSRefusal)
			}
			if got := h.r.Environments(); !slices.Equal(got, []string{"dev"}) {
				t.Errorf("Environments = %q, want dev", got)
			}
		})
	}
}

func TestKindsAWSEditKeepsTheLastValidVersion(t *testing.T) {
	h := testKindsSetup(t, fakeClusterLayer)
	h.start(t)
	h.cloud.nextWatch(t)
	r := testReadsReload(t, h)
	h.changed.take()

	testRegDirPut(t, h, testProdEnv, testRegDirEnv("prod")+"cluster: {}\naws: {region: \"eu-central-1\", vpcID: \"vpc-1\"}\n")
	r.tick(t)

	f := testRegDirReadsFile(t, h, testProdEnv)
	if !strings.Contains(f.Refused, wantAWSRefusal) || !f.InForce() {
		t.Errorf("%s = %+v, want refused with %q and the last version in force", testProdEnv, f, wantAWSRefusal)
	}
	if got := testReadsViewIDs(h.view(t, "prod")); !slices.Equal(got, []model.SourceID{"cluster/prod", "prod/t/a"}) {
		t.Errorf("sources = %q, want the earlier ones", got)
	}
	h.cloud.noWatch(t)
	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q), want no call", got)
	}
}

func TestKindsNilMeansEveryKind(t *testing.T) {
	h := testKindsSetup(t, fakeAWSLayer)
	h.cfg.Kinds = nil
	h.open(t)
	if f := testRegDirReadsFile(t, h, testProdEnv); f.Refused != "" || !f.InForce() {
		t.Errorf("%s = %+v, want in force", testProdEnv, f)
	}
}

// Config.Kinds reaches the Service's registrations.
func TestKindsThroughTheService(t *testing.T) {
	yaml := fakeLayers(t, testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"), fakeApp("d", "dev")), "prod", fakeAWSLayer)
	h := testServiceSetup(t, yaml)
	cloud := fakeNewCollector()
	t.Cleanup(cloud.shutdown)
	svc := h.open(t, func(c *inputs.Config) { c.Cloud, c.Kinds = cloud, testBuildKinds() })
	if got := svc.Environments(); !slices.Equal(got, []string{"dev"}) {
		t.Errorf("Environments = %q, want dev", got)
	}
}
