// Package config is the only place that reads the process environment. Each
// program loads its typed settings here and passes them down; no other package
// calls os.Getenv, so every setting is listed in this package and, without a
// value, in .env.example. The PostgreSQL driver also takes libpq's PG*
// variables as defaults for what SUIRO_DATABASE_URL leaves out, and the test
// helper internal/store/postgres/pgtest reads SUIRO_TEST_DATABASE_URL and CI;
// neither is a Suiro setting.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// Lookup returns a setting's value and whether it was set; os.LookupEnv fits.
type Lookup func(key string) (string, bool)

// Common holds the settings every program shares.
type Common struct {
	LogLevel slog.Level
}

// Server configures the user-facing server.
type Server struct {
	Common
	HTTPAddr string
	// BundleDir, when set, makes the server analyze the bundle files in this
	// directory at startup and serve the API from them (bundle mode).
	BundleDir string
	// Live is set in live mode, when SUIRO_REGISTRATIONS_DIR is; nil otherwise.
	Live *LiveMode
}

// LiveMode configures the server's live mode: it watches the collectors and
// analyzes what they read.
type LiveMode struct {
	RegistrationsDir   string        // path of the mounted registrations folder
	GitCollectorAddr   string        // host:port
	CloudCollectorAddr string        // host:port; "" = no cloud-collector
	ClusterProfileFile string        // path of the mounted cluster profile; "" = none
	MessageLimit       int           // bytes; must match the collectors'
	Heartbeat          time.Duration // must match the collectors'
	StaleAfter         time.Duration // age past which an aws or cluster read is stale
	AnalysisTimeout    time.Duration
	AnalysisLimits     model.Limits
	ParallelAnalyses   int
	// DatabaseURL is the PostgreSQL connection string (URL or key=value) with
	// its password; never logged. "" keeps results in memory.
	DatabaseURL string
	// MapRetention and EventRetention are how long results are kept (see
	// postgres.Retention).
	MapRetention   time.Duration
	EventRetention time.Duration
}

// GitCollector configures the service that reads repositories.
type GitCollector struct {
	Common
	Limits
	GRPCAddr         string
	RendererAddr     string
	GitHubAppID      string // client ID or numeric app ID
	GitHubAppKeyFile string // path of the mounted PEM key; the key never passes through the environment
	GitHubAPIURL     string // "" = https://api.github.com
	GitHubHost       string // "" = github.com
	FileLimit        int64  // bytes
	ArchiveLimit     int64  // bytes
	// ReadTimeout is under 5m: a cached token is reused only while more than 5m are left.
	ReadTimeout  time.Duration
	PollInterval time.Duration
	Heartbeat    time.Duration
	ReadWorkers  int
}

// Renderer configures the service that renders Helm, Kustomize and plain YAML.
type Renderer struct {
	Common
	Limits
	GRPCAddr string
	// RenderTimeout bounds one render job.
	RenderTimeout time.Duration
	// RenderMemory is the memory one render job may use, in bytes.
	RenderMemory int64
	// RenderWorkers is how many render jobs run at once.
	RenderWorkers int
	// ExpectationsLimit is the most entries one expectations file may hold.
	ExpectationsLimit int
}

// Limits are the size limits shared by the programs that pass snapshots.
type Limits struct {
	// ObjectLimit is the most objects one snapshot may hold.
	ObjectLimit int
	// MessageLimit is the largest message, in bytes, on a link between programs.
	MessageLimit int
}

// LoadLimits reads the shared size limits.
func LoadLimits(env Lookup) (Limits, error) {
	objects, err := getInt(env, "SUIRO_SNAPSHOT_OBJECT_LIMIT", defaultObjectLimit, 1, math.MaxInt)
	if err != nil {
		return Limits{}, err
	}
	message, err := getInt(env, "SUIRO_MESSAGE_LIMIT_MIB", defaultMessageMiB, 1, math.MaxInt>>20)
	if err != nil {
		return Limits{}, err
	}
	return Limits{ObjectLimit: objects, MessageLimit: message << 20}, nil
}

// CloudCollector configures the service that reads the AWS network and the
// cluster.
type CloudCollector struct {
	Common
	Limits
	GRPCAddr     string
	AWSRolesFile string // path of the mounted role map; "" = no roles
	ReadTimeout  time.Duration
	PollInterval time.Duration
	Heartbeat    time.Duration
	ReadWorkers  int
}

// CLI configures the suiro CLI.
type CLI struct {
	// ServerURL is the server the server commands ask; --server replaces it.
	// LoadCLI does not check it, so a bad value stops only those commands.
	ServerURL string
}

