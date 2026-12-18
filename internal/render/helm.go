package render

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"helm.sh/helm/v4/pkg/chart/common"
	commonutil "helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/engine"
	"helm.sh/helm/v4/pkg/ignore"
	"helm.sh/helm/v4/pkg/strvals"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// helmKubeVersion is the Kubernetes version every chart is rendered for. It is
// set explicitly because the library's default differs between a test binary
// and a program.
const helmKubeVersion = "v1.37.0"

const (
	chartFileName  = "Chart.yaml"
	valuesFileName = "values.yaml"
)

// helmManifests renders the chart at dir as helm template does without test
// hooks and values schema validation: install-ordered manifests, then hooks.
// The library reads only a temporary copy of dir and the request's value
// files; there is no cluster client and no DNS.
func helmManifests(req rpc.RenderRequest, t *tree, dir string) ([]manifest, *failure) {
	var src model.HelmSource
	if req.Helm != nil {
		src = *req.Helm
	}
	chartFile := path.Join(dir, chartFileName)
	switch f, ok := t.files[chartFile]; {
	case !ok:
		return nil, fail(model.ReasonRenderFailed, msgNoChart, shownDir(dir), 0)
	case f.Truncated:
		return nil, fail(model.ReasonRenderLimit, msgFileTruncated, chartFile, 0)
	}

	c, f := loadChart(t, dir)
	if f != nil {
		return nil, f
	}
	caps, f := checkChart(dir, c)
	if f != nil {
		return nil, f
	}
	if f := checkChartYAML(dir, c); f != nil {
		return nil, f
	}
	release := src.ReleaseName
	if release == "" {
		release = string(req.Source)
		release = release[strings.LastIndex(release, "/")+1:]
	}
	if chartutil.ValidateReleaseName(release) != nil {
		return nil, fail(model.ReasonRenderFailed, msgReleaseName, "", 0)
	}
	values, f := helmValues(t, dir, src)
	if f != nil {
		return nil, f
	}
	outputs, f := renderChart(dir, c, values, common.ReleaseOptions{
		Name: release, Namespace: destination(req), Revision: 1, IsInstall: true,
	}, caps)
	if f != nil {
		return nil, f
	}
	return helmOutput(dir, templateFiles(dir, c), outputs)
}

// shownDir is dir as a problem names it.
func shownDir(dir string) string {
	if dir == "" {
		return "."
	}
	return dir
}

// loadChart copies the files under dir into a fresh directory, loads the chart
// from it and removes it again.
func loadChart(t *tree, dir string) (*chart.Chart, *failure) {
	internal := func() (*chart.Chart, *failure) {
		return nil, fail(model.ReasonRenderFailed, msgRendererFailed, "", 0)
	}
	tmp, err := os.MkdirTemp("", "chart-*")
	if err != nil {
		return internal()
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	truncated, err := copyChart(t, prefix, tmp)
	if err != nil {
		return internal()
	}
	if f := checkTruncated(tmp, prefix, truncated); f != nil {
		return nil, f
	}
	c, err := loader.LoadDir(tmp)
	if err != nil {
		return nil, loadFailure(t, dir)
	}
	return c, nil
}

// copyChart writes the request's files under prefix below tmp, never outside
// it, and returns the truncated ones, relative and sorted.
func copyChart(t *tree, prefix, tmp string) ([]string, error) {
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var truncated []string
	for _, p := range slices.Sorted(maps.Keys(t.files)) {
		rel, under := strings.CutPrefix(p, prefix)
		if !under {
			continue
		}
		file := t.files[p]
		content := file.Content
		if file.Truncated {
			content = nil
			truncated = append(truncated, rel)
		}
		if err := root.MkdirAll(path.Dir(rel), 0o700); err != nil {
			return nil, err
		}
		if err := root.WriteFile(rel, content, 0o600); err != nil {
			return nil, err
		}
	}
	return truncated, nil
}

// checkTruncated fails on the first truncated file the loader could read: one
// that Helm's ignore rules skip neither itself nor through a parent directory.
// A truncated .helmignore fails first, as the rules are then unknown. Rules
// that do not parse are left to the loader, which refuses them.
func checkTruncated(tmp, prefix string, truncated []string) *failure {
	limit := func(rel string) *failure {
		return fail(model.ReasonRenderLimit, msgFileTruncated, prefix+rel, 0)
	}
	if slices.Contains(truncated, ignore.HelmIgnore) {
		return limit(ignore.HelmIgnore)
	}
	rules := ignore.Empty()
	file := filepath.Join(tmp, ignore.HelmIgnore)
	if _, err := os.Stat(file); err == nil {
		if rules, err = ignore.ParseFile(file); err != nil {
			return nil
		}
	}
	rules.AddDefaults()
	ignored := func(rel string) bool {
		for p := rel; p != "."; p = path.Dir(p) {
			info, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(p)))
			if err == nil && rules.Ignore(p, info) {
				return true
			}
		}
		return false
	}
	for _, rel := range truncated {
		if !ignored(rel) {
			return limit(rel)
		}
	}
	return nil
}

