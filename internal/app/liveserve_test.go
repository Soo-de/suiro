package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/api/apitest"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testLiveLimits differ from every default, so a default taken by mistake shows.
var testLiveLimits = model.Limits{Endpoints: 301, Rules: 1999, PrefixesPerEndpoint: 63, PortRangesPerPair: 62, Evaluations: 4999999}

// testLiveConfig is a live-mode server config over a registrations folder
// that holds regs. The address is free but not yet taken.
func testLiveConfig(t *testing.T, regs string) config.Server {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "registrations")
	testutil.WriteRegistrations(t, dir, regs)
	return config.Server{
		HTTPAddr: testServeFreeAddr(t),
		Live: &config.LiveMode{
			RegistrationsDir: dir,
			GitCollectorAddr: "git-collector:9090",
			MessageLimit:     64 << 20,
			Heartbeat:        time.Minute,
			AnalysisTimeout:  time.Minute,
			AnalysisLimits:   testLiveLimits,
			ParallelAnalyses: 1,
		},
	}
}

// testLiveRun is one serveLive running over fakes.
type testLiveRun struct {
	cfg    config.Server
	base   string
	log    *testServerLog
	git    *fakeLiveCollector
	clock  *fakeLiveClock
	client *http.Client
	cancel context.CancelFunc
	done   chan error
	ended  bool
}

// testLiveStart runs serveLive and returns once the server is listening.
func testLiveStart(t *testing.T, cfg config.Server) *testLiveRun {
	t.Helper()
	r := &testLiveRun{
		cfg: cfg, base: "http://" + cfg.HTTPAddr, log: &testServerLog{},
		git: fakeLiveNewCollector(), clock: fakeLiveNewClock(), client: testServeClient(),
		done: make(chan error, 1),
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.done <- serveLive(ctx, cfg, r.git, r.clock, r.log.logger()) }()
	t.Cleanup(func() {
		cancel()
		if !r.ended {
			select {
			case err := <-r.done:
				if err != nil {
					t.Errorf("serveLive returned %v after its context was cancelled, want nil", err)
				}
			case <-time.After(testLiveWait):
				t.Error("serveLive did not return after its context was cancelled")
			}
		}
	})
	deadline := time.After(testLiveWait)
	for len(r.log.records(t, "serving")) == 0 {
		select {
		case err := <-r.done:
			r.ended = true
			t.Fatalf("serveLive returned before serving: %v", err)
		case <-deadline:
			t.Fatal("serveLive never started serving")
		case <-time.After(5 * time.Millisecond):
		}
	}
	return r
}

// stop cancels the run and returns what serveLive returned.
func (r *testLiveRun) stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	err := testServeReturn(t, r.done)
	r.ended = true
	return err
}

func (r *testLiveRun) get(t *testing.T, op, path string, wantStatus int) []byte {
	t.Helper()
	status, hdr, body := fakeLiveGet(t, r.client, r.base+path)
	apitest.CheckResponse(t, op, status, hdr, body)
	if status != wantStatus {
		t.Fatalf("GET %s: status %d, want %d: %s", path, status, wantStatus, body)
	}
	return body
}

func (r *testLiveRun) environments(t *testing.T) []api.Environment {
	t.Helper()
	var l api.EnvironmentList
	if err := json.Unmarshal(r.get(t, "listEnvironments", "/api/v1/environments", http.StatusOK), &l); err != nil {
		t.Fatal(err)
	}
	return l.Items
}

// lab returns the environment "lab" of the list.
func (r *testLiveRun) lab(t *testing.T) api.Environment {
	t.Helper()
	for _, e := range r.environments(t) {
		if e.Name == "lab" {
			return e
		}
	}
	t.Fatal("environment lab is not listed")
	return api.Environment{}
}