const (
	defaultHTTPAddr  = ":8080"
	defaultGRPCAddr  = ":9090"
	defaultServerURL = "http://localhost:8080"

	defaultObjectLimit       = 10000
	defaultMessageMiB        = 64
	defaultRenderTimeout     = 30 * time.Second
	defaultRenderMemoryMiB   = 512
	minRenderMemoryMiB       = 64
	defaultRenderWorkers     = 2
	defaultExpectationsLimit = 200

	defaultGitFileMiB      = 5
	defaultGitArchiveMiB   = 512
	defaultGitReadTimeout  = 2 * time.Minute
	defaultGitPollInterval = 3 * time.Minute
	defaultHeartbeat       = time.Minute
	defaultGitReadWorkers  = 2

	defaultCloudReadTimeout  = 2 * time.Minute
	defaultCloudPollInterval = 5 * time.Minute
	defaultCloudReadWorkers  = 2

	defaultStaleAfter = time.Hour
	// minStaleAfter is twice the default cloud poll interval, so that one
	// late poll does not make a read stale.
	minStaleAfter = 10 * time.Minute

	defaultAnalysisTimeout = 60 * time.Second
	defaultEndpointLimit   = 1500
	// Past the rule limit every pair is cut off, while the other limits cut only
	// a part, so it is set high enough to be the last one an environment reaches.
	defaultRuleLimit       = 10000
	defaultPrefixLimit     = 64
	defaultPortRangeLimit  = 64
	defaultEvaluationLimit = 30000000

	defaultMapRetentionDays   = 60
	defaultEventRetentionDays = 400
	// maxRetentionDays, a hundred years, keeps the Duration from overflowing.
	maxRetentionDays = 36500

	defaultParallelAnalyses = 2
	// maxParallelAnalyses keeps a typo from loading every environment at once.
	maxParallelAnalyses = 16

	// These repeat the bounds the collectors enforce (collector.New,
	// gitcollector.NewReader), so a bad value is a config error with exit
	// status 2, not a start error.
	minPollInterval   = 30 * time.Second
	maxGitReadTimeout = 5 * time.Minute
	// minHeartbeat keeps a typo such as "1ms" from flooding the stream with
	// every source's status on every beat; the Service itself accepts any
	// value above zero.
	minHeartbeat = time.Second
)

// LoadCommon reads the settings shared by every program.
func LoadCommon(env Lookup) (Common, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(get(env, "SUIRO_LOG_LEVEL", "info"))); err != nil {
		return Common{}, fmt.Errorf("SUIRO_LOG_LEVEL: %w", err)
	}
	return Common{LogLevel: level}, nil
}

// LoadServer reads the server's settings. Exactly one mode key may be set;
// neither loads, and RunServer refuses it. The live-mode keys are read and
// checked only in live mode.
func LoadServer(env Lookup) (Server, error) {
	c, err := LoadCommon(env)
	if err != nil {
		return Server{}, err
	}
	out := Server{
		Common:    c,
		HTTPAddr:  get(env, "SUIRO_HTTP_ADDR", defaultHTTPAddr),
		BundleDir: get(env, "SUIRO_BUNDLE_DIR", ""),
	}
	registrations := get(env, "SUIRO_REGISTRATIONS_DIR", "")
	if registrations == "" {
		return out, nil
	}
	if out.BundleDir != "" {
		return Server{}, errors.New("SUIRO_BUNDLE_DIR and SUIRO_REGISTRATIONS_DIR: set one, not both")
	}
	if out.Live, err = loadLiveMode(env, registrations); err != nil {
		return Server{}, err
	}
	return out, nil
}