// checkChart refuses a loaded chart that cannot be rendered from the
// repository alone, and returns the capabilities to render it with.
func checkChart(dir string, c *chart.Chart) (*common.Capabilities, *failure) {
	chartFile := path.Join(dir, chartFileName)
	refuse := func(reason model.ReasonCode, kind string, line int) (*common.Capabilities, *failure) {
		return nil, fail(reason, kind, chartFile, line)
	}
	if kind := c.Metadata.Type; kind != "" && kind != "application" {
		return refuse(model.ReasonRenderFailed, msgLibraryChart, 0)
	}
	if f := checkDependencies(dir, c); f != nil {
		return nil, f
	}
	version, err := common.ParseKubeVersion(helmKubeVersion)
	if err != nil {
		return refuse(model.ReasonRenderFailed, msgRendererFailed, 0)
	}
	if want := c.Metadata.KubeVersion; want != "" && !chartutil.IsCompatibleRange(want, version.Version) {
		return refuse(model.ReasonRenderFailed, msgKubeVersion, 0)
	}
	caps := common.DefaultCapabilities.Copy()
	caps.KubeVersion = *version
	return caps, nil
}

// checkDependencies fails on the first dependency that c or a loaded subchart
// lists but does not hold, depth-first. The library checks only the root and
// drops a missing nested one silently. Subcharts are visited by name because
// the loader returns them in no fixed order; two different subcharts rendered
// under one name fail, since the library keeps the templates of only one.
// O(charts + dependency entries), plus sorting.
func checkDependencies(dir string, c *chart.Chart) *failure {
	chartFile := path.Join(dir, chartFileName)
	listed := map[string][]*chart.Dependency{}
	for _, d := range c.Metadata.Dependencies {
		listed[d.Name] = append(listed[d.Name], d)
	}
	subs := subcharts(dir, c)
	loaded, rendered := map[string]bool{}, map[string]*chart.Chart{}
	for _, sub := range subs {
		loaded[sub.Name()] = true
		for _, name := range renderedNames(sub.Chart, listed[sub.Name()]) {
			if other := rendered[name]; other != nil && other != sub.Chart {
				return fail(model.ReasonRenderFailed, msgDuplicateSubchart, chartFile, 0)
			}
			rendered[name] = sub.Chart
		}
	}
	for _, d := range c.Metadata.Dependencies {
		if !loaded[d.Name] {
			return fail(model.ReasonRemoteResource, msgMissingDependency, chartFile, dependencyLine(c, d.Name))
		}
	}
	for _, sub := range subs {
		if f := checkDependencies(sub.dir, sub.Chart); f != nil {
			return f
		}
	}
	return nil
}

// renderedNames returns the names sub is rendered under: the alias or name of
// each entry of listed whose version range fits it, else its own name.
func renderedNames(sub *chart.Chart, listed []*chart.Dependency) []string {
	var names []string
	for _, d := range listed {
		if chartutil.IsCompatibleRange(d.Version, sub.Metadata.Version) {
			names = append(names, cmp.Or(d.Alias, d.Name))
		}
	}
	if len(names) == 0 {
		return []string{sub.Name()}
	}
	return names
}

// subchart is a loaded subchart with its directory in the repository.
type subchart struct {
	*chart.Chart
	dir string
}

// subcharts returns c's subcharts sorted by name, then version, each with its
// directory under dir. The directory is found by matching the subchart's
// Chart.yaml text with the parent's files, since an alias or a chart name
// that differs from its directory changes neither; a packed subchart has
// none and is named by its chart name. O(files of c + subcharts), plus sorting.
func subcharts(dir string, c *chart.Chart) []subchart {
	dirs := map[string]string{}
	for _, f := range c.Raw {
		p := strings.Split(f.Name, "/")
		if len(p) == 3 && p[0] == "charts" && p[2] == chartFileName && strings.IndexAny(p[1], "_.") != 0 {
			dirs[string(f.Data)] = p[1]
		}
	}
	var out []subchart
	for _, sub := range c.Dependencies() {
		name, ok := dirs[string(rawFile(sub, chartFileName))]
		if !ok {
			name = sub.Name()
		}
		out = append(out, subchart{sub, path.Join(dir, "charts", name)})
	}
	slices.SortFunc(out, func(a, b subchart) int {
		return cmp.Or(strings.Compare(a.Name(), b.Name()), strings.Compare(a.Metadata.Version, b.Metadata.Version))
	})
	return out
}

// rawFile returns the content of the file name of c as loaded, or nil.
func rawFile(c *chart.Chart, name string) []byte {
	for _, f := range c.Raw {
		if f.Name == name {
			return f.Data
		}
	}
	return nil
}

