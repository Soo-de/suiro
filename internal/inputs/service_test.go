package inputs_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

func testServiceYAML() string {
	return testRegistrations([]string{"prod", "dev", "stage"},
		fakeApp("a", "prod"), fakeApp("b", "dev"), fakeApp("c", "stage"))
}

func TestNewServiceStartsNothing(t *testing.T) {
	h := testServiceSetup(t, testServiceYAML())
	svc := h.open(t)

	if got, want := svc.Environments(), []string{"dev", "prod", "stage"}; !slices.Equal(got, want) {
		t.Errorf("Environments = %v, want %v", got, want)
	}
	h.git.noWatch(t)
	if n := h.git.watchCount(); n != 0 {
		t.Errorf("Watch called %d times, want 0", n)
	}
	if d := h.clock.durations(); len(d) != 0 {
		t.Errorf("clock waits = %v, want none", d)
	}
	if n := len(h.reads.saveCalls()); n != 0 {
		t.Errorf("SaveRead called %d times, want 0", n)
	}
	if n := h.analyses.saved(); n != 0 {
		t.Errorf("SaveAnalysis called %d times, want 0", n)
	}
	if got := h.git.getCalls(); len(got) != 0 {
		t.Errorf("GetSnapshot called: %v", got)
	}
}

func TestServiceEnvironmentsSingle(t *testing.T) {
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	if got := h.open(t).Environments(); !slices.Equal(got, []string{"prod"}) {
		t.Errorf("Environments = %v, want [prod]", got)
	}
}

func TestNewServiceOptionalFieldsMayBeNil(t *testing.T) {
	h := testServiceSetup(t, testServiceYAML())
	h.cfg.Clock = nil
	h.open(t, func(c *inputs.Config) {
		c.Log, c.Clock, c.Profiles, c.ProfileStore, c.RuleStore = nil, nil, nil, nil, nil
	})
	h.open(t, func(c *inputs.Config) {
		c.Profiles = map[string]model.ClusterProfile{"prod": {CNI: "calico"}}
		c.ProfileStore = fakeProfileStore{}
		c.RuleStore = fakeRulesOf(model.RuleSet{})
	})
}

func TestNewServiceProfilesAreCloned(t *testing.T) {
	h := testServiceSetup(t, testServiceYAML())
	profiles := map[string]model.ClusterProfile{"prod": {CNI: "calico"}}
	svc := h.open(t, func(c *inputs.Config) { c.Profiles = profiles })
	profiles["dev"] = model.ClusterProfile{CNI: "cilium"}
	delete(profiles, "prod")
	if got := svc.Environments(); len(got) != 3 {
		t.Errorf("Environments = %v after the caller changed Profiles", got)
	}
}

func TestNewServiceConfigErrors(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*inputs.Config)
		want string
	}{
		{"missing AnalysisStore", func(c *inputs.Config) { c.AnalysisStore = nil },
			"inputs: Config.AnalysisStore is required"},
		{"missing Analyzer", func(c *inputs.Config) { c.Analyzer = nil },
			"inputs: Config.Analyzer is required"},
		{"zero AnalysisTimeout", func(c *inputs.Config) { c.AnalysisTimeout = 0 },
			"inputs: Config.AnalysisTimeout must be positive"},
		{"negative AnalysisTimeout", func(c *inputs.Config) { c.AnalysisTimeout = -time.Second },
			"inputs: Config.AnalysisTimeout must be positive"},
		{"zero Endpoints", func(c *inputs.Config) { c.Limits.Endpoints = 0 },
			"inputs: every Config.Limits field must be positive"},
		{"zero Rules", func(c *inputs.Config) { c.Limits.Rules = 0 },
			"inputs: every Config.Limits field must be positive"},
		{"zero PrefixesPerEndpoint", func(c *inputs.Config) { c.Limits.PrefixesPerEndpoint = 0 },
			"inputs: every Config.Limits field must be positive"},
		{"zero PortRangesPerPair", func(c *inputs.Config) { c.Limits.PortRangesPerPair = 0 },
			"inputs: every Config.Limits field must be positive"},
		{"zero Evaluations", func(c *inputs.Config) { c.Limits.Evaluations = 0 },
			"inputs: every Config.Limits field must be positive"},
		{"all limits zero", func(c *inputs.Config) { c.Limits = model.Limits{} },
			"inputs: every Config.Limits field must be positive"},
		{"negative limit", func(c *inputs.Config) { c.Limits.Rules = -1 },
			"inputs: every Config.Limits field must be positive"},
		// The checks run in the order the contract lists them.
		{"everything wrong reports AnalysisStore first", func(c *inputs.Config) {
			c.AnalysisStore, c.Analyzer, c.AnalysisTimeout, c.Limits = nil, nil, 0, model.Limits{}
		}, "inputs: Config.AnalysisStore is required"},
		{"Analyzer before timeout and limits", func(c *inputs.Config) {
			c.Analyzer, c.AnalysisTimeout, c.Limits = nil, 0, model.Limits{}
		}, "inputs: Config.Analyzer is required"},
		{"timeout before limits", func(c *inputs.Config) {
			c.AnalysisTimeout, c.Limits = 0, model.Limits{}
		}, "inputs: Config.AnalysisTimeout must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := testServiceSetup(t, testServiceYAML())
			svc, err := h.try(tt.mod)
			if err == nil {
				t.Fatalf("New succeeded, want %q", tt.want)
			}
			if svc != nil {
				t.Errorf("New returned a Service with its error %v", err)
			}
			if err.Error() != tt.want {
				t.Errorf("error = %q, want %q", err, tt.want)
			}
		})
	}
}

func TestNewServiceReadsErrors(t *testing.T) {
	t.Run("missing ReadStore", func(t *testing.T) {
		h := testServiceSetup(t, testServiceYAML())
		if _, err := h.try(func(c *inputs.Config) { c.ReadStore = nil }); err == nil {
			t.Fatal("New succeeded without a ReadStore")
		}
	})
	t.Run("missing file", func(t *testing.T) {
		h := testServiceSetup(t, testServiceYAML())
		_, err := h.try(func(c *inputs.Config) {
			c.RegistrationsFile = filepath.Join(t.TempDir(), "absent.yaml")
		})
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("error = %v, want one wrapping os.ErrNotExist", err)
		}
	})
	t.Run("invalid file", func(t *testing.T) {
		h := testServiceSetup(t, "apiVersion: suiro/v1\nkind: Nonsense\n")
		_, err := h.try()
		if !errors.Is(err, inputs.ErrInvalidRegistrations) {
			t.Errorf("error = %v, want one wrapping ErrInvalidRegistrations", err)
		}
	})
	t.Run("aws environment without a Cloud collector", func(t *testing.T) {
		yaml := fakeLayers(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")), "prod", fakeAWSLayer)
		h := testServiceSetup(t, yaml)
		_, err := h.try()
		if !errors.Is(err, inputs.ErrNoCollector) {
			t.Errorf("error = %v, want one wrapping ErrNoCollector", err)
		}
	})
}
