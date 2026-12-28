package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/gitcollector"
	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/render"
)

// The limits of local mode's folder read: the programs' defaults.
const (
	localRenderTimeout     = 30 * time.Second
	localRenderMemory      = 512 << 20
	localRenderWorkers     = 2
	localObjectLimit       = 10000
	localMessageLimit      = 64 << 20
	localExpectationsLimit = 200
	localFileLimit         = 5 << 20
	localArchiveLimit      = 512 << 20
	localFileMax           = 1 << 20 // a profile file
)

// loadProfile reads the --profile file and picks the table's "local mode"
// row; the profile is nil without one.
func loadProfile(file string) (*model.ClusterProfile, string, error) {
	if file == "" {
		return nil, localNote, nil
	}
	data, err := readLocalFile(file)
	if err != nil {
		return nil, "", err
	}
	p, err := inputs.LoadProfile(data)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", file, err)
	}
	return &p, localProfileNote, nil
}

// loadFolder builds the baseline Bundle of one environment of the
// registrations folder, with its applications rendered from the working tree,
// under its registration's profile, else under profile (none when nil); own
// says the registration's was used. On stderr it says that profile is not used
// and which of the environment's sources it leaves out. It errors unless every
// file of the registrations folder loads and is in force.
func loadFolder(ctx context.Context, flags analyzeFlags, profile *model.ClusterProfile, stderr io.Writer) (b model.Bundle, own bool, err error) {
	regs, files, err := inputs.LoadRegistrationsFolder(os.DirFS(flags.registrations))
	if err != nil {
		return model.Bundle{}, false, fmt.Errorf("%s: %w", flags.registrations, err)
	}
	var lines []string
	for _, f := range files {
		switch {
		case f.Refused != "":
			lines = append(lines, f.Path+": refused: "+f.Refused)
		case f.LeftOut != "":
			lines = append(lines, f.Path+": left out: "+f.LeftOut)
		}
	}
	if len(lines) > 0 {
		return model.Bundle{}, false, fmt.Errorf("%s: %s", flags.registrations, strings.Join(lines, "; "))
	}
	environment, err := pickEnvironment(regs, flags.environment)
	if err != nil {
		return model.Bundle{}, false, err
	}
	var global model.ClusterProfile
	if profile != nil {
		global = *profile
	}
	assumed, own := regs.Profile(environment, global)
	sources, err := regs.Sources(environment, assumed)
	if err != nil {
		return model.Bundle{}, false, err
	}
	if own && profile != nil {
		// A lost notice does not change the result.
		_, _ = fmt.Fprintf(stderr, "suiro: --profile is not used: environment %q carries its own cluster profile\n", environment)
	}
	applications, others := splitSources(sources)
	if err := checkOneRepository(environment, applications); err != nil {
		return model.Bundle{}, false, err
	}
	if len(others) > 0 {
		// A lost notice does not change the result.
		_, _ = fmt.Fprintln(stderr, "suiro: local mode does not read", strings.Join(others, ", "))
	}
	snapshots, err := readFolder(ctx, flags.dir, applications)
	if err != nil {
		return model.Bundle{}, false, err
	}
	b, err = inputs.Assemble(inputs.BundleInput{
		Kind:        model.AnalysisBaseline,
		Environment: environment,
		Sources:     applications,
		Snapshots:   snapshots,
		Problems:    regs.Problems(environment),
		Profile:     assumed,
	}, localLimits)
	return b, own, err
}

// readLocalFile reads at most one byte past localFileMax, enough for the
// loader to refuse a file over it.
func readLocalFile(file string) ([]byte, error) {
	f, err := os.Open(file) //nolint:gosec // the user names the file to read
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, localFileMax+1))
}

// pickEnvironment is the named environment, or the only declared one when
// none is named.
func pickEnvironment(regs *inputs.Registrations, named string) (string, error) {
	if named != "" {
		return named, nil
	}
	declared := regs.Environments()
	if len(declared) != 1 {
		return "", fmt.Errorf("--environment is required: the folder declares %d environments (%s)",
			len(declared), strings.Join(declared, ", "))
	}
	return declared[0], nil
}

// splitSources separates the git sources, which a folder holds, from the IDs
// of the rest.
func splitSources(sources []model.Source) (applications []model.Source, others []string) {
	for _, s := range sources {
		if s.Kind == model.SourceGit {
			applications = append(applications, s)
		} else {
			others = append(others, string(s.ID))
		}
	}
	return applications, others
}

// checkOneRepository requires applications, all on one repository: the folder
// stands for exactly one.
func checkOneRepository(environment string, applications []model.Source) error {
	if len(applications) == 0 {
		return fmt.Errorf("environment %q has no applications", environment)
	}
	repositories := map[string]bool{}
	for _, s := range applications {
		repo, err := githubapp.ParseRepoURL(s.Git.RepoURL)
		if err != nil {
			return fmt.Errorf("source %q: %w", s.ID, err)
		}
		repositories[repo.URL()] = true
	}
	if len(repositories) > 1 {
		return fmt.Errorf("applications of environment %q are on %d repositories; local mode reads one folder",
			environment, len(repositories))
	}
	return nil
}

// readFolder renders each source from dir, one after another in the order
// given, with the renderer in process.
func readFolder(ctx context.Context, dir string, sources []model.Source) ([]model.Snapshot, error) {
	renderer, err := render.New(render.Options{
		Timeout:           localRenderTimeout,
		MemoryLimit:       localRenderMemory,
		Workers:           localRenderWorkers,
		ObjectLimit:       localObjectLimit,
		MessageLimit:      localMessageLimit,
		ExpectationsLimit: localExpectationsLimit,
	})
	if err != nil {
		return nil, err
	}
	folder, err := gitcollector.OpenFolder(dir, gitcollector.FolderConfig{
		Renderer:     renderer,
		MessageLimit: localMessageLimit,
		ObjectLimit:  localObjectLimit,
		FileLimit:    localFileLimit,
		ArchiveLimit: localArchiveLimit,
	})
	if err != nil {
		return nil, err
	}
	snapshots := make([]model.Snapshot, 0, len(sources))
	for _, src := range sources {
		s, err := folder.Read(ctx, src)
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", src.ID, err)
		}
		snapshots = append(snapshots, s)
	}
	return snapshots, nil
}
