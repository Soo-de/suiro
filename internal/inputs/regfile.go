package inputs

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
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
	return environmentSources(*g.env)
}

// identity is what a valid record says it is.
func (g registration) identity() FileIdentity {
	if g.env != nil {
		return FileIdentity{Kind: model.EnvironmentFileKind, Name: g.env.Name, Environment: g.env.Name}
	}
	return FileIdentity{Kind: model.ApplicationFileKind, Name: g.app.Name, Team: g.app.Team, Environment: g.app.Environment}
}

// statedIdentity reads what j, a file that may break any rule, says it is. A
// field not given as text is "", and so is every field of anything but a
// mapping.
func statedIdentity(j []byte) FileIdentity {
	var fields map[string]jsontext.Value
	if json.Unmarshal(j, &fields) != nil {
		return FileIdentity{}
	}
	text := func(name string) string {
		var s string
		if v := fields[name]; v.Kind() != '"' || json.Unmarshal(v, &s) != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	id := FileIdentity{Kind: text("kind"), Name: text("name"), Team: text("team"), Environment: text("environment")}
	// An environment file is its own environment and belongs to no team.
	if id.Kind == model.EnvironmentFileKind {
		id.Team, id.Environment = "", id.Name
	}
	return id
}

// parseRegistration reads one registration file (see model.EnvironmentFile
// and model.ApplicationFile). The error names every broken rule, in field
// order, joined by "; ". The identity is what the file says it is, also when
// it is refused; it is zero when the file cannot be read as YAML.
func parseRegistration(data []byte) (registration, FileIdentity, error) {
	j, err := documentJSON(data)
	if err != nil {
		return registration{}, FileIdentity{}, err
	}
	g, err := parseDocument(j)
	return g, statedIdentity(j), err
}

// parseDocument is parseRegistration on the file's document as JSON.
func parseDocument(j []byte) (registration, error) {
	var header struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
	}
	if err := decodeJSON(j, &header); err != nil {
		return registration{}, err
	}
	var c fieldCheck
	if c.trimmed("apiVersion", header.APIVersion) && header.APIVersion != model.FileAPIVersion {
		c.add("apiVersion %q is not %q", header.APIVersion, model.FileAPIVersion)
	}
	// An untrimmed kind names no record type, so the spec goes unchecked.
	if !c.trimmed("kind", header.Kind) {
		return registration{}, joinBroken(c.broken)
	}
	broken := c.broken
	var g registration
	switch header.Kind {
	case model.EnvironmentFileKind:
		// The outer Profile hides the embedded one, so that every profile
		// goes through profileFromJSON.
		var f struct {
			model.EnvironmentFile
			Profile jsontext.Value `json:"profile"`
		}
		if err := decodeStrictJSON(j, &f); err != nil {
			return registration{}, joinBroken(append(broken, err.Error()))
		}
		g.env = &f.EnvironmentSpec
		broken = append(broken, checkEnvironment(f.EnvironmentSpec)...)
		if f.Profile != nil {
			if p, err := profileFromJSON(f.Profile); err != nil {
				broken = append(broken, "profile: "+err.Error())
			} else {
				g.env.Profile = &p
			}
		}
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
		broken = append(broken, misspeltHeader(j)...)
	}
	if len(broken) > 0 {
		return registration{}, joinBroken(broken)
	}
	return g, nil
}

// misspeltHeader names the header fields written in another letter case. The
// strict decode of a known kind reports them; a file without one has none.
func misspeltHeader(j []byte) []string {
	var fields map[string]jsontext.Value
	if err := decodeJSON(j, &fields); err != nil {
		return []string{err.Error()}
	}
	var c fieldCheck
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		for _, exact := range []string{"apiVersion", "kind"} {
			if name != exact && strings.EqualFold(name, exact) {
				c.add("unknown field %q", name)
			}
		}
	}
	return c.broken
}

func joinBroken(broken []string) error {
	return errors.New(strings.Join(broken, "; "))
}

