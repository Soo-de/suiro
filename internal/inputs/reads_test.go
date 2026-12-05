package inputs_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

func TestNewReadsGitFile(t *testing.T) {
	// "z" and "y" share a namespace, so the file has overlap warnings.
	yaml := testRegistrations([]string{"prod", "dev"},
		testApp{"t", "z", "prod", fakeRepo, "z", "shared"},
		testApp{"t", "b", "prod", fakeRepo, "b", "b"},
		testApp{"t", "y", "prod", fakeRepo, "y", "shared"},
		fakeApp("d", "dev"))
	h := testReadsSetup(t, yaml)
	h.cfg.Cloud = nil
	h.open(t)

	if got := h.r.Environments(); !slices.Equal(got, []string{"dev", "prod"}) {
		t.Errorf("Environments() = %q", got)
	}
	v := h.view(t, "prod")
	if v.Environment != "prod" {
		t.Errorf("Environment = %q", v.Environment)
	}
	var ids []model.SourceID
	for _, s := range v.Sources {
		ids = append(ids, s.Source.ID)
		if s.Digest != "" || s.State != "" {
			t.Errorf("%s: Digest = %q, State = %q, want both empty", s.Source.ID, s.Digest, s.State)
		}
		if s.Source.Kind != model.SourceGit || s.Source.Environment != "prod" || s.Source.Git == nil {
			t.Errorf("%s: Source = %+v, want a git source of prod", s.Source.ID, s.Source)
		}
	}
	if want := []model.SourceID{"t/b", "t/y", "t/z"}; !slices.Equal(ids, want) {
		t.Errorf("Sources = %q, want %q", ids, want)
	}
	want := []testProblemID{
		{model.ReasonRegistrationOverlap, "t/y"},
		{model.ReasonRegistrationOverlap, "t/z"},
		{model.ReasonSourceUnread, "t/b"},
		{model.ReasonSourceUnread, "t/y"},
		{model.ReasonSourceUnread, "t/z"},
	}
	if got := testProblemIDs(v.Problems); !slices.Equal(got, want) {
		t.Fatalf("Problems = %v, want %v", got, want)
	}
	for _, p := range v.Problems {
		if p.Reason == model.ReasonSourceUnread {
			fakeContains(t, p.Message, "no status from the collector yet")
		}
	}
	if got := h.changed.all(); len(got) != 0 {
		t.Errorf("NewReads called Changed(%q)", got)
	}
	if n := h.git.watchCount(); n != 0 {
		t.Errorf("NewReads called Watch %d times", n)
	}
	if got := h.logs.named("registrations loaded"); len(got) != 1 || got[0].level != slog.LevelInfo {
		t.Errorf(`"registrations loaded" records = %v, want one Info`, got)
	}
}

func TestNewReadsEnvironmentWithoutSources(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"empty", "prod"}, fakeApp("a", "prod")))
	h.open(t)
	v := h.view(t, "empty")
	if len(v.Sources) != 0 || v.Problems != nil {
		t.Errorf("View(empty) = %+v, want no sources and nil Problems", v)
	}
}

func TestNewReadsOptionalConfig(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	h.cfg.Changed, h.cfg.Log, h.cfg.Clock, h.cfg.Profiles = nil, nil, nil, nil
	h.open(t)
	h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)
}

func TestNewReadsNoCollector(t *testing.T) {
	two := testRegistrations([]string{"dev", "prod"}, fakeApp("b", "prod"), fakeApp("a", "dev"))
	cloud := testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"))
	cloud = fakeLayers(t, cloud, "prod", fakeAWSLayer+fakeClusterLayer)
	cloud = fakeLayers(t, cloud, "dev", fakeAWSLayer)

	tests := []struct {
		name         string
		yaml         string
		noGit, noCld bool
		want         []string // IDs the error names, in order; nil = accepted
	}{
		{"aws and cluster without cloud", cloud, false, true, []string{"aws/dev", "aws/prod", "cluster/prod"}},
		{"aws and cluster with cloud", cloud, false, false, nil},
		{"cluster only without cloud", fakeLayers(t, testRegistrations([]string{"prod"}), "prod", fakeClusterLayer),
			false, true, []string{"cluster/prod"}},
		{"git without git", two, true, false, []string{"t/a", "t/b"}},
		{"git with git", two, false, true, nil},
		{"cloud sources without git", fakeLayers(t, testRegistrations([]string{"prod"}), "prod", fakeAWSLayer),
			true, false, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := testReadsSetup(t, tt.yaml)
			if tt.noGit {
				h.cfg.Git = nil
			}
			if tt.noCld {
				h.cfg.Cloud = nil
			}
			r, err := inputs.NewReads(context.Background(), h.cfg)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("NewReads: %v", err)
				}
				return
			}
			if !errors.Is(err, inputs.ErrNoCollector) {
				t.Fatalf("error = %v, want one matching ErrNoCollector", err)
			}
			if r != nil {
				t.Errorf("a refused file still returned Reads")
			}
			last := -1
			for _, id := range tt.want {
				at := strings.Index(err.Error(), id)
				if at < 0 || at < last {
					t.Errorf("error does not name %q in sorted order: %v", tt.want, err)
					break
				}
				last = at
			}
		})
	}
}