// awaitWorker waits until the environment's first baseline wait has been
// requested, which is when a change reaches its loop.
func (r *testLiveRun) awaitWorker(t *testing.T) {
	t.Helper()
	deadline := time.After(testLiveWait)
	for r.clock.requests(inputs.FirstBaselineWait) == 0 {
		select {
		case <-deadline:
			t.Fatal("the environment's baseline loop never started")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// analyze publishes the registered source's read and releases the quiet
// period until done holds for the environment lab.
func (r *testLiveRun) analyze(t *testing.T, done func(api.Environment) bool) api.Environment {
	t.Helper()
	w := r.git.nextWatch(t)
	r.awaitWorker(t)
	r.git.publish(w, fakeLiveSnapshot(t))
	var env api.Environment
	r.clock.fireUntil(t, inputs.QuietPeriod, "the analysis", func() bool {
		env = r.lab(t)
		return done(env)
	})
	return env
}

func testLiveHasBaseline(e api.Environment) bool { return e.Baseline != nil }

func testLiveSummary(t *testing.T, r *testLiveRun, id model.AnalysisID) api.AnalysisSummary {
	t.Helper()
	var s api.AnalysisSummary
	if err := json.Unmarshal(r.get(t, "getAnalysis", fmt.Sprintf("/api/v1/analyses/%d", id), http.StatusOK), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func testLiveDetailPath(id model.AnalysisID, k model.PathKey) string {
	_, ports, _ := strings.Cut(k.String(), " : ")
	q := url.Values{"source": {string(k.Source)}, "destination": {string(k.Destination)}, "ports": {ports}}
	return fmt.Sprintf("/api/v1/analyses/%d/paths/detail?%s", id, q.Encode())
}

// testLiveFirstPath returns a path the analysis lists.
func testLiveFirstPath(t *testing.T, r *testLiveRun, id model.AnalysisID) model.PathKey {
	t.Helper()
	var l api.PathList
	body := r.get(t, "listPaths", fmt.Sprintf("/api/v1/analyses/%d/paths?namespace=payments", id), http.StatusOK)
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Items) == 0 {
		t.Fatalf("analysis %d lists no paths in payments: %s", id, body)
	}
	return l.Items[0].Key
}

// testLiveNeverBinds runs serveLive with the address of cfg held by this
// test and returns the error.
func testLiveNeverBinds(t *testing.T, cfg config.Server) error {
	t.Helper()
	taken := testServeListen(t, "127.0.0.1:0")
	cfg.HTTPAddr = taken.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), testLiveWait)
	defer cancel()
	err := serveLive(ctx, cfg, fakeLiveNewCollector(), fakeLiveNewClock(), (&testServerLog{}).logger())
	if err == nil {
		t.Fatal("serveLive returned nil, want an error")
	}
	if strings.Contains(err.Error(), "address already in use") {
		t.Errorf("serveLive tried to bind: %v", err)
	}
	if err := taken.Close(); err != nil {
		t.Fatal(err)
	}
	if err := testServeListen(t, cfg.HTTPAddr).Close(); err != nil {
		t.Fatal(err)
	}
	return err
}

func TestServeLiveRegistrationsFolderMissing(t *testing.T) {
	cfg := testLiveConfig(t, "")
	cfg.Live.RegistrationsDir += ".missing"
	err := testLiveNeverBinds(t, cfg)
	if !strings.Contains(err.Error(), cfg.Live.RegistrationsDir) {
		t.Errorf("error %q does not contain the folder's path %q", err, cfg.Live.RegistrationsDir)
	}
}

// The server hands its setting to inputs, so inputs' refusal stops the start.
func TestServeLiveHandsParallelAnalysesToInputs(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ParallelAnalyses = 0
	err := testLiveNeverBinds(t, cfg)
	if want := "Config.ParallelAnalyses must be at least 1"; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not contain %q", err, want)
	}
}

func TestServeLiveProfileFileMissing(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ClusterProfileFile = cfg.Live.RegistrationsDir + ".profile-missing"
	err := testLiveNeverBinds(t, cfg)
	if !strings.Contains(err.Error(), cfg.Live.ClusterProfileFile) {
		t.Errorf("error %q does not name the profile file %q", err, cfg.Live.ClusterProfileFile)
	}
	if want := fmt.Sprintf("cluster profile file %q", cfg.Live.ClusterProfileFile); !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "registrations folder") {
		t.Errorf("error %q, want it to contain %s and not registrations folder", err, want)
	}
}

func TestServeLiveProfileFileInvalid(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "unknownField: 1\n")
	err := testLiveNeverBinds(t, cfg)
	if !errors.Is(err, inputs.ErrInvalidProfile) {
		t.Errorf("error %v, want it to wrap ErrInvalidProfile", err)
	}
	if !strings.Contains(err.Error(), cfg.Live.ClusterProfileFile) {
		t.Errorf("error %q does not name the profile file %q", err, cfg.Live.ClusterProfileFile)
	}
	if want := fmt.Sprintf("cluster profile file %q", cfg.Live.ClusterProfileFile); !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "registrations folder") {
		t.Errorf("error %q, want it to contain %s and not registrations folder", err, want)
	}
}

