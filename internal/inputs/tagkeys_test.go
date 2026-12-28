package inputs_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testEnvProfileAWS = "aws: {region: \"eu-central-1\", vpcID: \"vpc-1\"}\n"

// testEnvProfileAWSFile is the Environment file of name with an aws layer and
// lines after it.
func testEnvProfileAWSFile(name, lines string) string {
	return testEnvProfileFile(name, testEnvProfileAWS+lines)
}

func TestEnvProfileTagKeyEditRereadsTheAWSSource(t *testing.T) {
	global := model.ClusterProfile{KeptTagKeys: []string{"global"}}
	tests := []struct {
		name          string
		before, after string // lines of prod's file
		keys          []string
	}{
		{"keys edited", "profile: {keptTagKeys: [a]}\n", "profile: {keptTagKeys: [c, b, c]}\n", []string{"b", "c"}},
		{"keys emptied", "profile: {keptTagKeys: [a]}\n", "profile: {}\n", nil},
		{"profile added", "", "profile: {keptTagKeys: [a]}\n", []string{"a"}},
		{"profile removed", "profile: {keptTagKeys: [a]}\n", "", []string{"global"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yaml := testRegistrations([]string{"dev", "prod"}, fakeApp("a", "prod"), fakeApp("d", "dev"))
			yaml = fakeLayers(t, yaml, "dev", fakeAWSLayer)
			yaml = fakeLayers(t, yaml, "prod", fakeAWSLayer+fakeClusterLayer)
			h := testReadsSetup(t, yaml)
			const rel = "environments/prod.yaml"
			testRegDirPut(t, h, rel, testEnvProfileAWSFile("prod", "cluster: {}\n"+tt.before))
			h.cfg.GlobalProfile = global
			held := map[model.SourceID]model.Digest{}
			for _, id := range []model.SourceID{"prod/t/a", "aws/prod", "cluster/prod", "dev/t/d", "aws/dev"} {
				snap := fakeSnapshot(t, id, "x")
				h.store.preload(t, snap)
				held[id] = snap.Digest
			}
			h.start(t)
			h.cloud.nextWatch(t)
			r := testReadsReload(t, h)
			h.changed.take()

			testRegDirPut(t, h, rel, testEnvProfileAWSFile("prod", "cluster: {}\n"+tt.after))
			r.tick(t)

			testEnvProfileKept(t, h.cloud.nextWatch(t).sources,
				map[model.SourceID][]string{"aws/prod": tt.keys, "aws/dev": {"global"}})
			for id, digest := range held {
				env := "prod"
				if id == "dev/t/d" || id == "aws/dev" {
					env = "dev"
				}
				got := h.source(t, env, id).Digest
				if id == "aws/prod" {
					if got != "" {
						t.Errorf("%s: Digest = %q, want unread", id, got)
					}
					h.wantProblems(t, env, id, model.ReasonSourceUnread)
					continue
				}
				if got != digest {
					t.Errorf("%s: Digest = %q, want %q kept", id, got, digest)
				}
				h.wantProblems(t, env, id)
			}
			if got := h.changed.take(); !slices.Contains(got, "prod") {
				t.Errorf("Changed(%q), want prod", got)
			}
		})
	}
}

// testEnvProfileAWSAnalyzer stands in for an analyzer that reads aws sources,
// which this build's does not: the wrapped one analyzes the Bundle without
// them, and the result records every source and read of the whole Bundle, as
// Rebuild takes them from the stored analysis.
type testEnvProfileAWSAnalyzer struct{ core.Analyzer }

func (an testEnvProfileAWSAnalyzer) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	rest := b
	rest.Sources = slices.DeleteFunc(slices.Clone(b.Sources), func(s model.Source) bool {
		return s.Kind == model.SourceAWS
	})
	rest.Snapshots = slices.DeleteFunc(slices.Clone(b.Snapshots), func(s model.Snapshot) bool {
		return slices.ContainsFunc(b.Sources, func(src model.Source) bool {
			return src.ID == s.Key.Source && src.Kind == model.SourceAWS
		})
	})
	fp, err := model.ComputeFingerprint(rest, testServiceLimits)
	if err != nil {
		return model.Analysis{}, err
	}
	rest.Fingerprint = fp
	a, err := an.Analyzer.Analyze(ctx, rest)
	if err != nil {
		return a, err
	}
	a.Fingerprint = b.Fingerprint
	a.Inputs = nil
	for _, s := range b.Snapshots {
		a.Inputs = append(a.Inputs, model.SnapshotRef{Key: s.Key, Revision: s.Revision, Digest: s.Digest})
	}
	a.Sources = nil
	for _, s := range b.Sources {
		analyzed, err := model.NewAnalyzedSource(s)
		if err != nil {
			return model.Analysis{}, err
		}
		a.Sources = append(a.Sources, analyzed)
	}
	return a, nil
}