func TestNewReadsErrors(t *testing.T) {
	good := testRegistrations([]string{"prod"}, fakeApp("a", "prod"))
	tests := []struct {
		name string
		yaml string
		edit func(*inputs.ReadsConfig)
		is   error // nil = any error
	}{
		{"invalid file", "kind: Nonsense\n", nil, inputs.ErrInvalidRegistrations},
		{"empty file", "", nil, inputs.ErrInvalidRegistrations},
		{"oversized file", good + "#" + strings.Repeat("x", 1<<20) + "\n", nil, inputs.ErrInvalidRegistrations},
		{"missing file", good, func(c *inputs.ReadsConfig) {
			c.RegistrationsFile = filepath.Join(filepath.Dir(c.RegistrationsFile), "absent.yaml")
		}, os.ErrNotExist},
		{"empty path", good, func(c *inputs.ReadsConfig) { c.RegistrationsFile = "" }, nil},
		{"zero reload interval", good, func(c *inputs.ReadsConfig) { c.ReloadInterval = 0 }, nil},
		{"negative reload interval", good, func(c *inputs.ReadsConfig) { c.ReloadInterval = -1 }, nil},
		{"zero heartbeat", good, func(c *inputs.ReadsConfig) { c.Heartbeat = 0 }, nil},
		{"negative heartbeat", good, func(c *inputs.ReadsConfig) { c.Heartbeat = -1 }, nil},
		{"nil store", good, func(c *inputs.ReadsConfig) { c.Store = nil }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := testReadsSetup(t, tt.yaml)
			if tt.edit != nil {
				tt.edit(&h.cfg)
			}
			r, err := inputs.NewReads(context.Background(), h.cfg)
			if err == nil || r != nil {
				t.Fatalf("NewReads = %v, %v, want nil and an error", r, err)
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("error = %v, want one matching %v", err, tt.is)
			}
		})
	}
}

func TestReadsStartHoldsStoredReads(t *testing.T) {
	yaml := testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod"))
	h := testReadsSetup(t, yaml)
	old := fakeSnapshot(t, "t/a", "old")
	latest := fakeSnapshot(t, "t/a", "new")
	h.store.preload(t, old, latest)
	h.open(t)

	if got := h.source(t, "prod", "t/a"); got.Digest != latest.Digest || got.State != "" {
		t.Errorf("t/a = %+v, want Digest %s and no State", got, latest.Digest)
	}
	h.wantProblems(t, "prod", "t/a")
	if got := h.source(t, "prod", "t/b"); got.Digest != "" {
		t.Errorf("t/b: Digest = %q, want none", got.Digest)
	}
	h.wantProblems(t, "prod", "t/b", model.ReasonSourceUnread)
	if got := h.changed.all(); len(got) != 0 {
		t.Errorf("NewReads called Changed(%q)", got)
	}
}

func TestReadsStartIgnoresRecords(t *testing.T) {
	yaml := testRegistrations([]string{"prod"}, fakeApp("a", "prod"))

	t.Run("pull request record", func(t *testing.T) {
		h := testReadsSetup(t, yaml)
		s := fakeSnapshot(t, "t/a", "a")
		s.Key.PullRequest, s.PullRequest = 7, testPR()
		h.store.preload(t, s)
		h.open(t)
		if got := h.source(t, "prod", "t/a").Digest; got != "" {
			t.Errorf("Digest = %q, want none", got)
		}
		h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)
	})

	t.Run("unregistered source", func(t *testing.T) {
		h := testReadsSetup(t, yaml)
		h.store.preload(t, fakeSnapshot(t, "t/gone", "a"))
		h.open(t)
		v := h.view(t, "prod")
		if len(v.Sources) != 1 || v.Sources[0].Source.ID != "t/a" || v.Sources[0].Digest != "" {
			t.Errorf("Sources = %+v, want t/a unread only", v.Sources)
		}
		want := []testProblemID{{model.ReasonSourceUnread, "t/a"}}
		if got := testProblemIDs(v.Problems); !slices.Equal(got, want) {
			t.Errorf("Problems = %v, want %v", got, want)
		}
	})

	t.Run("another contract version", func(t *testing.T) {
		h := testReadsSetup(t, yaml)
		s := fakeSnapshot(t, "t/a", "a")
		s.ContractVersion = model.ContractVersion + 1
		h.store.preload(t, fakeRehash(t, s))
		h.open(t)
		if got := h.source(t, "prod", "t/a").Digest; got != "" {
			t.Errorf("Digest = %q, want none", got)
		}
		h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)
		if len(h.logs.at(slog.LevelWarn)) == 0 {
			t.Errorf("no Warn for a record of another contract version")
		}
	})

	t.Run("body not found", func(t *testing.T) {
		h := testReadsSetup(t, yaml)
		h.store.preload(t, fakeSnapshot(t, "t/a", "a"))
		h.store.snapshotErr = store.ErrNotFound
		h.open(t)
		if got := h.source(t, "prod", "t/a").Digest; got != "" {
			t.Errorf("Digest = %q, want none", got)
		}
		h.wantProblems(t, "prod", "t/a", model.ReasonSourceUnread)
		if len(h.logs.at(slog.LevelWarn)) == 0 {
			t.Errorf("no Warn for a dropped read")
		}
	})
}

