package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"

	"github.com/Soo-de/suiro/internal/cloudcollector"
	"github.com/Soo-de/suiro/internal/clusterread"
	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/gitcollector"
	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/render"
	"github.com/Soo-de/suiro/internal/rpc"
)

// RunServer runs the user-facing server: HTTP/JSON API, embedded UI, analysis.
// In bundle mode it listens only after every bundle is analyzed; in live mode
// once the registrations folder is loaded, and it runs the inputs Service beside
// the HTTP API. It returns ErrServerMode unless exactly one mode is set,
// errors before listening when a mode cannot be built, and returns nil once
// ctx is done.
func RunServer(ctx context.Context, cfg config.Server, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "http_addr", cfg.HTTPAddr)
	if (cfg.BundleDir != "") == (cfg.Live != nil) {
		return ErrServerMode
	}
	var err error
	if cfg.Live != nil {
		err = runLiveServer(ctx, cfg, log)
	} else {
		err = runBundleServer(ctx, cfg, log)
	}
	// A start that ctx interrupted is not a failure.
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func runBundleServer(ctx context.Context, cfg config.Server, log *slog.Logger) error {
	h, err := bundleHandler(ctx, os.DirFS(cfg.BundleDir), log)
	if err != nil {
		return fmt.Errorf("bundle dir %q: %w", cfg.BundleDir, err)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return err
	}
	// Bundle mode has no database to wait for.
	return serve(ctx, ln, withHealth(serverHandler(ctx, h, log), nil, log), log)
}

func runLiveServer(ctx context.Context, cfg config.Server, log *slog.Logger) error {
	git, err := rpc.NewCollectorClient(cfg.Live.GitCollectorAddr, cfg.Live.MessageLimit)
	if err != nil {
		return fmt.Errorf("git collector client: %w", err)
	}
	defer git.Close() //nolint:errcheck // nothing to do about a failed close at exit
	return serveLive(ctx, cfg, git, nil, log)
}

// RunGitCollector runs the service that reads repositories for the server. It
// serves rpc.Collector over gRPC on cfg.GRPCAddr and returns nil once ctx is
// done and serving has stopped. It errors before listening when the GitHub
// App key, the clients or the service cannot be built; an error names the
// step, never the key.
func RunGitCollector(ctx context.Context, cfg config.GitCollector, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	signer, err := githubapp.NewFileSigner(cfg.GitHubAppKeyFile)
	if err != nil {
		return fmt.Errorf("github app key: %w", err)
	}
	tokens, err := githubapp.NewClient(githubapp.Config{
		AppID:  cfg.GitHubAppID,
		Signer: signer,
		APIURL: cfg.GitHubAPIURL,
		Host:   cfg.GitHubHost,
	})
	if err != nil {
		return fmt.Errorf("github app: %w", err)
	}
	renderer, err := rpc.NewRendererClient(cfg.RendererAddr, cfg.MessageLimit)
	if err != nil {
		return fmt.Errorf("renderer client: %w", err)
	}
	defer renderer.Close() //nolint:errcheck // nothing to do about a failed close at exit
	reader, err := gitcollector.NewReader(gitcollector.ReaderConfig{
		Tokens:       tokens,
		Renderer:     renderer,
		APIURL:       cfg.GitHubAPIURL,
		MessageLimit: cfg.MessageLimit,
		ObjectLimit:  cfg.ObjectLimit,
		FileLimit:    cfg.FileLimit,
		ArchiveLimit: cfg.ArchiveLimit,
		ReadTimeout:  cfg.ReadTimeout,
	})
	if err != nil {
		return fmt.Errorf("git reader: %w", err)
	}
	svc, err := gitcollector.NewService(gitcollector.ServiceConfig{
		Reader:       reader,
		PollInterval: cfg.PollInterval,
		Heartbeat:    cfg.Heartbeat,
		Workers:      cfg.ReadWorkers,
	})
	if err != nil {
		return fmt.Errorf("git collector service: %w", err)
	}
	// Runs before the renderer client closes, so no read outlives it.
	defer svc.Close()
	srv, err := newGitCollectorServer(svc, cfg.MessageLimit)
	if err != nil {
		return err
	}
	return serveCollector(ctx, cfg.GRPCAddr, srv, svc.Close, log)
}

