package inputs

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
)

var (
	// ErrInvalidRegistrations is wrapped by every error of LoadRegistrations.
	ErrInvalidRegistrations = errors.New("inputs: invalid registrations file")
	// ErrUnknownEnvironment is wrapped when a named environment is not declared.
	ErrUnknownEnvironment = errors.New("inputs: environment not declared")
)

// Registrations is a valid registrations file. It is immutable.
type Registrations struct {
	names        []string // the declared environments, sorted
	environments map[string]environment
}

// environment is what one declared environment yields, derived once.
type environment struct {
	sources  []model.Source  // sorted by ID, without KeptTagKeys
	problems []model.Problem // sorted by Subject
}

// LoadRegistrations reads and validates a registrations file (see
// model.RegistrationsFile). A file is taken whole or not at all: the error
// wraps ErrInvalidRegistrations and names every broken rule in file order.
func LoadRegistrations(data []byte) (*Registrations, error) {
	var f model.RegistrationsFile
	if err := decodeYAML(data, &f); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRegistrations, err)
	}
	if broken := validateRegistrations(f); len(broken) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrInvalidRegistrations, strings.Join(broken, "; "))
	}
	r, err := derive(f.Environments, f.Applications)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRegistrations, err)
	}
	return r, nil
}

// registrationCheck collects the broken rules of one file and what later
// items are checked against.
type registrationCheck struct {
	broken       []string
	environments map[string]bool
	clusterEnv   string
	// ids maps every source ID taken so far to what takes it.
	ids map[model.SourceID]string
}

// validateRegistrations returns the rules f breaks. Cost O(n) in the
// environments, applications and value files.
func validateRegistrations(f model.RegistrationsFile) []string {
	c := &registrationCheck{
		environments: make(map[string]bool, len(f.Environments)),
		ids:          make(map[model.SourceID]string, len(f.Applications)),
	}
	if f.APIVersion != model.FileAPIVersion {
		c.add("apiVersion %q is not %q", f.APIVersion, model.FileAPIVersion)
	}
	if f.Kind != model.RegistrationsFileKind {
		c.add("kind %q is not %q", f.Kind, model.RegistrationsFileKind)
	}
	for i, e := range f.Environments {
		c.environment(fmt.Sprintf("environments[%d] (%s)", i, e.Name), e)
	}
	for i, a := range f.Applications {
		c.application(fmt.Sprintf("applications[%d] (%s/%s)", i, a.Team, a.Name), a)
	}
	return c.broken
}

func (c *registrationCheck) add(format string, args ...any) {
	c.broken = append(c.broken, fmt.Sprintf(format, args...))
}

func (c *registrationCheck) environment(at string, e model.EnvironmentSpec) {
	c.name(at, "name", e.Name)
	if c.environments[e.Name] {
		c.add("%s: environment name is used twice", at)
		return
	}
	c.environments[e.Name] = true
	if e.AWS != nil {
		c.ids[awsID(e.Name)] = "the aws source of environment " + e.Name
	}
	if e.Cluster != nil {
		if c.clusterEnv != "" {
			c.add("%s: cluster is already set on environment %q", at, c.clusterEnv)
		}
		c.clusterEnv = e.Name
		c.ids[clusterID(e.Name)] = "the cluster source of environment " + e.Name
	}
}

// name checks a value that becomes a part of source IDs.
func (c *registrationCheck) name(at, field, value string) {
	switch {
	case value == "":
		c.add("%s: %s is missing", at, field)
	case strings.Contains(value, "/"):
		c.add("%s: %s %q holds a \"/\"", at, field, value)
	}
}

func (c *registrationCheck) application(at string, a model.ApplicationSpec) {
	c.name(at, "team", a.Team)
	c.name(at, "name", a.Name)
	if a.Environment == "" || !c.environments[a.Environment] {
		c.add("%s: environment %q is not declared", at, a.Environment)
	}
	if a.Team != "" && a.Name != "" {
		id := applicationID(a)
		if by, taken := c.ids[id]; taken {
			c.add("%s: source ID %q is already used by %s", at, id, by)
		} else {
			c.ids[id] = at
		}
	}
	c.source(at, a.Source)
	if a.Destination.Namespace == "" {
		c.add("%s: destination.namespace is missing", at)
	}
}

func (c *registrationCheck) source(at string, s model.ApplicationSource) {
	if s.RepoURL == "" {
		c.add("%s: repoURL is missing", at)
	} else if _, err := githubapp.ParseRepoURL(s.RepoURL); err != nil {
		c.add("%s: repoURL: %v", at, err)
	}
	c.path(at, "path", s.Path)
	if s.TargetRevision == "" {
		c.add("%s: targetRevision is missing", at)
	}
	switch s.Render {
	case "":
		c.add("%s: render is missing", at)
	case model.RenderPlain, model.RenderKustomize, model.RenderHelm:
	default:
		c.add("%s: render %q is not plain, kustomize or helm", at, s.Render)
	}
	if s.Helm == nil {
		return
	}
	if s.Render != model.RenderHelm {
		c.add("%s: helm is set but render is not helm", at)
	}
	for i, file := range s.Helm.ValueFiles {
		c.path(at, fmt.Sprintf("helm.valueFiles[%d]", i), file)
	}
}

