package render

import (
	"bytes"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	release "helm.sh/helm/v4/pkg/release/v1"
	releaseutil "helm.sh/helm/v4/pkg/release/v1/util"
	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
)

// outputDoc identifies a document of a template's output as the library's
// sorter returns it: by template name and text.
type outputDoc struct{ template, text string }

// helmOutput orders the template outputs as helm template --skip-tests prints
// them and maps each manifest back to its template and output line.
// O(total output) plus the library's sort.
func helmOutput(dir string, outputs map[string]string) ([]manifest, *failure) {
	maps.DeleteFunc(outputs, func(name, text string) bool {
		return strings.HasSuffix(name, "NOTES.txt") || strings.HasPrefix(path.Base(name), "_") ||
			strings.TrimSpace(text) == ""
	})
	names := slices.Sorted(maps.Keys(outputs))
	docs := map[outputDoc][]manifest{}
	var all []manifest
	for _, name := range names {
		for _, m := range outputDocuments(helmFile(dir, name), outputs[name]) {
			key := outputDoc{name, m.text}
			docs[key] = append(docs[key], m)
			all = append(all, m)
		}
	}
	hooks, sorted, err := releaseutil.SortManifests(outputs, nil, releaseutil.InstallOrder)
	if err != nil {
		return nil, sortFailure(dir, all)
	}

	var out []manifest
	take := func(name, text string) {
		key := outputDoc{name, text}
		if queue := docs[key]; len(queue) > 0 {
			docs[key] = queue[1:]
			// Line 0 is a document of comments only: no object.
			if queue[0].line > 0 {
				out = append(out, queue[0])
			}
		}
	}
	for _, m := range sorted {
		take(m.Name, m.Content)
	}
	for _, h := range hooks {
		if !slices.Contains(h.Events, release.HookTest) {
			take(h.Path, h.Manifest)
		}
	}
	return out, nil
}

// helmFile is the repository path of a chart's file: its engine name with the root
// chart's name replaced by the chart's directory.
func helmFile(dir, template string) string {
	_, rest, _ := strings.Cut(template, "/")
	return path.Join(dir, rest)
}

// outputDocuments splits an output as the library's sorter does, in order,
// with each document's first line and object line in the output.
func outputDocuments(file, output string) []manifest {
	split := releaseutil.SplitManifests(output)
	out := make([]manifest, 0, len(split))
	pos, line := 0, 1
	for i := range len(split) {
		text := split["manifest-"+strconv.Itoa(i)]
		// Each document is a substring of the output. Searching past the
		// previous one keeps text repeated inside it from matching.
		at := pos + max(strings.Index(output[pos:], text), 0)
		line += strings.Count(output[pos:at], "\n")
		m, ok := newManifest(file, line, strings.Split(text, "\n"))
		if !ok {
			m = manifest{file: file, start: line, text: text}
		}
		out = append(out, m)
		pos = at + len(text)
		line += strings.Count(text, "\n")
	}
	return out
}

// sortFailure locates the first document that is not YAML, after the library
// has failed to sort them.
func sortFailure(dir string, docs []manifest) *failure {
	for _, m := range docs {
		if _, err := yaml.YAMLToJSON([]byte(m.text)); err != nil {
			return fail(model.ReasonRenderFailed, msgInvalidYAML, m.file, m.errorLine(err))
		}
	}
	return fail(model.ReasonRenderFailed, msgHelmTemplate, shownDir(dir), 0)
}

// loadFailure locates a YAML error in Chart.yaml or values.yaml after the
// library has failed to load the chart.
func loadFailure(t *tree, dir string) *failure {
	chartFile, valuesFile := path.Join(dir, chartFileName), path.Join(dir, "values.yaml")
	var meta chart.Metadata
	if err := yaml.Unmarshal(t.files[chartFile].Content, &meta); err != nil {
		if line, ok := namedLine(err); ok {
			return fail(model.ReasonRenderFailed, msgInvalidYAML, chartFile, line)
		}
	}
	if values, ok := t.files[valuesFile]; ok {
		if _, err := loader.LoadValues(bytes.NewReader(values.Content)); err != nil {
			if line, ok := namedLine(err); ok {
				return fail(model.ReasonRenderFailed, msgInvalidYAML, valuesFile, line)
			}
		}
	}
	return fail(model.ReasonRenderFailed, msgChartLoad, chartFile, 0)
}

// dependencyLine returns the line of the first entry called name among the
// dependencies in c's own Chart.yaml, or 0 when there is none.
func dependencyLine(c *chart.Chart, name string) int {
	i := slices.IndexFunc(c.Raw, func(f *common.File) bool { return f.Name == chartFileName })
	if i < 0 {
		return 0
	}
	docs, err := yamlv3Documents(c.Raw[i].Data)
	if err != nil {
		return 0
	}
	for _, d := range docs {
		if isEmptyDocument(d) {
			continue
		}
		var meta struct {
			Dependencies []struct {
				Name string `yaml:"name"`
			} `yaml:"dependencies"`
		}
		if d.Decode(&meta) != nil {
			return 0
		}
		lines := itemLines(d.Content[0], "dependencies")
		for j, dep := range meta.Dependencies {
			if dep.Name == name && j < len(lines) {
				return lines[j]
			}
		}
		return 0
	}
	return 0
}

var templateLocation = regexp.MustCompile(`^(.+?):(\d+)(?::\d+)?$`)

// templateFailure locates an engine error. Only the location at the start of
// the error is read, and kept only when it names a template of the chart, so
// text a chart puts into its own error message cannot place or leak anything.
func templateFailure(dir string, c *chart.Chart, err error) *failure {
	name, line := errorLocation(err.Error())
	if templateNames(c)[name] {
		return fail(model.ReasonRenderFailed, msgTemplate, helmFile(dir, name), line)
	}
	return fail(model.ReasonRenderFailed, msgTemplate, shownDir(dir), 0)
}

// errorLocation returns the template name and line an engine error starts
// with; name is "" when there is none, line 0 when only a name is given.
func errorLocation(text string) (name string, line int) {
	token, _, _ := strings.Cut(text, "\n")
	bare := false
	for _, prefix := range []string{"parse error at (", "execution error at (", "parse error in (", "execution error in ("} {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			token, _, _ = strings.Cut(rest, ")")
			bare = strings.HasSuffix(prefix, " in (")
			break
		}
	}
	if g := templateLocation.FindStringSubmatch(token); g != nil {
		if n, err := strconv.Atoi(g[2]); err == nil {
			return g[1], n
		}
	}
	if bare {
		return token, 0
	}
	return "", 0
}

// templateNames returns the engine's names of every template of c and its
// subcharts.
func templateNames(c *chart.Chart) map[string]bool {
	names := map[string]bool{}
	var add func(*chart.Chart)
	add = func(c *chart.Chart) {
		for _, t := range c.Templates {
			names[c.ChartFullPath()+"/"+t.Name] = true
		}
		for _, sub := range c.Dependencies() {
			add(sub)
		}
	}
	add(c)
	return names
}