// RunRenderer runs the service that renders untrusted manifests in isolation.
// It serves rpc.Renderer over gRPC on cfg.GRPCAddr and returns nil once ctx is
// done and serving has stopped. It errors before listening when the render
// service cannot be built.
func RunRenderer(ctx context.Context, cfg config.Renderer, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	svc, err := render.New(render.Options{
		Timeout:           cfg.RenderTimeout,
		MemoryLimit:       cfg.RenderMemory,
		Workers:           cfg.RenderWorkers,
		ObjectLimit:       cfg.ObjectLimit,
		MessageLimit:      cfg.MessageLimit,
		ExpectationsLimit: cfg.ExpectationsLimit,
		Logger:            log,
	})
	if err != nil {
		return fmt.Errorf("render service: %w", err)
	}
	srv, err := newRendererServer(svc, cfg)
	if err != nil {
		return err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		return err
	}
	return serveGRPC(ctx, ln, srv, shutdownTimeout, log)
}

// RunCloudCollector runs the service that reads the AWS network and the
// cluster for the server. It serves rpc.Collector over gRPC on cfg.GRPCAddr
// and returns nil once ctx is done and serving has stopped. Outside a cluster
// it serves anyway, and only cluster sources fail to read. It errors before
// listening when the roles file, the AWS configuration, the cluster client or
// the service cannot be built; an error never holds a role ARN.
func RunCloudCollector(ctx context.Context, cfg config.CloudCollector, log *slog.Logger) error {
	log.InfoContext(ctx, "starting", "grpc_addr", cfg.GRPCAddr)
	awsReaders, err := newAWSReaders(ctx, cfg)
	if err != nil {
		return err
	}
	// cluster stays a nil interface outside a cluster.
	var cluster cloudcollector.ClusterReader
	switch r, err := clusterread.InCluster(cfg.ReadTimeout); {
	case errors.Is(err, clusterread.ErrNotInCluster):
		log.WarnContext(ctx, "not running in a Kubernetes cluster; cluster sources cannot be read")
	case err != nil:
		return fmt.Errorf("cluster reader: %w", err)
	default:
		cluster = r
	}
	reader, err := cloudcollector.NewReader(cloudcollector.ReaderConfig{
		AWS:     awsReaders,
		Cluster: cluster,
		Limits:  collector.Limits{Objects: cfg.ObjectLimit, Message: cfg.MessageLimit},
	})
	if err != nil {
		return fmt.Errorf("cloud reader: %w", err)
	}
	svc, err := cloudcollector.NewService(cloudcollector.ServiceConfig{
		Reader:       reader,
		PollInterval: cfg.PollInterval,
		Heartbeat:    cfg.Heartbeat,
		Workers:      cfg.ReadWorkers,
	})
	if err != nil {
		return fmt.Errorf("cloud collector service: %w", err)
	}
	defer svc.Close()
	srv, err := rpc.NewCollectorServer(svc, collectorErrors, cfg.MessageLimit)
	if err != nil {
		return err
	}
	return serveCollector(ctx, cfg.GRPCAddr, srv, svc.Close, log)
}

// newAWSReaders reads the roles file and the platform's AWS configuration.
func newAWSReaders(ctx context.Context, cfg config.CloudCollector) (*cloudcollector.AWSReaders, error) {
	var roles map[string]string
	if file := cfg.AWSRolesFile; file != "" {
		data, err := os.ReadFile(file) //nolint:gosec // the operator names the file to read
		if err == nil {
			roles, err = cloudcollector.ParseRoles(data)
		}
		if err != nil {
			return nil, fmt.Errorf("aws roles file %q: %w", file, err)
		}
	}
	// The SDK's error can quote a configuration value, such as a role ARN.
	sdk, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, errors.New("aws configuration: the SDK cannot load it (check the AWS_ variables and shared files)")
	}
	readers, err := cloudcollector.NewAWSReaders(sdk, roles, cfg.ReadTimeout)
	if err != nil {
		return nil, fmt.Errorf("aws readers: %w", err)
	}
	return readers, nil
}
