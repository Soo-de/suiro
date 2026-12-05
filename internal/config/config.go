// Package config is the only place that reads the process environment. Each
// program loads its typed settings here and passes them down; no other package
// calls os.Getenv, so every setting is listed in this package and, without a
// value, in .env.example.
package config

import (
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"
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

// CloudCollector configures the service that reads the AWS network.
type CloudCollector struct {
	Common
	GRPCAddr string
}

const (
	defaultHTTPAddr = ":8080"
	defaultGRPCAddr = ":9090"

	defaultObjectLimit       = 10000
	defaultMessageMiB        = 64
	defaultRenderTimeout     = 30 * time.Second
	defaultRenderMemoryMiB   = 512
	minRenderMemoryMiB       = 64
	defaultRenderWorkers     = 2
	defaultExpectationsLimit = 200
)

// LoadCommon reads the settings shared by every program.
func LoadCommon(env Lookup) (Common, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(get(env, "SUIRO_LOG_LEVEL", "info"))); err != nil {
		return Common{}, fmt.Errorf("SUIRO_LOG_LEVEL: %w", err)
	}
	return Common{LogLevel: level}, nil
}

// LoadServer reads the server's settings.
func LoadServer(env Lookup) (Server, error) {
	c, err := LoadCommon(env)
	if err != nil {
		return Server{}, err
	}
	return Server{
		Common:    c,
		HTTPAddr:  get(env, "SUIRO_HTTP_ADDR", defaultHTTPAddr),
		BundleDir: get(env, "SUIRO_BUNDLE_DIR", ""),
	}, nil
}

// LoadGitCollector reads git-collector's settings.
func LoadGitCollector(env Lookup) (GitCollector, error) {
	c, err := LoadCommon(env)
	if err != nil {
		return GitCollector{}, err
	}
	return GitCollector{Common: c, GRPCAddr: get(env, "SUIRO_GRPC_ADDR", defaultGRPCAddr)}, nil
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
	return CloudCollector{Common: c, GRPCAddr: get(env, "SUIRO_GRPC_ADDR", defaultGRPCAddr)}, nil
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
