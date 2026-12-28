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

// ErrUnknownEnvironment is wrapped when a named environment is not in force.
var ErrUnknownEnvironment = errors.New("inputs: environment not declared")

// Registrations is the records in force of a registrations folder. It is
// immutable.
type Registrations struct {
	names        []string // the environments in force, sorted
	environments map[string]environment
}

// environment is what one declared environment yields, derived once.
type environment struct {
	sources  []model.Source  // sorted by ID, without KeptTagKeys
	problems []model.Problem // sorted by Subject
	profile  *model.ClusterProfile
}

func applicationID(a model.ApplicationSpec) model.SourceID {
	return model.ApplicationSourceID(a.Environment, a.Team, a.Name)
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
	profiles := make(map[string]*model.ClusterProfile, len(envs))
	for _, e := range envs {
		profiles[e.Name] = e.Profile
		r.names = append(r.names, e.Name)
		sources[e.Name] = append(sources[e.Name], environmentSources(e)...)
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
		r.environments[name] = environment{sources: list, problems: problems, profile: profiles[name]}
	}
	return r, nil
}

// environmentSources returns the aws and cluster sources e sets, in that
// order.
func environmentSources(e model.EnvironmentSpec) []model.Source {
	var out []model.Source
	if e.AWS != nil {
		out = append(out, model.Source{ID: awsID(e.Name), Kind: model.SourceAWS, Environment: e.Name, AWS: e.AWS})
	}
	if e.Cluster != nil {
		out = append(out, model.Source{
			ID: clusterID(e.Name), Kind: model.SourceCluster, Environment: e.Name, Cluster: e.Cluster,
		})
	}
	return out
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

// Profile returns the profile environment is judged with: its registration's
// own and true, else global and false, also when it is not declared. The two
// are never merged. The result shares memory with r or global; do not change
// it.
func (r *Registrations) Profile(environment string, global model.ClusterProfile) (p model.ClusterProfile, own bool) {
	if e := r.environments[environment]; e.profile != nil {
		return *e.profile, true
	}
	return global, false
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
	return e.sourcesWith(profile), nil
}

// sourcesWith returns the caller's own copy of e's sources, with the aws
// source keeping profile's tag keys.
func (e environment) sourcesWith(profile model.ClusterProfile) []model.Source {
	out := make([]model.Source, len(e.sources))
	for i, src := range e.sources {
		out[i] = cloneSource(src)
		if src.Kind == model.SourceAWS {
			out[i].KeptTagKeys = sortedSet(profile.KeptTagKeys)
		}
	}
	return out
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
