package inputs

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
)

// registration is the record of one valid registration file: exactly one of
// env and app is set.
type registration struct {
	env *model.EnvironmentSpec
	app *model.ApplicationSpec
}

// recordKey is what a registration is known by across files.
type recordKey struct {
	kind, name string
	cluster    bool // an environment with cluster set
}

func (g registration) key() recordKey {
	if g.env != nil {
		return recordKey{kind: model.EnvironmentFileKind, name: g.env.Name, cluster: g.env.Cluster != nil}
	}
	return recordKey{kind: model.ApplicationFileKind, name: string(applicationID(*g.app))}
}

// sources returns the sources the record adds: the aws and cluster sources
// of an environment, the git source of an application.
func (g registration) sources() []model.Source {
	if g.app != nil {
		return []model.Source{applicationSource(*g.app)}
	}
	var out []model.Source
	if g.env.AWS != nil {
		out = append(out, model.Source{
			ID: awsID(g.env.Name), Kind: model.SourceAWS, Environment: g.env.Name, AWS: g.env.AWS,
		})
	}
	if g.env.Cluster != nil {
		out = append(out, model.Source{
			ID: clusterID(g.env.Name), Kind: model.SourceCluster, Environment: g.env.Name, Cluster: g.env.Cluster,
		})
	}
	return out
}

// parseRegistration reads one registration file (see model.EnvironmentFile
// and model.ApplicationFile). The error names every broken rule, in field
// order, joined by "; ".
func parseRegistration(data []byte) (registration, error) {
	j, err := documentJSON(data)
	if err != nil {
		return registration{}, err
	}
	var header struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
	}
	if err := json.Unmarshal(j, &header); err != nil {
		return registration{}, err
	}
	var broken []string
	if header.APIVersion != model.FileAPIVersion {
		broken = append(broken, fmt.Sprintf("apiVersion %q is not %q", header.APIVersion, model.FileAPIVersion))
	}
	var g registration
	switch header.Kind {
	case model.EnvironmentFileKind:
		var f model.EnvironmentFile
		if err := decodeStrictJSON(j, &f); err != nil {
			return registration{}, joinBroken(append(broken, err.Error()))
		}
		g.env = &f.EnvironmentSpec
		broken = append(broken, checkEnvironment(f.EnvironmentSpec)...)
	case model.ApplicationFileKind:
		var f model.ApplicationFile
		if err := decodeStrictJSON(j, &f); err != nil {
			return registration{}, joinBroken(append(broken, err.Error()))
		}
		g.app = &f.ApplicationSpec
		broken = append(broken, checkApplication(f.ApplicationSpec)...)
	default:
		broken = append(broken, fmt.Sprintf("kind %q is not %q or %q",
			header.Kind, model.EnvironmentFileKind, model.ApplicationFileKind))
	}
	if len(broken) > 0 {
		return registration{}, joinBroken(broken)
	}
	return g, nil
}

func joinBroken(broken []string) error {
	return errors.New(strings.Join(broken, "; "))
}

func checkEnvironment(e model.EnvironmentSpec) []string {
	var c fieldCheck
	c.name("name", e.Name)
	return c.broken
}

func checkApplication(a model.ApplicationSpec) []string {
	var c fieldCheck
	c.name("name", a.Name)
	c.name("team", a.Team)
	if a.Team == "aws" || a.Team == "cluster" {
		c.add("team %q is reserved for environment sources", a.Team)
	}
	c.name("environment", a.Environment)
	s := a.Source
	if s.RepoURL == "" {
		c.add("repoURL is missing")
	} else if _, err := githubapp.ParseRepoURL(s.RepoURL); err != nil {
		c.add("repoURL: %v", err)
	}
	c.path("path", s.Path)
	if s.TargetRevision == "" {
		c.add("targetRevision is missing")
	}
	switch s.Render {
	case "":
		c.add("render is missing")
	case model.RenderPlain, model.RenderKustomize, model.RenderHelm:
	default:
		c.add("render %q is not plain, kustomize or helm", s.Render)
	}
	if s.Helm != nil {
		if s.Render != model.RenderHelm {
			c.add("helm is set but render is not helm")
		}
		for i, file := range s.Helm.ValueFiles {
			c.path(fmt.Sprintf("helm.valueFiles[%d]", i), file)
		}
	}
	if a.Destination.Namespace == "" {
		c.add("destination.namespace is missing")
	}
	return c.broken
}

// fieldCheck collects the broken rules of one record.
type fieldCheck struct{ broken []string }

func (c *fieldCheck) add(format string, args ...any) {
	c.broken = append(c.broken, fmt.Sprintf(format, args...))
}

// name checks a value that becomes a part of source IDs.
func (c *fieldCheck) name(field, value string) {
	switch {
	case value == "":
		c.add("%s is missing", field)
	case strings.Contains(value, "/"):
		c.add("%s %q holds a \"/\"", field, value)
	}
}

// path checks that value stays inside the directory it is relative to.
func (c *fieldCheck) path(field, value string) {
	if strings.HasPrefix(value, "/") || strings.Contains(value, `\`) ||
		slices.Contains(strings.Split(value, "/"), "..") {
		c.add("%s %q is not a relative path without \"..\"", field, value)
	}
}