func TestRunServerLiveListsEnvironmentsBeforeAnyRead(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	// Nothing listens at the collector address: the server still serves.
	cfg.Live.GitCollectorAddr = testServeFreeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunServer(ctx, cfg, (&testServerLog{}).logger()) }()

	client := testServeClient()
	deadline := time.After(testServeWait)
	var status int
	var hdr http.Header
	var body []byte
	for {
		resp, err := client.Get("http://" + cfg.HTTPAddr + "/api/v1/environments")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		select {
		case runErr := <-done:
			t.Fatalf("RunServer returned early: %v", runErr)
		case <-deadline:
			t.Fatalf("no answer: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	status, hdr, body = fakeLiveGet(t, client, "http://"+cfg.HTTPAddr+"/api/v1/environments")
	apitest.CheckResponse(t, "listEnvironments", status, hdr, body)
	var l api.EnvironmentList
	if err := json.Unmarshal(body, &l); err != nil {
		t.Fatal(err)
	}
	if status != http.StatusOK || len(l.Items) != 1 || l.Items[0].Name != "lab" || l.Items[0].Baseline != nil || l.Items[0].LatestAttempt != nil {
		t.Errorf("status %d, environments %+v, want 200 and lab with no refs", status, l.Items)
	}
	cancel()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("RunServer returned %v, want nil", err)
	}
}

func TestRunServerLiveWithDoneContext(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.GitCollectorAddr = testServeFreeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- RunServer(ctx, cfg, (&testServerLog{}).logger()) }()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("RunServer returned %v, want nil", err)
	}
}

func TestServeLiveStopsOnCancelAndLogsAsInputs(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy")))
	if got := r.lab(t); got.Baseline != nil || got.LatestAttempt != nil {
		t.Errorf("lab = %+v, want no refs before any read", got)
	}
	deadline := time.After(testLiveWait)
	for len(r.log.records(t, "registrations loaded")) == 0 {
		select {
		case <-deadline:
			t.Fatal("the inputs Service logged nothing")
		case <-time.After(5 * time.Millisecond):
		}
	}
	for _, rec := range r.log.records(t, "registrations loaded") {
		if rec["component"] != "inputs" {
			t.Errorf("record %v lacks component=inputs", rec)
		}
	}
	if err := r.stop(t); err != nil {
		t.Errorf("serveLive returned %v, want nil", err)
	}
}

func TestServeLiveEndToEnd(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy")))
	env := r.analyze(t, testLiveHasBaseline)
	if env.Baseline.Status != model.AnalysisDone || env.LatestAttempt != nil {
		t.Fatalf("lab = %+v, want a done baseline and no latestAttempt", env)
	}
	id := env.Baseline.ID

	s := testLiveSummary(t, r, id)
	if s.Limits != testLiveLimits {
		t.Errorf("limits %+v, want the configured %+v", s.Limits, testLiveLimits)
	}
	if s.Environment != "lab" || s.Kind != model.AnalysisBaseline {
		t.Errorf("analysis %s %s, want a baseline of lab", s.Kind, s.Environment)
	}
	key := testLiveFirstPath(t, r, id)
	var d model.PathDetail
	if err := json.Unmarshal(r.get(t, "getPathDetail", testLiveDetailPath(id, key), http.StatusOK), &d); err != nil {
		t.Fatal(err)
	}
	if d.Key != key {
		t.Errorf("detail of %s, want %s", d.Key, key)
	}
	if err := r.stop(t); err != nil {
		t.Errorf("serveLive returned %v, want nil", err)
	}
}

func TestServeLiveProfileFileFillsAdminValues(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "cni: calico\n")
	r := testLiveStart(t, cfg)
	env := r.analyze(t, testLiveHasBaseline)
	p := testLiveSummary(t, r, env.Baseline.ID).Profile
	if p.CNI != "calico" || p.Sources["cni"] != model.ProfileFromAdmin {
		t.Errorf("profile cni %q from %q, want calico from admin", p.CNI, p.Sources["cni"])
	}
}

func TestServeLiveWithoutProfileFileHasNoAdminValues(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy")))
	env := r.analyze(t, testLiveHasBaseline)
	p := testLiveSummary(t, r, env.Baseline.ID).Profile
	if p.CNI != "" {
		t.Errorf("profile cni %q, want none", p.CNI)
	}
	for field, source := range p.Sources {
		if source == model.ProfileFromAdmin {
			t.Errorf("profile field %s is from admin without a profile file", field)
		}
	}
}

func TestServeLiveTimeoutShowsAFailedAttempt(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.AnalysisTimeout = time.Nanosecond
	r := testLiveStart(t, cfg)
	env := r.analyze(t, func(e api.Environment) bool { return e.LatestAttempt != nil || e.Baseline != nil })
	if env.Baseline != nil || env.LatestAttempt == nil || env.LatestAttempt.Status != model.AnalysisFailed {
		t.Fatalf("lab = %+v, want a failed latestAttempt and no baseline", env)
	}
	if got := testLiveSummary(t, r, env.LatestAttempt.ID).Status; got != model.AnalysisFailed {
		t.Errorf("analysis status %q, want failed", got)
	}
}