// path checks that value stays inside the directory it is relative to.
func (c *registrationCheck) path(at, field, value string) {
	if strings.HasPrefix(value, "/") || strings.Contains(value, `\`) ||
		slices.Contains(strings.Split(value, "/"), "..") {
		c.add("%s: %s %q is not a relative path without \"..\"", at, field, value)
	}
}

func applicationID(a model.ApplicationSpec) model.SourceID {
	return model.SourceID(a.Team + "/" + a.Name)
}

func awsID(environment string) model.SourceID {
	return model.SourceID("aws/" + environment)
}

func clusterID(environment string) model.SourceID {
	return model.SourceID("cluster/" + environment)
}

// derive turns conflict-free records into the sources and warnings of each
// environment.
func derive(envs []model.EnvironmentSpec, apps []model.ApplicationSpec) (*Registrations, error) {
	r := &Registrations{environments: make(map[string]environment, len(envs))}
	sources := make(map[string][]model.Source, len(envs))
	for _, e := range envs {
		r.names = append(r.names, e.Name)
		if e.AWS != nil {
			sources[e.Name] = append(sources[e.Name], model.Source{
				ID: awsID(e.Name), Kind: model.SourceAWS, Environment: e.Name, AWS: e.AWS,
			})
		}
		if e.Cluster != nil {
			sources[e.Name] = append(sources[e.Name], model.Source{
				ID: clusterID(e.Name), Kind: model.SourceCluster, Environment: e.Name, Cluster: e.Cluster,
			})
		}
	}
	slices.Sort(r.names)
	for _, a := range apps {
		sources[a.Environment] = append(sources[a.Environment], applicationSource(a))
	}
	for _, name := range r.names {
		list := sources[name]
		slices.SortFunc(list, func(a, b model.Source) int { return cmp.Compare(a.ID, b.ID) })
		problems, err := overlaps(list)
		if err != nil {
			return nil, err
		}
		r.environments[name] = environment{sources: list, problems: problems}
	}
	return r, nil
}

func applicationSource(a model.ApplicationSpec) model.Source {
	return model.Source{
		ID:          applicationID(a),
		Kind:        model.SourceGit,
		Environment: a.Environment,
		Owner:       model.Owner{Team: a.Team, Application: a.Name},
		Git: &model.GitSource{
			RepoURL:        a.Source.RepoURL,
			Path:           path.Clean(a.Source.Path), // "" becomes "."
			TargetRevision: a.Source.TargetRevision,
			Render:         a.Source.Render,
			Helm:           a.Source.Helm,
			Namespace:      a.Destination.Namespace,
		},
	}
}

// overlaps returns the registration-overlap warnings of one environment's
// sources, which are sorted by ID: one per git source that shares its
// repository path or its namespace with another.
func overlaps(sources []model.Source) ([]model.Problem, error) {
	type location struct{ repo, path string }
	locations := make([]location, len(sources))
	byLocation := map[location][]string{}
	byNamespace := map[string][]string{}
	for i, src := range sources {
		if src.Git == nil {
			continue
		}
		repo, err := githubapp.ParseRepoURL(src.Git.RepoURL)
		if err != nil {
			return nil, err
		}
		locations[i] = location{repo: repo.URL(), path: src.Git.Path}
		byLocation[locations[i]] = append(byLocation[locations[i]], string(src.ID))
		byNamespace[src.Git.Namespace] = append(byNamespace[src.Git.Namespace], string(src.ID))
	}
	var problems []model.Problem
	for i, src := range sources {
		if src.Git == nil {
			continue
		}
		id := string(src.ID)
		var parts []string
		if others := without(byLocation[locations[i]], id); others != "" {
			parts = append(parts, "same repository path as "+others)
		}
		if others := without(byNamespace[src.Git.Namespace], id); others != "" {
			parts = append(parts, "same namespace as "+others)
		}
		if len(parts) > 0 {
			problems = append(problems, model.Problem{
				Reason:  model.ReasonRegistrationOverlap,
				Subject: id,
				Message: strings.Join(parts, "; "),
			})
		}
	}
	return problems, nil
}

// without lists the sorted ids other than id; "" when there are none.
func without(ids []string, id string) string {
	if len(ids) < 2 {
		return ""
	}
	i, _ := slices.BinarySearch(ids, id)
	return strings.Join(slices.Concat(ids[:i], ids[i+1:]), ", ")
}

// Environments returns the declared environments, sorted.
func (r *Registrations) Environments() []string {
	return slices.Clone(r.names)
}

// Sources returns the sources of environment, sorted by ID; the aws source
// carries profile's KeptTagKeys, sorted and without repeats. The result is
// the caller's own. It errors, wrapping ErrUnknownEnvironment, on an
// environment the file does not declare.
func (r *Registrations) Sources(environment string, profile model.ClusterProfile) ([]model.Source, error) {
	e, ok := r.environments[environment]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownEnvironment, environment)
	}
	out := make([]model.Source, len(e.sources))
	for i, src := range e.sources {
		out[i] = cloneSource(src)
		if src.Kind == model.SourceAWS {
			out[i].KeptTagKeys = sortedSet(profile.KeptTagKeys)
		}
	}
	return out, nil
}

// Problems returns the registration-overlap warnings of environment, sorted
// by Subject; nil when there are none or it is not declared.
func (r *Registrations) Problems(environment string) []model.Problem {
	return slices.Clone(r.environments[environment].problems)
}

// cloneSource copies src and everything it points to.
func cloneSource(src model.Source) model.Source {
	if src.Git != nil {
		git := *src.Git
		if git.Helm != nil {
			helm := *git.Helm
			helm.ValueFiles = slices.Clone(helm.ValueFiles)
			helm.Parameters = slices.Clone(helm.Parameters)
			git.Helm = &helm
		}
		src.Git = &git
	}
	if src.AWS != nil {
		aws := *src.AWS
		src.AWS = &aws
	}
	if src.Cluster != nil {
		cluster := *src.Cluster
		src.Cluster = &cluster
	}
	return src
}

// sortedSet is a sorted copy of list without repeats; nil when empty.
func sortedSet(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}