func TestReadsStartStoreFailure(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	h.store.preload(t, fakeSnapshot(t, "t/a", "a"))
	h.store.snapshotErr = errors.New("disk on fire")
	r, err := inputs.NewReads(context.Background(), h.cfg)
	if err == nil || r != nil {
		t.Fatalf("NewReads = %v, %v, want nil and the store's error", r, err)
	}
	if !errors.Is(err, h.store.snapshotErr) {
		t.Errorf("error = %v, want it to wrap the store's error", err)
	}
}

func TestReadsStartUnknownReasonCodes(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	h.store.preload(t, fakeSnapshot(t, "t/a", "a",
		model.Problem{Reason: "zz-future-code", Subject: "x"},
		model.Problem{Reason: model.ReasonKindUnrecognized, Subject: "k"},
		model.Problem{Reason: "aa-future-code", Subject: "x"},
		model.Problem{Reason: "zz-future-code", Subject: "y"}))
	h.open(t)

	got := h.wantProblems(t, "prod", "t/a", model.ReasonCodeUnknown, model.ReasonCodeUnknown)
	for i, code := range []string{"aa-future-code", "zz-future-code"} {
		if want := `reason code "` + code + `" is not known to this build`; got[i].Message != want {
			t.Errorf("Message[%d] = %q, want %q", i, got[i].Message, want)
		}
	}
}

func TestReadsViewUnknownEnvironment(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	h.open(t)
	for _, env := range []string{"", "Prod", "staging"} {
		if _, err := h.r.View(env); !errors.Is(err, inputs.ErrUnknownEnvironment) {
			t.Errorf("View(%q) error = %v, want one matching ErrUnknownEnvironment", env, err)
		}
	}
}

func TestReadsViewBelongsToTheCaller(t *testing.T) {
	yaml := testRegistrations([]string{"prod"},
		testApp{"t", "a", "prod", fakeRepo, "a", "shared"},
		testApp{"t", "b", "prod", fakeRepo, "b", "shared"})
	h := testReadsSetup(t, yaml)
	h.open(t)

	v := h.view(t, "prod")
	for i := range v.Sources {
		v.Sources[i].Source.Git.Path = "changed"
		v.Sources[i].Source.ID = "changed"
		v.Sources[i].Digest = "changed"
		v.Sources[i].State = "changed"
	}
	for i := range v.Problems {
		v.Problems[i] = model.Problem{Reason: "changed"}
	}
	envs := h.r.Environments()
	envs[0] = "changed"

	again := h.view(t, "prod")
	if len(again.Sources) != 2 {
		t.Fatalf("Sources = %+v", again.Sources)
	}
	for i, id := range []model.SourceID{"t/a", "t/b"} {
		s := again.Sources[i]
		if s.Source.ID != id || s.Digest != "" || s.State != "" || s.Source.Git.Path != string(id[2:]) {
			t.Errorf("source %d changed with the caller's copy: %+v (git %+v)", i, s, s.Source.Git)
		}
	}
	want := []testProblemID{
		{model.ReasonRegistrationOverlap, "t/a"},
		{model.ReasonRegistrationOverlap, "t/b"},
		{model.ReasonSourceUnread, "t/a"},
		{model.ReasonSourceUnread, "t/b"},
	}
	if got := testProblemIDs(again.Problems); !slices.Equal(got, want) {
		t.Errorf("Problems = %v, want %v", got, want)
	}
	if got := h.r.Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments() = %q", got)
	}
}

func TestReadsStartKeptTagKeys(t *testing.T) {
	yaml := testRegistrations([]string{"dev", "prod"}, fakeApp("a", "prod"))
	yaml = fakeLayers(t, yaml, "prod", fakeAWSLayer+fakeClusterLayer)
	yaml = fakeLayers(t, yaml, "dev", fakeAWSLayer)
	h := testReadsSetup(t, yaml)
	h.cfg.Profiles = map[string]model.ClusterProfile{"prod": {KeptTagKeys: []string{"b", "a", "b"}}}
	h.open(t).run(t)

	w := h.cloud.nextWatch(t)
	want := map[model.SourceID][]string{"aws/dev": nil, "aws/prod": {"a", "b"}, "cluster/prod": nil}
	if len(w.sources) != len(want) {
		t.Fatalf("cloud Watch list = %q", w.ids())
	}
	for _, s := range w.sources {
		if !slices.Equal(s.KeptTagKeys, want[s.ID]) {
			t.Errorf("%s: KeptTagKeys = %q, want %q", s.ID, s.KeptTagKeys, want[s.ID])
		}
	}
}