func TestServeLiveDetailGoneAfterRegistrationChange(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy")))
	env := r.analyze(t, testLiveHasBaseline)
	id := env.Baseline.ID
	key := testLiveFirstPath(t, r, id)
	r.get(t, "getPathDetail", testLiveDetailPath(id, key), http.StatusOK)

	// The source's path changes, so the registration the baseline rests on
	// is no longer in force once the reload takes effect.
	testutil.WriteRegistrations(t, r.cfg.Live.RegistrationsDir, testLiveRegistrations("deploy/other"))
	r.clock.fireUntil(t, inputs.QuietPeriod, "the registrations reload", func() bool {
		return len(r.log.records(t, "registrations reloaded")) > 0
	})
	r.get(t, "getPathDetail", testLiveDetailPath(id, key), http.StatusGone)
	// The analysis itself stays readable.
	if got := testLiveSummary(t, r, id); got.Status != model.AnalysisDone {
		t.Errorf("analysis status %q, want done", got.Status)
	}
	if names := slices.Collect(func(yield func(string) bool) {
		for _, e := range r.environments(t) {
			if !yield(e.Name) {
				return
			}
		}
	}); !slices.Equal(names, []string{"lab"}) {
		t.Errorf("environments %v, want [lab]", names)
	}
}

func TestServeLiveWaitsForTheServiceToReturn(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	// testLiveStart is not used: its cleanup would wait on a held Watch.
	collector := fakeLiveNewCollector()
	collector.hold = make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(collector.hold) }) }
	t.Cleanup(release)
	log := &testServerLog{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serveLive(ctx, cfg, collector, fakeLiveNewClock(), log.logger()) }()
	collector.nextWatch(t) // the Service is inside Watch

	cancel()
	select {
	case err := <-done:
		t.Fatalf("serveLive returned %v while the Service's Watch was still running", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("serveLive returned %v, want nil", err)
	}
}

func TestServeLiveProfileOfEveryDeclaredEnvironment(t *testing.T) {
	regs := testLiveRegistrations("deploy") + `  - name: "worker"
    team: "payments"
    environment: "prod"
    source: {repoURL: "https://github.com/acme/payments", path: "deploy", targetRevision: main, render: plain}
    destination: {namespace: "payments"}
`
	regs = strings.Replace(regs, "environments:\n  - name: \"lab\"\n", "environments:\n  - name: \"lab\"\n  - name: \"prod\"\n", 1)
	cfg := testLiveConfig(t, regs)
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "cni: calico\n")
	r := testLiveStart(t, cfg)

	w := r.git.nextWatch(t)
	deadline := time.After(testLiveWait)
	for r.clock.requests(inputs.FirstBaselineWait) < 2 {
		select {
		case <-deadline:
			t.Fatal("the baseline loops never started")
		case <-time.After(5 * time.Millisecond):
		}
	}
	r.git.publish(w, fakeLiveSnapshot(t))
	r.git.publish(w, testutil.Snapshot(t, model.ReadKey{Source: "prod/payments/worker"}, "api.yaml", testAPIManifests))
	both := func() bool {
		n := 0
		for _, e := range r.environments(t) {
			if e.Baseline != nil {
				n++
			}
		}
		return n == 2
	}
	r.clock.fireUntil(t, inputs.QuietPeriod, "both baselines", both)
	for _, e := range r.environments(t) {
		p := testLiveSummary(t, r, e.Baseline.ID).Profile
		if p.CNI != "calico" || p.Sources["cni"] != model.ProfileFromAdmin {
			t.Errorf("environment %s: profile cni %q from %q, want calico from admin", e.Name, p.CNI, p.Sources["cni"])
		}
	}
}

func TestServeLiveProfileFileMissingNamesTheProfile(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ClusterProfileFile = filepath.Join(t.TempDir(), "absent-profile.yaml")
	err := testLiveNeverBinds(t, cfg)
	if !strings.Contains(err.Error(), cfg.Live.ClusterProfileFile) {
		t.Errorf("error %q does not name the profile file %q", err, cfg.Live.ClusterProfileFile)
	}
	if want := fmt.Sprintf("cluster profile file %q", cfg.Live.ClusterProfileFile); !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "registrations folder") {
		t.Errorf("error %q, want it to contain %s and not registrations folder", err, want)
	}
}