// checkChartFiles fails on the first YAML error in a chart's Chart.yaml,
// where only the first document counts as Helm reads no more, or in any
// document of its values.yaml.
func checkChartFiles(dir string, chartYAML, values []byte) *failure {
	meta := splitDocuments(path.Join(dir, chartFileName), string(chartYAML))
	for _, m := range meta[:min(len(meta), 1)] {
		m.text = untilDocumentEnd(m.text)
		if f := checkDocument(m, manifest.convert); f != nil {
			return f
		}
	}
	return checkYAML(splitDocuments(path.Join(dir, valuesFileName), string(values)))
}

// untilDocumentEnd cuts text before the first "..." line that follows content:
// yaml.v3 scans past that marker and would fail on text Helm never reads.
func untilDocumentEnd(text string) string {
	lines := yamlLines([]byte(text))
	first := firstContentLine(lines)
	if first == 0 {
		return text
	}
	n := 0
	for i, l := range lines {
		if i >= first && isMarker(l, "...") {
			return text[:n]
		}
		n += len(l)
	}
	return text
}

// checkYAML applies checkDocument, reading by toJSON, to each of ms.
func checkYAML(ms []manifest) *failure {
	for _, m := range ms {
		if f := checkDocument(m, manifest.toJSON); f != nil {
			return f
		}
	}
	return nil
}

// checkDocument fails when read refuses m or m holds keys the library would
// pick from at random.
func checkDocument(m manifest, read func(manifest) ([]byte, *failure)) *failure {
	if _, f := read(m); f != nil {
		return f
	}
	return m.keyCollision(randomKeyLine)
}

// checkChartYAML applies checkChartFiles to the chart at dir and, depth-first,
// to its subcharts.
func checkChartYAML(dir string, c *chart.Chart) *failure {
	if f := checkChartFiles(dir, rawFile(c, chartFileName), rawFile(c, valuesFileName)); f != nil {
		return f
	}
	for _, sub := range subcharts(dir, c) {
		if f := checkChartYAML(sub.dir, sub.Chart); f != nil {
			return f
		}
	}
	return nil
}

// helmValues merges the value files in order, then applies the parameters.
func helmValues(t *tree, dir string, src model.HelmSource) (map[string]any, *failure) {
	values := map[string]any{}
	for _, vf := range src.ValueFiles {
		if strings.Contains(vf, "://") {
			return nil, fail(model.ReasonRemoteResource, msgRemoteValueFile, "", 0)
		}
		p := path.Join(dir, vf)
		if path.IsAbs(vf) || p == ".." || strings.HasPrefix(p, "../") {
			return nil, fail(model.ReasonRenderFailed, msgValueFilePath, "", 0)
		}
		file, ok := t.files[p]
		switch {
		case !ok:
			return nil, fail(model.ReasonRenderFailed, msgValueFileMissing, p, 0)
		case file.Truncated:
			return nil, fail(model.ReasonRenderLimit, msgFileTruncated, p, 0)
		}
		if f := checkYAML(splitDocuments(p, string(file.Content))); f != nil {
			return nil, f
		}
		next, err := loader.LoadValues(bytes.NewReader(file.Content))
		if err != nil {
			return nil, fail(model.ReasonRenderFailed, msgInvalidYAML, p, firstContentLine(yamlLines(file.Content)))
		}
		values = loader.MergeMaps(values, next)
	}
	for _, p := range src.Parameters {
		parse := strvals.ParseInto
		if p.ForceString {
			parse = strvals.ParseIntoString
		}
		if parse(p.Name+"="+escapeCommas(p.Value), values) != nil {
			return nil, fail(model.ReasonRenderFailed, msgHelmParameter, "", 0)
		}
	}
	return values, nil
}

// escapeCommas keeps a parameter value one value, as Argo CD does: unless it
// is a "{...}" list, each unescaped comma is escaped.
func escapeCommas(v string) string {
	if strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}") {
		return v
	}
	var b strings.Builder
	for i := range len(v) {
		if v[i] == ',' && (i == 0 || v[i-1] != '\\') {
			b.WriteByte('\\')
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

// renderChart returns the output of every template by template name. The
// engine has no client, so lookup finds nothing, and DNS stays disabled.
func renderChart(dir string, c *chart.Chart, values map[string]any, options common.ReleaseOptions, caps *common.Capabilities) (map[string]string, *failure) {
	failedIn := func(kind, file string) (map[string]string, *failure) {
		return nil, fail(model.ReasonRenderFailed, kind, file, 0)
	}
	if chartutil.ProcessDependencies(c, values) != nil {
		return failedIn(msgDependencies, path.Join(dir, chartFileName))
	}
	top, err := commonutil.ToRenderValuesWithSchemaValidation(c, values, options, caps, true)
	if err != nil {
		return failedIn(msgHelmTemplate, shownDir(dir))
	}
	outputs, err := engine.Engine{}.RenderWithContext(context.Background(), c, top)
	switch {
	case remoteAttempted.Load():
		return nil, fail(model.ReasonRemoteResource, msgRemoteResource, path.Join(dir, chartFileName), 0)
	case err != nil:
		return nil, templateFailure(dir, c, err)
	}
	return outputs, nil
}