// loadLiveMode reads the live-mode keys; registrations is the folder already read.
func loadLiveMode(env Lookup, registrations string) (*LiveMode, error) {
	live := &LiveMode{
		RegistrationsDir:   registrations,
		CloudCollectorAddr: get(env, "SUIRO_CLOUD_COLLECTOR_ADDR", ""),
		ClusterProfileFile: get(env, "SUIRO_CLUSTER_PROFILE_FILE", ""),
		DatabaseURL:        get(env, "SUIRO_DATABASE_URL", ""),
	}
	var err error
	if live.StaleAfter, err = getDurationAtLeast(env, "SUIRO_READ_STALE_AFTER", defaultStaleAfter, minStaleAfter); err != nil {
		return nil, err
	}
	if live.GitCollectorAddr, err = getRequired(env, "SUIRO_GIT_COLLECTOR_ADDR"); err != nil {
		return nil, err
	}
	limits, err := LoadLimits(env)
	if err != nil {
		return nil, err
	}
	live.MessageLimit = limits.MessageLimit
	if live.Heartbeat, err = getDurationAtLeast(env, "SUIRO_COLLECTOR_HEARTBEAT", defaultHeartbeat, minHeartbeat); err != nil {
		return nil, err
	}
	if live.AnalysisTimeout, err = getDuration(env, "SUIRO_ANALYSIS_TIMEOUT", defaultAnalysisTimeout); err != nil {
		return nil, err
	}
	if live.ParallelAnalyses, err = getInt(env, "SUIRO_PARALLEL_ANALYSES", defaultParallelAnalyses, 1, maxParallelAnalyses); err != nil {
		return nil, err
	}
	if live.MapRetention, err = getDays(env, "SUIRO_MAP_RETENTION_DAYS", defaultMapRetentionDays); err != nil {
		return nil, err
	}
	if live.EventRetention, err = getDays(env, "SUIRO_EVENT_RETENTION_DAYS", defaultEventRetentionDays); err != nil {
		return nil, err
	}
	for _, l := range []struct {
		key      string
		fallback int
		into     *int
	}{
		{"SUIRO_ANALYSIS_ENDPOINT_LIMIT", defaultEndpointLimit, &live.AnalysisLimits.Endpoints},
		{"SUIRO_ANALYSIS_RULE_LIMIT", defaultRuleLimit, &live.AnalysisLimits.Rules},
		{"SUIRO_ANALYSIS_PREFIXES_PER_ENDPOINT_LIMIT", defaultPrefixLimit, &live.AnalysisLimits.PrefixesPerEndpoint},
		{"SUIRO_ANALYSIS_PORT_RANGES_PER_PAIR_LIMIT", defaultPortRangeLimit, &live.AnalysisLimits.PortRangesPerPair},
		{"SUIRO_ANALYSIS_EVALUATION_LIMIT", defaultEvaluationLimit, &live.AnalysisLimits.Evaluations},
	} {
		if *l.into, err = getInt(env, l.key, l.fallback, 1, math.MaxInt); err != nil {
			return nil, err
		}
	}
	return live, nil
}

// LoadGitCollector reads git-collector's settings. The renderer address and
// the GitHub App's ID and key file are required: no default can name them.
func LoadGitCollector(env Lookup) (GitCollector, error) {
	c, err := LoadCommon(env)
	if err != nil {
		return GitCollector{}, err
	}
	out := GitCollector{
		Common:       c,
		GRPCAddr:     get(env, "SUIRO_GRPC_ADDR", defaultGRPCAddr),
		GitHubAPIURL: get(env, "SUIRO_GITHUB_API_URL", ""),
		GitHubHost:   get(env, "SUIRO_GITHUB_HOST", ""),
	}
	if out.RendererAddr, err = getRequired(env, "SUIRO_RENDERER_ADDR"); err != nil {
		return GitCollector{}, err
	}
	if out.GitHubAppID, err = getRequired(env, "SUIRO_GITHUB_APP_ID"); err != nil {
		return GitCollector{}, err
	}
	if out.GitHubAppKeyFile, err = getRequired(env, "SUIRO_GITHUB_APP_KEY_FILE"); err != nil {
		return GitCollector{}, err
	}
	if out.Limits, err = LoadLimits(env); err != nil {
		return GitCollector{}, err
	}
	fileMiB, err := getInt(env, "SUIRO_GIT_FILE_LIMIT_MIB", defaultGitFileMiB, 1, math.MaxInt>>20)
	if err != nil {
		return GitCollector{}, err
	}
	archiveMiB, err := getInt(env, "SUIRO_GIT_ARCHIVE_LIMIT_MIB", defaultGitArchiveMiB, 1, math.MaxInt>>20)
	if err != nil {
		return GitCollector{}, err
	}
	out.FileLimit, out.ArchiveLimit = int64(fileMiB)<<20, int64(archiveMiB)<<20
	if out.ReadTimeout, err = getDuration(env, "SUIRO_GIT_READ_TIMEOUT", defaultGitReadTimeout); err != nil {
		return GitCollector{}, err
	}
	if out.ReadTimeout >= maxGitReadTimeout {
		return GitCollector{}, fmt.Errorf("SUIRO_GIT_READ_TIMEOUT: %s is not under %s", out.ReadTimeout, maxGitReadTimeout)
	}
	if out.PollInterval, err = getDurationAtLeast(env, "SUIRO_GIT_POLL_INTERVAL", defaultGitPollInterval, minPollInterval); err != nil {
		return GitCollector{}, err
	}
	if out.Heartbeat, err = getDurationAtLeast(env, "SUIRO_COLLECTOR_HEARTBEAT", defaultHeartbeat, minHeartbeat); err != nil {
		return GitCollector{}, err
	}
	if out.ReadWorkers, err = getInt(env, "SUIRO_GIT_READ_WORKERS", defaultGitReadWorkers, 1, math.MaxInt); err != nil {
		return GitCollector{}, err
	}
	return out, nil
}