func TestServeLiveRegistrationsFolderMissingWithProfile(t *testing.T) {
	cfg := testLiveConfig(t, "")
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "cni: calico\n")
	cfg.Live.RegistrationsDir = filepath.Join(t.TempDir(), "absent-registrations")
	err := testLiveNeverBinds(t, cfg)
	if !strings.Contains(err.Error(), cfg.Live.RegistrationsDir) {
		t.Errorf("error %q does not contain the registrations path %q", err, cfg.Live.RegistrationsDir)
	}
	if want := fmt.Sprintf("registrations folder %q", cfg.Live.RegistrationsDir); !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "cluster profile file") {
		t.Errorf("error %q, want it to contain %s and not cluster profile file", err, want)
	}
}

// testEnvProfileRecord returns the one log record with msg.
func testEnvProfileRecord(t *testing.T, r *testLiveRun, msg, level string) map[string]any {
	t.Helper()
	got := r.log.records(t, msg)
	if len(got) != 1 || got[0]["level"] != level {
		t.Fatalf("records %q = %v, want one of level %s", msg, got, level)
	}
	return got[0]
}

func TestServeLiveLogsAMissingProfile(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy")))
	testEnvProfileRecord(t, r, "no cluster profile file; an environment without its own profile is analyzed with an unknown one", "WARN")
	if got := r.log.records(t, "cluster profile loaded"); len(got) != 0 {
		t.Errorf("records %v without a profile file", got)
	}
}

func TestServeLiveLogsTheProfileFile(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "cni: calico\n")
	r := testLiveStart(t, cfg)
	rec := testEnvProfileRecord(t, r, "cluster profile loaded", "INFO")
	if rec["file"] != cfg.Live.ClusterProfileFile {
		t.Errorf("file = %v, want %q", rec["file"], cfg.Live.ClusterProfileFile)
	}
	for key := range rec {
		if !slices.Contains([]string{"time", "level", "msg", "file"}, key) {
			t.Errorf("record %v holds the attribute %q, want file only", rec, key)
		}
	}
}

func TestServeLiveProfileOfAnEnvironmentAddedAfterStart(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "cni: calico\n")
	r := testLiveStart(t, cfg)
	r.git.nextWatch(t)
	r.awaitWorker(t)

	regs := testLiveRegistrations("deploy") + `  - name: "worker"
    team: "payments"
    environment: "prod"
    source: {repoURL: "https://github.com/acme/payments", path: "deploy", targetRevision: main, render: plain}
    destination: {namespace: "payments"}
`
	regs = strings.Replace(regs, "environments:\n  - name: \"lab\"\n", "environments:\n  - name: \"lab\"\n  - name: \"prod\"\n", 1)
	testutil.WriteRegistrations(t, cfg.Live.RegistrationsDir, regs)
	r.clock.fireUntil(t, inputs.QuietPeriod, "the registrations reload", func() bool {
		return len(r.log.records(t, "registrations reloaded")) > 0
	})

	w := r.git.nextWatch(t)
	deadline := time.After(testLiveWait)
	for r.clock.requests(inputs.FirstBaselineWait) < 2 {
		select {
		case <-deadline:
			t.Fatal("the new environment's baseline loop never started")
		case <-time.After(5 * time.Millisecond):
		}
	}
	r.git.publish(w, testutil.Snapshot(t, model.ReadKey{Source: "prod/payments/worker"}, "api.yaml", testAPIManifests))
	var id model.AnalysisID
	r.clock.fireUntil(t, inputs.QuietPeriod, "the baseline of prod", func() bool {
		for _, e := range r.environments(t) {
			if e.Name == "prod" && e.Baseline != nil {
				id = e.Baseline.ID
				return true
			}
		}
		return false
	})
	p := testLiveSummary(t, r, id).Profile
	if p.CNI != "calico" || p.Sources["cni"] != model.ProfileFromAdmin {
		t.Errorf("prod: profile cni %q from %q, want calico from admin", p.CNI, p.Sources["cni"])
	}
}

func TestServeLiveOwnProfileReplacesTheFile(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.ClusterProfileFile = testLiveWriteFile(t, "profile.yaml", "cni: calico\nnetworkPolicyEnforcement: on\n")
	testEnvProfileWrite(t, cfg.Live.RegistrationsDir, "profile: {cni: cilium}\n")
	r := testLiveStart(t, cfg)
	env := r.analyze(t, testLiveHasBaseline)
	p := testLiveSummary(t, r, env.Baseline.ID).Profile
	if p.CNI != "cilium" || p.Sources["cni"] != model.ProfileFromAdmin || p.NetworkPolicyEnforcement != "" {
		t.Errorf("profile = %+v, want cni cilium from admin and nothing of the file", p)
	}
}
