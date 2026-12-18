package render

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	chart "helm.sh/helm/v4/pkg/chart/v2"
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
func helmOutput(dir string, files, outputs map[string]string) ([]manifest, *failure) {
	maps.DeleteFunc(outputs, func(name, text string) bool {
		return strings.HasSuffix(name, "NOTES.txt") || strings.HasPrefix(path.Base(name), "_") ||
			strings.TrimSpace(text) == ""
	})
	names := slices.Sorted(maps.Keys(outputs))
	docs := map[outputDoc][]manifest{}
	var all []manifest
	for _, name := range names {
		for _, m := range outputDocuments(files[name], outputs[name]) {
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
		if _, f := m.toJSON(); f != nil {
			return f
		}
	}
	return fail(model.ReasonRenderFailed, msgHelmTemplate, shownDir(dir), 0)
}

// loadFailure locates a YAML error in Chart.yaml or values.yaml after the
// library has failed to load the chart.
func loadFailure(t *tree, dir string) *failure {
	chartFile := path.Join(dir, chartFileName)
	if f := checkChartFiles(dir, t.files[chartFile].Content, t.files[path.Join(dir, valuesFileName)].Content); f != nil {
		return f
	}
	return fail(model.ReasonRenderFailed, msgChartLoad, chartFile, 0)
}

// dependencyLine returns the line of the first entry called name among the
// dependencies in c's own Chart.yaml, or 0 when there is none. The entry is
// found as Helm reads the file, in any spelling of its keys; 0 also when the
// line count does not match the decoded list.
func dependencyLine(c *chart.Chart, name string) int {
	data := rawFile(c, chartFileName)
	var meta chart.Metadata
	var doc yamlv3.Node
	if yaml.Unmarshal(data, &meta) != nil || yamlv3.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return 0
	}
	lines := itemLines(doc.Content[0], "dependencies")
	i := slices.IndexFunc(meta.Dependencies, func(d *chart.Dependency) bool { return d != nil && d.Name == name })
	if i < 0 || len(lines) != len(meta.Dependencies) {
		return 0
	}
	return lines[i]
}

var templateLocation = regexp.MustCompile(`^(.+?):(\d+)(?::\d+)?$`)

// templateFailure locates an engine error. Only the location at the start of
// the error is read, and kept only when it names a template of the chart, so
// text a chart puts into its own error message cannot place or leak anything.
func templateFailure(dir string, c *chart.Chart, err error) *failure {
	name, line := errorLocation(err.Error())
	if file, ok := templateFiles(dir, c)[name]; ok {
		return fail(model.ReasonRenderFailed, msgTemplate, file, line)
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

// templateFiles maps the engine's name of every template of c and its
// subcharts to its path in the repository.
func templateFiles(dir string, c *chart.Chart) map[string]string {
	files := map[string]string{}
	var add func(string, *chart.Chart)
	add = func(dir string, c *chart.Chart) {
		for _, t := range c.Templates {
			files[c.ChartFullPath()+"/"+t.Name] = path.Join(dir, t.Name)
		}
		for _, sub := range subcharts(dir, c) {
			add(sub.dir, sub.Chart)
		}
	}
	add(dir, c)
	return files
}