// LoadRenderer reads the renderer's settings.
func LoadRenderer(env Lookup) (Renderer, error) {
	c, err := LoadCommon(env)
	if err != nil {
		return Renderer{}, err
	}
	limits, err := LoadLimits(env)
	if err != nil {
		return Renderer{}, err
	}
	timeout, err := getDuration(env, "SUIRO_RENDER_TIMEOUT", defaultRenderTimeout)
	if err != nil {
		return Renderer{}, err
	}
	memory, err := getInt(env, "SUIRO_RENDER_MEMORY_MIB", defaultRenderMemoryMiB, minRenderMemoryMiB, math.MaxInt>>20)
	if err != nil {
		return Renderer{}, err
	}
	workers, err := getInt(env, "SUIRO_RENDER_WORKERS", defaultRenderWorkers, 1, math.MaxInt)
	if err != nil {
		return Renderer{}, err
	}
	entries, err := getInt(env, "SUIRO_EXPECTATIONS_LIMIT", defaultExpectationsLimit, 1, math.MaxInt)
	if err != nil {
		return Renderer{}, err
	}
	return Renderer{
		Common:            c,
		Limits:            limits,
		GRPCAddr:          get(env, "SUIRO_GRPC_ADDR", defaultGRPCAddr),
		RenderTimeout:     timeout,
		RenderMemory:      int64(memory) << 20,
		RenderWorkers:     workers,
		ExpectationsLimit: entries,
	}, nil
}

// LoadCloudCollector reads cloud-collector's settings.
func LoadCloudCollector(env Lookup) (CloudCollector, error) {
	c, err := LoadCommon(env)
	if err != nil {
		return CloudCollector{}, err
	}
	out := CloudCollector{
		Common:       c,
		GRPCAddr:     get(env, "SUIRO_GRPC_ADDR", defaultGRPCAddr),
		AWSRolesFile: get(env, "SUIRO_AWS_ROLES_FILE", ""),
	}
	if out.Limits, err = LoadLimits(env); err != nil {
		return CloudCollector{}, err
	}
	if out.ReadTimeout, err = getDuration(env, "SUIRO_CLOUD_READ_TIMEOUT", defaultCloudReadTimeout); err != nil {
		return CloudCollector{}, err
	}
	if out.PollInterval, err = getDurationAtLeast(env, "SUIRO_CLOUD_POLL_INTERVAL", defaultCloudPollInterval, minPollInterval); err != nil {
		return CloudCollector{}, err
	}
	if out.Heartbeat, err = getDurationAtLeast(env, "SUIRO_COLLECTOR_HEARTBEAT", defaultHeartbeat, minHeartbeat); err != nil {
		return CloudCollector{}, err
	}
	if out.ReadWorkers, err = getInt(env, "SUIRO_CLOUD_READ_WORKERS", defaultCloudReadWorkers, 1, math.MaxInt); err != nil {
		return CloudCollector{}, err
	}
	return out, nil
}

// LoadCLI reads the suiro CLI's settings.
func LoadCLI(env Lookup) CLI {
	return CLI{ServerURL: get(env, "SUIRO_SERVER_URL", defaultServerURL)}
}

// get treats a blank value like an unset one, so an empty line in .env falls
// back to the default instead of becoming an empty address.
func get(env Lookup, key, fallback string) string {
	if v, ok := env(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

// getInt reads a whole number between lowest and highest.
func getInt(env Lookup, key string, fallback, lowest, highest int) (int, error) {
	n, err := strconv.Atoi(get(env, key, strconv.Itoa(fallback)))
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if n < lowest || n > highest {
		return 0, fmt.Errorf("%s: %d is not between %d and %d", key, n, lowest, highest)
	}
	return n, nil
}

// getDays reads a retention period in whole days; 0 keeps for good.
func getDays(env Lookup, key string, fallback int) (time.Duration, error) {
	days, err := getInt(env, key, fallback, 0, maxRetentionDays)
	return time.Duration(days) * 24 * time.Hour, err
}

// getDuration reads a duration above zero, such as "30s".
func getDuration(env Lookup, key string, fallback time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(get(env, key, fallback.String()))
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s: %s is not above zero", key, d)
	}
	return d, nil
}

// getRequired reads a setting that has no default; blank counts as unset.
func getRequired(env Lookup, key string) (string, error) {
	v := get(env, key, "")
	if v == "" {
		return "", fmt.Errorf("%s: not set", key)
	}
	return v, nil
}

// getDurationAtLeast reads a duration of at least lowest.
func getDurationAtLeast(env Lookup, key string, fallback, lowest time.Duration) (time.Duration, error) {
	d, err := getDuration(env, key, fallback)
	if err != nil {
		return 0, err
	}
	if d < lowest {
		return 0, fmt.Errorf("%s: %s is under the minimum %s", key, d, lowest)
	}
	return d, nil
}