// testEnvProfileKeys returns the tag keys a records for the source id.
func testEnvProfileKeys(a model.Analysis, id model.SourceID) []string {
	for _, s := range a.Sources {
		if s.ID == id {
			return s.KeptTagKeys
		}
	}
	return nil
}

// testEnvProfileBaseline runs a Service over prod, which has a git and an aws
// source, with global as the global profile and lines in prod's file, and
// returns its first baseline as stored. The profile in use must keep the tag
// key team.
func testEnvProfileBaseline(t *testing.T, global model.ClusterProfile, lines string) (*testServiceHarness, model.Analysis) {
	t.Helper()
	return testEnvProfileBaselineKeeping(t, global, lines, []string{"team"})
}

// testEnvProfileBaselineKeeping is testEnvProfileBaseline for a profile in use
// that keeps want.
func testEnvProfileBaselineKeeping(t *testing.T, global model.ClusterProfile, lines string, want []string) (*testServiceHarness, model.Analysis) {
	t.Helper()
	yaml := fakeLayers(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")), "prod", fakeAWSLayer)
	h := testServiceSetup(t, yaml)
	cloud := fakeNewCollector()
	t.Cleanup(cloud.shutdown)
	h.cfg.Cloud = cloud
	h.analyzer = testEnvProfileAWSAnalyzer{h.analyzer}
	h.cfg.Analyzer = h.analyzer
	testRegDirWrite(t, h.path, map[string]string{"environments/prod.yaml": testEnvProfileAWSFile("prod", lines)})

	lr := h.startLoop(t, func(c *inputs.Config) { c.GlobalProfile = global })
	git, aws := h.git.nextWatch(t), cloud.nextWatch(t)
	snap := testutil.Snapshot(t, model.ReadKey{Source: "aws/prod"}, "aws.yaml", "")
	cloud.serve(snap)
	aws.emit(t, fakeStatus("aws/prod", model.SourceConnected, fakeTarget(snap.Digest, 1)))
	lr.publishAll(t, git, 1, "x", "prod/t/a")
	lr.propagate()
	_, rec := testLoopNext(t, lr)
	lr.stop(t)

	a, err := h.analyses.Analysis(context.Background(), rec.id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", rec.id, err)
	}
	if a.Status == model.AnalysisFailed || len(a.Inputs) != 2 {
		t.Fatalf("status %s, Inputs = %+v, want a baseline over the git and the aws read", a.Status, a.Inputs)
	}
	if keys := testEnvProfileKeys(a, "aws/prod"); !slices.Equal(keys, want) {
		t.Fatalf("aws/prod was analyzed keeping %q, want %q", keys, want)
	}
	return h, a
}

// testEnvProfileEdit is a change made after the baseline.
type testEnvProfileEdit struct {
	name   string
	global model.ClusterProfile
	lines  string
}

func testEnvProfileEdits() []testEnvProfileEdit {
	same := model.ClusterProfile{CNI: "calico", KeptTagKeys: []string{"team"}}
	other := model.ClusterProfile{CNI: "cilium", KeptTagKeys: []string{"owner"}}
	return []testEnvProfileEdit{
		{"nothing in the file", same, ""},
		{"global edited", other, ""},
		{"global tag keys edited", model.ClusterProfile{CNI: "calico", KeptTagKeys: []string{"owner"}}, ""},
		{"global removed", model.ClusterProfile{}, ""},
		{"own added", same, "profile: {cni: flannel, keptTagKeys: [app]}\n"},
		{"own edited", other, "profile: {cni: cilium, keptTagKeys: [team]}\n"},
		{"own tag keys edited", other, "profile: {cni: calico, keptTagKeys: [app]}\n"},
		{"own removed", other, ""},
	}
}

// testEnvProfileOpens rebuilds a after each edit and requires the values of
// the profile the analysis used: cni calico and the tag key team.
func testEnvProfileOpens(t *testing.T, h *testServiceHarness, a model.Analysis) {
	t.Helper()
	for _, edit := range testEnvProfileEdits() {
		t.Run(edit.name, func(t *testing.T) {
			testRegDirWrite(t, h.path, map[string]string{"environments/prod.yaml": testEnvProfileAWSFile("prod", edit.lines)})
			svc := h.open(t, func(c *inputs.Config) { c.GlobalProfile = edit.global })
			got, err := svc.Rebuild(context.Background(), a)
			if err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			if got.Fingerprint != a.Fingerprint {
				t.Errorf("Fingerprint = %q, want the stored %q", got.Fingerprint, a.Fingerprint)
			}
			if got.Profile.CNI != "calico" || !slices.Equal(got.Profile.KeptTagKeys, []string{"team"}) {
				t.Errorf("Profile = %+v, want cni calico and the tag key team", got.Profile)
			}
			i := slices.IndexFunc(got.Sources, func(s model.Source) bool { return s.ID == "aws/prod" })
			if i < 0 || !slices.Equal(got.Sources[i].KeptTagKeys, []string{"team"}) {
				t.Errorf("Sources = %+v, want aws/prod keeping the tag key team", got.Sources)
			}
		})
	}
}

type testEnvProfileOrigin struct {
	global model.ClusterProfile
	lines  string
}

// testEnvProfileOrigins are the two places the profile of a baseline can come
// from.
func testEnvProfileOrigins() map[string]testEnvProfileOrigin {
	used := model.ClusterProfile{CNI: "calico", KeptTagKeys: []string{"team"}}
	other := model.ClusterProfile{CNI: "flannel", KeptTagKeys: []string{"global"}}
	return map[string]testEnvProfileOrigin{
		"global": {used, ""},
		"own":    {other, "profile: {cni: calico, keptTagKeys: [team]}\n"},
	}
}

func TestEnvProfileRebuildAfterAnEdit(t *testing.T) {
	for name, origin := range testEnvProfileOrigins() {
		t.Run(name, func(t *testing.T) {
			h, a := testEnvProfileBaseline(t, origin.global, origin.lines)
			testEnvProfileOpens(t, h, a)
		})
	}
}

func TestEnvProfileRebuildOfARecordWithoutSources(t *testing.T) {
	for name, origin := range testEnvProfileOrigins() {
		t.Run(name, func(t *testing.T) {
			h, a := testEnvProfileBaseline(t, origin.global, origin.lines)
			a.Sources = nil
			testEnvProfileOpens(t, h, a)
		})
	}
}

// The aws source's tag keys are those of its entry in the analysis's Sources,
// even where Profile.KeptTagKeys, which the Bundle's profile takes, differ.
func TestEnvProfileRebuildTakesTheTagKeysOfSources(t *testing.T) {
	tests := []struct {
		name            string
		entry, recorded []string // the entry's keys, then the record's Profile's
	}{
		{"other keys", []string{"team"}, []string{"owner"}},
		{"profile keeps none", []string{"team"}, nil},
		{"entry keeps none", nil, []string{"team"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			global := model.ClusterProfile{CNI: "calico", KeptTagKeys: tt.entry}
			h, a := testEnvProfileBaselineKeeping(t, global, "", tt.entry)
			svc := h.open(t, func(c *inputs.Config) { c.GlobalProfile = global })

			// The record with other keys in its Profile, and the fingerprint of
			// the Bundle that then describes.
			b, err := svc.Rebuild(context.Background(), a)
			if err != nil {
				t.Fatalf("Rebuild of the baseline: %v", err)
			}
			if fp, err := model.ComputeFingerprint(b, testServiceLimits); err != nil || fp != a.Fingerprint {
				t.Fatalf("fixture: ComputeFingerprint = %q, %v, want the stored %q", fp, err, a.Fingerprint)
			}
			b.Profile.KeptTagKeys = tt.recorded
			a.Profile.KeptTagKeys = tt.recorded
			a.Profile.Sources = maps.Clone(a.Profile.Sources)
			a.Profile.Sources["keptTagKeys"] = model.ProfileFromAdmin
			baseline := a.Fingerprint
			if a.Fingerprint, err = model.ComputeFingerprint(b, testServiceLimits); err != nil {
				t.Fatalf("ComputeFingerprint: %v", err)
			}
			if a.Fingerprint == baseline {
				t.Fatal("fixture: the other keys did not change the fingerprint")
			}

			got, err := svc.Rebuild(context.Background(), a)
			if err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			if got.Fingerprint != a.Fingerprint {
				t.Errorf("Fingerprint = %q, want the stored %q", got.Fingerprint, a.Fingerprint)
			}
			i := slices.IndexFunc(got.Sources, func(s model.Source) bool { return s.ID == "aws/prod" })
			if i < 0 || !slices.Equal(got.Sources[i].KeptTagKeys, tt.entry) {
				t.Errorf("Sources = %+v, want aws/prod keeping %q", got.Sources, tt.entry)
			}
		})
	}
}

func TestEnvProfileRebuildRefusesAChangedAWSSource(t *testing.T) {
	origin := testEnvProfileOrigins()["own"]
	h, a := testEnvProfileBaseline(t, origin.global, origin.lines)
	without := a
	without.Sources = nil
	records := map[string]model.Analysis{"with Sources": a, "without Sources": without}
	same := func(c *inputs.Config) { c.GlobalProfile = origin.global }

	// The unchanged definition opens, so the refusal below is the change's.
	svc := h.open(t, same)
	for name, record := range records {
		if _, err := svc.Rebuild(context.Background(), record); err != nil {
			t.Fatalf("%s, unchanged: Rebuild: %v", name, err)
		}
	}

	moved := testEnvProfileFile("prod", "aws: {region: \"eu-central-1\", vpcID: \"vpc-2\"}\n"+origin.lines)
	testRegDirWrite(t, h.path, map[string]string{"environments/prod.yaml": moved})
	svc = h.open(t, same)
	for name, record := range records {
		if _, err := svc.Rebuild(context.Background(), record); !errors.Is(err, inputs.ErrNotRebuildable) {
			t.Errorf("%s: Rebuild error = %v, want ErrNotRebuildable", name, err)
		}
	}
}