func checkEnvironment(e model.EnvironmentSpec) []string {
	var c fieldCheck
	c.name("name", e.Name)
	if e.Name == "aws" || e.Name == "cluster" {
		c.add("name %q is reserved for environment sources", e.Name)
	}
	if e.AWS != nil {
		c.trimmed("aws.region", e.AWS.Region)
		c.trimmed("aws.vpcID", e.AWS.VPCID)
		c.trimmed("aws.clusterName", e.AWS.ClusterName)
	}
	return c.broken
}

func checkApplication(a model.ApplicationSpec) []string {
	var c fieldCheck
	c.name("name", a.Name)
	c.name("team", a.Team)
	c.name("environment", a.Environment)
	s := a.Source
	// A URL can carry credentials, so neither it nor the parser's text is shown.
	if c.trimmedHidden("repoURL", s.RepoURL) {
		if s.RepoURL == "" {
			c.add("repoURL is missing")
		} else if _, err := githubapp.ParseRepoURL(s.RepoURL); err != nil {
			c.add("repoURL is not of the form https://host/owner/name without user info, query, fragment or escapes")
		}
	}
	c.path("path", s.Path)
	if c.trimmed("targetRevision", s.TargetRevision) && s.TargetRevision == "" {
		c.add("targetRevision is missing")
	}
	if c.trimmed("render", string(s.Render)) {
		switch s.Render {
		case "":
			c.add("render is missing")
		case model.RenderPlain, model.RenderKustomize, model.RenderHelm:
		default:
			c.add("render %q is not plain, kustomize or helm", s.Render)
		}
	}
	if s.Helm != nil {
		c.helm(s.Render, *s.Helm)
	}
	if c.trimmed("destination.namespace", a.Destination.Namespace) && a.Destination.Namespace == "" {
		c.add("destination.namespace is missing")
	}
	return c.broken
}

// fieldCheck collects the broken rules of one record.
type fieldCheck struct{ broken []string }

func (c *fieldCheck) add(format string, args ...any) {
	c.broken = append(c.broken, fmt.Sprintf(format, args...))
}

// trimmed reports whether value is free of surrounding white space, and notes
// it as broken otherwise. The other rules of a field apply only when it is.
func (c *fieldCheck) trimmed(field, value string) bool {
	if strings.TrimSpace(value) == value {
		return true
	}
	c.add("%s %q starts or ends with a space", field, value)
	return false
}

// trimmedHidden is trimmed for a value that may be a secret: the message,
// which is logged and served, does not repeat it.
func (c *fieldCheck) trimmedHidden(field, value string) bool {
	if strings.TrimSpace(value) == value {
		return true
	}
	c.add("%s starts or ends with a space", field)
	return false
}

// name checks a value that becomes a part of source IDs.
func (c *fieldCheck) name(field, value string) {
	if !c.trimmed(field, value) {
		return
	}
	switch {
	case value == "":
		c.add("%s is missing", field)
	case strings.Contains(value, "/"):
		c.add("%s %q holds a \"/\"", field, value)
	}
}

// path checks that value stays inside the directory it is relative to.
func (c *fieldCheck) path(field, value string) {
	if c.trimmed(field, value) && !relativePath(value) {
		c.add("%s %q is not a relative path without \"..\"", field, value)
	}
}

func relativePath(value string) bool {
	return !strings.HasPrefix(value, "/") && !strings.Contains(value, `\`) &&
		!slices.Contains(strings.Split(value, "/"), "..")
}

func (c *fieldCheck) helm(render model.RenderKind, h model.HelmSource) {
	if render != model.RenderHelm {
		c.add("helm is set but render is not helm")
	}
	c.trimmed("helm.releaseName", h.ReleaseName)
	// Helm takes URLs with credentials as value files.
	for i, file := range h.ValueFiles {
		field := fmt.Sprintf("helm.valueFiles[%d]", i)
		if c.trimmedHidden(field, file) && !relativePath(file) {
			c.add("%s is not a relative path without \"..\"", field)
		}
	}
	for i, p := range h.Parameters {
		c.trimmed(fmt.Sprintf("helm.parameters[%d].name", i), p.Name)
		c.trimmedHidden(fmt.Sprintf("helm.parameters[%d].value", i), p.Value)
	}
}
