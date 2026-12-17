package render

import (
	"bytes"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The goldens and the hand-derived origin lines are described in
// testdata/helm/ORACLE.md.

const testHelmSource model.SourceID = "team/web"

// testHelmTree reads testdata/helm/<dir> as a repository tree.
func testHelmTree(t *testing.T, dir string) []rpc.File {
	t.Helper()
	root := filepath.Join("testdata", "helm", dir)
	var out []rpc.File
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // fixture path walked from testdata
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out = append(out, rpc.File{Path: filepath.ToSlash(rel), Content: b})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func testHelmRequest(dir string, files ...rpc.File) rpc.RenderRequest {
	req := testRequest(dir, files...)
	req.Source = testHelmSource
	req.Kind = model.RenderHelm
	req.Helm = &model.HelmSource{}
	return req
}

// wantHelmGolden returns the objects of a golden in golden order, as a render
// of the chart at dir for source with default namespace ns. lines maps
// "<kind> <name>" to the hand-derived Origin.Line.
func wantHelmGolden(t *testing.T, golden, dir string, source model.SourceID, ns string, lines map[string]int) []model.Object {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "helm", golden)) //nolint:gosec // fixture path
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Object
	for _, doc := range strings.Split(string(raw), "---\n# Source: ")[1:] {
		template, text, ok := strings.Cut(doc, "\n")
		if !ok {
			t.Fatalf("%s: document without content", golden)
		}
		_, rest, ok := strings.Cut(template, "/")
		if !ok {
			t.Fatalf("%s: source %q", golden, template)
		}
		file := path.Join(dir, rest)
		var m map[string]any
		if err := yaml.Unmarshal([]byte(text), &m); err != nil {
			t.Fatalf("%s: %v", golden, err)
		}
		meta, _ := m["metadata"].(map[string]any)
		if _, has := meta["namespace"]; !has {
			meta["namespace"] = ns
		}
		id := m["kind"].(string) + " " + meta["name"].(string)
		line, ok := lines[id]
		if !ok {
			t.Fatalf("%s: no line for %s", golden, id)
		}
		reduced, err := yaml.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		obj := testutil.Snapshot(t, model.ReadKey{Source: source}, file, string(reduced)).Objects[0]
		obj.Origin = model.Origin{Source: source, File: file, Line: line}
		out = append(out, obj)
	}
	if len(out) != len(lines) {
		t.Fatalf("%s: %d objects, %d lines", golden, len(out), len(lines))
	}
	return out
}

func testShopLines() map[string]int {
	return map[string]int{
		"ServiceAccount web-front-account": 10,
		"ConfigMap web-front-config":       2,
		"Service web-sub":                  1,
		"Service web-front":                3,
		"Deployment web-front":             1,
		"Job web-front-migrate":            1,
	}
}

func wantShop(t *testing.T, golden string) []model.Object {
	t.Helper()
	return wantHelmGolden(t, golden, "charts/web", testHelmSource, "default", testShopLines())
}

// testArchiveTree is the basic tree with the subchart directory replaced by
// its packaged archive.
func testArchiveTree(t *testing.T) []rpc.File {
	t.Helper()
	files := slices.DeleteFunc(testHelmTree(t, "basic"), func(f rpc.File) bool {
		return strings.HasPrefix(f.Path, "charts/web/charts/sub/")
	})
	b, err := os.ReadFile(filepath.Join("testdata", "helm", "sub-0.1.0.tgz"))
	if err != nil {
		t.Fatal(err)
	}
	return append(files, rpc.File{Path: "charts/web/charts/sub-0.1.0.tgz", Content: b})
}

func wantHelmObjects(t *testing.T, req rpc.RenderRequest, want []model.Object) {
	t.Helper()
	res := testRender(t, nil, req)
	wantNoWarnings(t, res)
	wantObjectsEqual(t, res.Objects, want)
}

func TestHelmRenderGoldenOrderAndOrigins(t *testing.T) {
	t.Run("subchart directory", func(t *testing.T) {
		req := testHelmRequest("charts/web", testHelmTree(t, "basic")...)
		wantHelmObjects(t, req, wantShop(t, "basic.golden.yaml"))
	})
	t.Run("subchart archive", func(t *testing.T) {
		req := testHelmRequest("charts/web", testArchiveTree(t)...)
		wantHelmObjects(t, req, wantShop(t, "archive.golden.yaml"))
	})
	t.Run("chart at the repository root", func(t *testing.T) {
		want := wantHelmGolden(t, "root.golden.yaml", "", testHelmSource, "default", map[string]int{"ConfigMap web-root": 2})
		for _, p := range []string{"", "."} {
			wantHelmObjects(t, testHelmRequest(p, testHelmTree(t, "root")...), want)
		}
	})
}

func TestHelmReleaseName(t *testing.T) {
	cases := map[string]struct {
		source  model.SourceID
		release string
		want    string
	}{
		"part after the slash": {"team/web", "", "web-root"},
		"part after the last":  {"prod/shop/web", "", "web-root"},
		"explicit":             {"team/web", "custom", "custom-root"},
		"source without slash": {"solo", "", "solo-root"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := testHelmRequest("", testHelmTree(t, "root")...)
			req.Source = tc.source
			req.Helm.ReleaseName = tc.release
			res := testRender(t, nil, req)
			wantNoWarnings(t, res)
			want := model.NewObjectKey("k8s:core/ConfigMap", "default", tc.want)
			if keys := testKeys(res.Objects); !slices.Equal(keys, []model.ObjectKey{want}) {
				t.Errorf("keys = %v, want %s", keys, want)
			}
		})
	}
}

func TestHelmNilHelmSourceIsEmpty(t *testing.T) {
	req := testHelmRequest("charts/web", testHelmTree(t, "basic")...)
	req.Helm = nil
	wantHelmObjects(t, req, wantShop(t, "basic.golden.yaml"))
}

func TestHelmValueFilesAndParameters(t *testing.T) {
	t.Run("defaults leave the disabled dependency out", func(t *testing.T) {
		req := testHelmRequest("apps/web", testHelmTree(t, "values")...)
		want := wantHelmGolden(t, "values-default.golden.yaml", "apps/web", testHelmSource, "default",
			map[string]int{"Service web-values": 1})
		wantHelmObjects(t, req, want)
	})
	t.Run("files then parameters, later wins", func(t *testing.T) {
		req := testHelmRequest("apps/web", testHelmTree(t, "values")...)
		req.Helm = &model.HelmSource{
			ValueFiles: []string{"values-one.yaml", "../shared/values.yaml"},
			Parameters: []model.HelmParameter{
				{Name: "d", Value: "first"},
				{Name: "d", Value: "param"},
				{Name: "num", Value: "123"},
				{Name: "str", Value: "123", ForceString: true},
				{Name: "comma", Value: "x,y"},
				{Name: "escaped", Value: `p\,q`},
				{Name: "list", Value: "{a,b}"},
				{Name: "sub.enabled", Value: "true"},
			},
		}
		want := wantHelmGolden(t, "values-set.golden.yaml", "apps/web", testHelmSource, "default",
			map[string]int{"ConfigMap web-sub": 1, "Service web-values": 1})
		wantHelmObjects(t, req, want)
	})
}

func TestHelmFunctionsSeeNoClusterOrDNS(t *testing.T) {
	req := testHelmRequest("", testHelmTree(t, "functions")...)
	want := wantHelmGolden(t, "functions.golden.yaml", "", testHelmSource, "default",
		map[string]int{"Service web-functions": 1})
	wantHelmObjects(t, req, want)
}

func TestHelmTruncatedFilesThatHelmDoesNotRead(t *testing.T) {
	// .helmignore skips a file it names and everything under a directory a
	// directory rule names; a file outside Path is never read by the chart.
	files := append(testHelmTree(t, "basic"),
		rpc.File{Path: "charts/web/.helmignore", Content: []byte("ignored.bin\njunk/\n")},
		rpc.File{Path: "charts/web/ignored.bin", Truncated: true},
		rpc.File{Path: "charts/web/junk/deep/x.yaml", Truncated: true},
		rpc.File{Path: "charts/web/templates/ignored.bin", Truncated: true},
		rpc.File{Path: "elsewhere/big.bin", Truncated: true},
	)
	wantHelmObjects(t, testHelmRequest("charts/web", files...), wantShop(t, "basic.golden.yaml"))
}

func TestHelmExpectationsFollowObjects(t *testing.T) {
	doc := testFixture(t, "example.yaml")
	file := "charts/web/" + model.ExpectationsFileName
	req := testHelmRequest("charts/web", append(testHelmTree(t, "basic"), testFiles(file, doc)...)...)
	req.Source = testSource
	req.Helm.ReleaseName = "web"
	want := wantHelmGolden(t, "basic.golden.yaml", "charts/web", testSource, "default", testShopLines())
	wantHelmObjects(t, req, append(want, wantEntries(t, file, doc)...))
}

func TestHelmRequestNamespace(t *testing.T) {
	req := testHelmRequest("charts/web", testHelmTree(t, "basic")...)
	req.Namespace = "team-a"
	wantHelmObjects(t, req, wantHelmGolden(t, "basic.golden.yaml", "charts/web", testHelmSource, "team-a", testShopLines()))
}

func TestHelmDeterministic(t *testing.T) {
	files := testHelmTree(t, "basic")
	reversed := slices.Clone(files)
	slices.Reverse(reversed)
	first := testRender(t, nil, testHelmRequest("charts/web", files...))
	wantNoWarnings(t, first)
	if len(first.Objects) == 0 {
		t.Fatal("no objects")
	}
	for name, f := range map[string][]rpc.File{"again": files, "files reversed": reversed} {
		if res := testRender(t, nil, testHelmRequest("charts/web", f...)); !reflect.DeepEqual(res, first) {
			t.Errorf("%s: result = %+v, want %+v", name, res, first)
		}
	}
}

// The inline charts below are named "shop" and sent at charts/web, so a
// location that kept the chart name instead of Path fails. The error lines are
// those the Helm CLI prints for the same templates (testdata/helm/ORACLE.md).

const (
	testHelmChart = "apiVersion: v2\nname: shop\nversion: 0.1.0\n"
	testHelmCM    = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n"
	// testHelmMarker stands for chart content that must not leave the worker.
	testHelmMarker = "ZEBRAWORD"
	testHelmBadTab = "a: 1\nb: 2\n\tc: " + testHelmMarker + "\n"
)

// testHelmFiles is a small chart at charts/web; the alternating path (relative
// to the chart), content pairs add to it or replace its files.
func testHelmFiles(pairs ...string) []rpc.File {
	m := map[string]string{"Chart.yaml": testHelmChart, "templates/cm.yaml": testHelmCM}
	for i := 0; i+1 < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
	var out []rpc.File
	for p, c := range m {
		out = append(out, rpc.File{Path: path.Join("charts/web", p), Content: []byte(c)})
	}
	slices.SortFunc(out, func(a, b rpc.File) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// testHelmCase renders for testSource with an explicit release name, so that
// wantProblem applies.
func testHelmCase(files []rpc.File) rpc.RenderRequest {
	req := testRequest("charts/web", files...)
	req.Kind = model.RenderHelm
	req.Helm = &model.HelmSource{ReleaseName: "web"}
	return req
}

// wantHelmProblem checks the one Problem; file "" means no Origin. It also
// checks that nothing carries the marker.
func wantHelmProblem(t *testing.T, res rpc.RenderResult, reason model.ReasonCode, message, file string, line int) {
	t.Helper()
	var origin *model.Origin
	if file != "" {
		origin = testOrigin(file, line)
	}
	wantProblem(t, res, reason, message, origin)
	for _, p := range res.Problems {
		if s := fmt.Sprintf("%+v %+v", p, p.Origin); strings.Contains(s, testHelmMarker) {
			t.Errorf("problem carries chart content: %s", s)
		}
	}
}

// testTruncate marks the named files truncated, adding those not there.
func testTruncate(files []rpc.File, paths ...string) []rpc.File {
	out := slices.DeleteFunc(slices.Clone(files), func(f rpc.File) bool { return slices.Contains(paths, f.Path) })
	for _, p := range paths {
		out = append(out, rpc.File{Path: p, Truncated: true})
	}
	return out
}

func TestHelmWithoutChartYAML(t *testing.T) {
	t.Run("in Path", func(t *testing.T) {
		req := testHelmCase(testFiles("charts/web/templates/cm.yaml", testHelmCM, "Chart.yaml", testHelmChart))
		wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, "no Chart.yaml in charts/web", "charts/web", 0)
	})
	t.Run("at the root", func(t *testing.T) {
		req := testHelmCase(testFiles("templates/cm.yaml", testHelmCM))
		req.Path = ""
		wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, "no Chart.yaml in .", ".", 0)
	})
}

func TestHelmTruncatedFiles(t *testing.T) {
	base := testHelmFiles("templates/b.yaml", testHelmCM, "values.yaml", "a: 1\n")
	cases := map[string]struct {
		files []rpc.File
		want  string
	}{
		"Chart.yaml":  {testTruncate(base, "charts/web/Chart.yaml"), "charts/web/Chart.yaml"},
		"template":    {testTruncate(base, "charts/web/templates/b.yaml"), "charts/web/templates/b.yaml"},
		"values.yaml": {testTruncate(base, "charts/web/values.yaml"), "charts/web/values.yaml"},
		"subchart archive": {
			testTruncate(testArchiveTree(t), "charts/web/charts/sub-0.1.0.tgz"),
			"charts/web/charts/sub-0.1.0.tgz",
		},
		// .helmignore is checked before any other truncated file, even one
		// that sorts before it.
		".helmignore": {
			testTruncate(base, "charts/web/-first", "charts/web/.helmignore"),
			"charts/web/.helmignore",
		},
		"first in sorted order": {
			testTruncate(base, "charts/web/templates/z.yaml", "charts/web/templates/b.yaml"),
			"charts/web/templates/b.yaml",
		},
		// The ignore rule names another file, so this one is still read.
		"not ignored": {
			testTruncate(testHelmFiles(".helmignore", "other.bin\n"), "charts/web/data.bin"),
			"charts/web/data.bin",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			wantHelmProblem(t, testRender(t, nil, testHelmCase(tc.files)), model.ReasonRenderLimit,
				"file sent truncated in "+tc.want, tc.want, 0)
		})
	}
}

func TestHelmChartRefusals(t *testing.T) {
	const chart, values = "charts/web/Chart.yaml", "charts/web/values.yaml"
	present := testHelmChart + "dependencies:\n  - name: sub\n    version: 0.1.0\n"
	// The second entry starts on line 7.
	missing := present + "  - name: gone\n    version: 0.1.0\n"
	sub := "apiVersion: v2\nname: sub\nversion: 0.1.0\n"
	cases := map[string]struct {
		files   []rpc.File
		reason  model.ReasonCode
		message string
		file    string
		line    int
	}{
		"Chart.yaml is not YAML": {
			testHelmFiles("Chart.yaml", testHelmChart+"\tbad: "+testHelmMarker+"\n"),
			model.ReasonRenderFailed, "invalid YAML in " + chart + ":4", chart, 4,
		},
		"values.yaml is not YAML": {
			testHelmFiles("values.yaml", testHelmBadTab),
			model.ReasonRenderFailed, "invalid YAML in " + values + ":3", values, 3,
		},
		"chart without a version": {
			testHelmFiles("Chart.yaml", "apiVersion: v2\nname: shop\n"),
			model.ReasonRenderFailed, "chart does not load in " + chart, chart, 0,
		},
		"dependencies of the wrong type": {
			testHelmFiles("Chart.yaml", testHelmChart+"dependencies: "+testHelmMarker+"\n"),
			model.ReasonRenderFailed, "chart does not load in " + chart, chart, 0,
		},
		"library chart": {
			testHelmFiles("Chart.yaml", testHelmChart+"type: library\n"),
			model.ReasonRenderFailed, "library chart in " + chart, chart, 0,
		},
		"dependency not in charts/": {
			testHelmFiles("Chart.yaml", missing, "charts/sub/Chart.yaml", sub),
			model.ReasonRemoteResource, "chart dependency not in the repository in " + chart + ":7", chart, 7,
		},
		"disabled dependency not in charts/": {
			testHelmFiles("Chart.yaml", missing+"    condition: gone.enabled\n",
				"charts/sub/Chart.yaml", sub, "values.yaml", "gone:\n  enabled: false\n"),
			model.ReasonRemoteResource, "chart dependency not in the repository in " + chart + ":7", chart, 7,
		},
		"kubeVersion excludes v1.37.0": {
			testHelmFiles("Chart.yaml", testHelmChart+"kubeVersion: \"<1.0.0\"\n"),
			model.ReasonRenderFailed, "chart's kubeVersion excludes the rendering Kubernetes version in " + chart, chart, 0,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			wantHelmProblem(t, testRender(t, nil, testHelmCase(tc.files)), tc.reason, tc.message, tc.file, tc.line)
		})
	}
}

func TestHelmKubeVersionIncludingTheRenderingVersion(t *testing.T) {
	files := testHelmFiles("Chart.yaml", testHelmChart+"kubeVersion: \">=1.37.0-0\"\n")
	res := testRender(t, nil, testHelmCase(files))
	wantNoWarnings(t, res)
	if len(res.Objects) != 1 {
		t.Errorf("objects = %v, want one", testKeys(res.Objects))
	}
}

func TestHelmInvalidReleaseName(t *testing.T) {
	req := testHelmCase(testHelmFiles())
	req.Helm.ReleaseName = "Bad_Name"
	wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, "invalid release name", "", 0)
}

func TestHelmValueFileProblems(t *testing.T) {
	files := append(testHelmFiles("bad.yaml", testHelmBadTab),
		testFiles("charts/shared.yaml", testHelmBadTab, "v.yaml", "a: 1\n")...)
	cases := map[string]struct {
		files   []rpc.File
		vf      string
		reason  model.ReasonCode
		message string
		file    string
		line    int
	}{
		"remote": {files, "https://example.invalid/v.yaml", model.ReasonRemoteResource, "remote value file", "", 0},
		// v.yaml is at the repository root, yet an absolute path is refused.
		"absolute":               {files, "/v.yaml", model.ReasonRenderFailed, "invalid value file path", "", 0},
		"leaving the repository": {files, "../../../v.yaml", model.ReasonRenderFailed, "invalid value file path", "", 0},
		"missing": {
			files, "nope.yaml", model.ReasonRenderFailed,
			"value file not found in charts/web/nope.yaml", "charts/web/nope.yaml", 0,
		},
		"truncated inside Path": {
			testTruncate(files, "charts/web/bad.yaml"), "bad.yaml", model.ReasonRenderLimit,
			"file sent truncated in charts/web/bad.yaml", "charts/web/bad.yaml", 0,
		},
		"truncated outside Path": {
			testTruncate(files, "charts/shared.yaml"), "../shared.yaml", model.ReasonRenderLimit,
			"file sent truncated in charts/shared.yaml", "charts/shared.yaml", 0,
		},
		"not YAML": {
			files, "bad.yaml", model.ReasonRenderFailed,
			"invalid YAML in charts/web/bad.yaml:3", "charts/web/bad.yaml", 3,
		},
		"not YAML outside Path": {
			files, "../shared.yaml", model.ReasonRenderFailed,
			"invalid YAML in charts/shared.yaml:3", "charts/shared.yaml", 3,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := testHelmCase(tc.files)
			req.Helm.ValueFiles = []string{tc.vf}
			wantHelmProblem(t, testRender(t, nil, req), tc.reason, tc.message, tc.file, tc.line)
		})
	}
}

func TestHelmInvalidParameter(t *testing.T) {
	// The CLI's --set rejects both ("error parsing index", "negative -1
	// index not allowed").
	for _, name := range []string{"a[" + testHelmMarker + "]", "a[-1]"} {
		for _, force := range []bool{false, true} {
			req := testHelmCase(testHelmFiles())
			req.Helm.Parameters = []model.HelmParameter{{Name: name, Value: "1", ForceString: force}}
			wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, "invalid Helm parameter", "", 0)
		}
	}
}

func TestHelmTemplateErrorLocations(t *testing.T) {
	const head = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n"
	// The message holds a marker and a location of a template that exists.
	const words = `"` + testHelmMarker + ` (shop/templates/other.yaml:99)"`
	cases := map[string]struct {
		files []rpc.File
		file  string
		line  int
	}{
		"syntax error": {
			testHelmFiles("templates/x.yaml", head+"  name: {{ .Release.Name }\n"),
			"templates/x.yaml", 4,
		},
		"execution error": {
			testHelmFiles("templates/x.yaml", head+"  name: {{ .Values.a.b }}\n"),
			"templates/x.yaml", 4,
		},
		"execution error in a partial": {
			testHelmFiles(
				"templates/_helpers.tpl", "{{- define \"shop.n\" -}}\n\n{{ .Values.a.b.c }}\n{{- end -}}\n",
				"templates/x.yaml", head+"  name: {{ template \"shop.n\" . }}\n"),
			"templates/_helpers.tpl", 3,
		},
		"required": {
			testHelmFiles("templates/other.yaml", testHelmCM,
				"templates/x.yaml", head+"  name: {{ required "+words+" .Values.nope }}\n"),
			"templates/x.yaml", 4,
		},
		"fail": {
			testHelmFiles("templates/other.yaml", testHelmCM,
				"templates/x.yaml", "apiVersion: v1\nkind: ConfigMap\n{{ fail "+words+" }}\n"),
			"templates/x.yaml", 3,
		},
		"in a subchart": {
			testHelmFiles(
				"charts/sub/Chart.yaml", "apiVersion: v2\nname: sub\nversion: 0.1.0\n",
				"charts/sub/templates/y.yaml", head+"  name: {{ .Values.a.b }}\n"),
			"charts/sub/templates/y.yaml", 4,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			capture := func(o *Options) {
				o.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			}
			file := "charts/web/" + tc.file
			wantHelmProblem(t, testRender(t, capture, testHelmCase(tc.files)), model.ReasonRenderFailed,
				fmt.Sprintf("template error in %s:%d", file, tc.line), file, tc.line)
			if strings.Contains(logs.String(), testHelmMarker) {
				t.Errorf("log carries chart content: %s", logs.String())
			}
		})
	}
}

func TestHelmTemplateErrorAtTheRoot(t *testing.T) {
	req := testHelmCase(testFiles("Chart.yaml", testHelmChart, "templates/x.yaml", "kind: ConfigMap\n{{ nosuchfunc }}\n"))
	req.Path = ""
	wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
		"template error in templates/x.yaml:2", "templates/x.yaml", 2)
}

func TestHelmOutputThatIsNotYAML(t *testing.T) {
	// The expression under data renders two lines in place of none, so the tab
	// is on line 12 of the template and line 13 of its output.
	tmpl := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: first\ndata:\n" +
		"  {{- \"a: 1\\nb: 2\" | nindent 2 }}\n---\n" +
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: second\n\tbad: " + testHelmMarker + "\n"
	files := testHelmFiles("templates/x.yaml", tmpl)
	wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
		"invalid YAML in charts/web/templates/x.yaml:13", "charts/web/templates/x.yaml", 13)
}

func TestHelmLimits(t *testing.T) {
	t.Run("time", func(t *testing.T) {
		// Small counts keep memory low, so only the time limit can end the 10^10 iterations.
		files := testHelmFiles("templates/x.yaml", "{{ range until 100000 }}{{ range until 100000 }}{{ end }}{{ end }}\n")
		mod := func(o *Options) { o.Timeout = 2 * time.Second }
		wantHelmProblem(t, testRender(t, mod, testHelmCase(files)), model.ReasonRenderTimeout, "time limit reached", "", 0)
	})
	t.Run("memory", func(t *testing.T) {
		files := testHelmFiles("templates/x.yaml", testHelmCM+"data:\n  a: {{ repeat 2000000000 \"x\" }}\n")
		mod := func(o *Options) { o.Timeout, o.MemoryLimit = time.Minute, 128<<20 }
		wantHelmProblem(t, testRender(t, mod, testHelmCase(files)), model.ReasonRenderLimit, "memory limit reached", "", 0)
	})
}

func TestHelmDocumentLines(t *testing.T) {
	const file = "charts/web/templates/x.yaml"
	web := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web\n"
	t.Run("text that occurs inside an earlier document", func(t *testing.T) {
		// The second document is a prefix of the first and starts on line 7.
		files := testHelmFiles("templates/cm.yaml", "", "templates/x.yaml", web+"  namespace: other\n---\n"+web)
		res := testRender(t, nil, testHelmCase(files))
		// The first object leaves the destination namespace, which warns.
		if len(res.Problems) != 1 || res.Problems[0].Reason != model.ReasonNamespaceMismatch {
			t.Errorf("Problems = %+v, want one namespace mismatch", res.Problems)
		}
		got := map[model.ObjectKey]model.Origin{}
		for _, o := range res.Objects {
			got[o.Key] = o.Origin
		}
		want := map[model.ObjectKey]model.Origin{
			model.NewObjectKey("k8s:core/ConfigMap", "other", "web"):   *testOrigin(file, 1),
			model.NewObjectKey("k8s:core/ConfigMap", "default", "web"): *testOrigin(file, 7),
		}
		if len(res.Objects) != 2 || !reflect.DeepEqual(got, want) {
			t.Errorf("origins = %+v, want %+v", got, want)
		}
	})
	t.Run("the same text twice", func(t *testing.T) {
		files := testHelmFiles("templates/cm.yaml", "", "templates/x.yaml", web+"---\n"+web)
		wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
			"two objects with the same key in "+file+":6", file, 6)
	})
	t.Run("invalid YAML that occurs inside an earlier document", func(t *testing.T) {
		// Line 7 holds the same text inside a block scalar; the bad document is
		// on line 9.
		tmpl := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: first\ndata:\n  v: |\n    kind: [x\n---\nkind: [x\n"
		files := testHelmFiles("templates/x.yaml", tmpl)
		wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
			"invalid YAML in "+file+":9", file, 9)
	})
}

func TestHelmMissingNestedDependency(t *testing.T) {
	check := func(t *testing.T, files []rpc.File, file string, line int) {
		t.Helper()
		msg := "chart dependency not in the repository in " + file
		if line > 0 {
			msg += fmt.Sprintf(":%d", line)
		}
		wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRemoteResource, msg, file, line)
	}
	t.Run("subchart directory", func(t *testing.T) {
		files := testHelmFiles(
			"charts/sub/Chart.yaml", "apiVersion: v2\nname: sub\nversion: 0.1.0\ndependencies:\n"+
				"  - name: leaf\n    version: 0.1.0\n  - name: gone\n    version: 0.1.0\n",
			"charts/sub/charts/leaf/Chart.yaml", "apiVersion: v2\nname: leaf\nversion: 0.1.0\n")
		check(t, files, "charts/web/charts/sub/Chart.yaml", 7)
	})
	t.Run("subchart archive", func(t *testing.T) {
		// Packaging rewrites Chart.yaml, so the entry is on line 6 in the
		// archive and on line 7 in its source.
		b, err := os.ReadFile(filepath.Join("testdata", "helm", "wrap-0.1.0.tgz"))
		if err != nil {
			t.Fatal(err)
		}
		files := append(testHelmFiles(), rpc.File{Path: "charts/web/charts/wrap-0.1.0.tgz", Content: b})
		check(t, files, "charts/web/charts/wrap/charts/sub/Chart.yaml", 6)
	})
}

// Two subchart directories naming the same chart: the library renders the
// templates of only one of them (helm template shows one ConfigMap), so the
// render refuses it, also when both miss a dependency of their own.
func TestHelmDuplicateSubchartNames(t *testing.T) {
	const msg = "two subcharts with the same name in charts/web/Chart.yaml"
	sub := func(deps string) string {
		return "apiVersion: v2\nname: sub\nversion: 0.1.0\n" + deps
	}
	t.Run("rendered", func(t *testing.T) {
		files := testHelmFiles(
			"charts/sub/Chart.yaml", sub(""),
			"charts/sub/templates/cm.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: from-sub\n",
			"charts/sub2/Chart.yaml", sub(""),
			"charts/sub2/templates/cm.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: from-sub2\n")
		wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed, msg, "charts/web/Chart.yaml", 0)
	})
	t.Run("both miss a dependency", func(t *testing.T) {
		files := testHelmFiles(
			"charts/sub/Chart.yaml", sub("dependencies:\n  - name: gone1\n    version: 0.1.0\n"),
			"charts/sub2/Chart.yaml", sub("dependencies:\n  - name: gone2\n    version: 0.1.0\n"))
		for range 5 {
			wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed, msg, "charts/web/Chart.yaml", 0)
		}
	})
}

func TestHelmMissingDependencyLineByName(t *testing.T) {
	const (
		file  = "charts/web/Chart.yaml"
		v1    = "apiVersion: v1\nname: shop\nversion: 0.1.0\n"
		a     = "  - name: a\n    version: 0.1.0\n"
		b     = "  - name: b\n    version: 0.1.0\n"
		chart = "apiVersion: v2\nname: a\nversion: 0.1.0\n"
	)
	cases := map[string]struct {
		chartYAML    string
		requirements string
		line         int
	}{
		"only in requirements.yaml": {v1, "dependencies:\n" + b, 0},
		// requirements.yaml replaces the list Chart.yaml holds.
		"not among the Chart.yaml entries":     {v1 + "dependencies:\n" + a, "dependencies:\n" + b, 0},
		"second entry":                         {v1 + "dependencies:\n" + a + b, "", 7},
		"order differs from requirements.yaml": {v1 + "dependencies:\n" + b + a, "dependencies:\n" + a + b, 5},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			files := testHelmFiles("Chart.yaml", tc.chartYAML, "charts/a/Chart.yaml", chart)
			if tc.requirements != "" {
				files = append(files, testFiles("charts/web/requirements.yaml", tc.requirements)...)
			}
			msg := "chart dependency not in the repository in " + file
			if tc.line > 0 {
				msg += fmt.Sprintf(":%d", tc.line)
			}
			wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRemoteResource, msg, file, tc.line)
		})
	}
}

// wantHelmGoldenObject is the one object of golden whose document holds
// "kind:", for goldens that also hold comment-only documents.
func wantHelmGoldenObject(t *testing.T, golden, dir string, line int) []model.Object {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "helm", golden)) //nolint:gosec // fixture path
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Object
	for _, doc := range strings.Split(string(raw), "---\n# Source: ")[1:] {
		template, text, _ := strings.Cut(doc, "\n")
		if !strings.Contains(text, "kind:") {
			continue
		}
		_, rest, _ := strings.Cut(template, "/")
		file := path.Join(dir, rest)
		// The golden names no namespace; the request's is "default".
		text = strings.Replace(text, "metadata:\n", "metadata:\n  namespace: default\n", 1)
		obj := testutil.Snapshot(t, model.ReadKey{Source: testHelmSource}, file, text).Objects[0]
		obj.Origin = model.Origin{Source: testHelmSource, File: file, Line: line}
		out = append(out, obj)
	}
	if len(out) != 1 {
		t.Fatalf("%s: %d objects, want 1", golden, len(out))
	}
	return out
}

// The cases below pin behaviours the charts' goldens show: the oracle ran
// with --skip-schema-validation, and with --namespace default or team-a.

func TestHelmValuesSchemaIsNotValidated(t *testing.T) {
	// values.yaml gives a string where values.schema.json requires an integer.
	req := testHelmRequest("charts/web", testHelmTree(t, "schema")...)
	for i := range req.Files {
		req.Files[i].Path = "charts/web/" + req.Files[i].Path
	}
	want := wantHelmGolden(t, "schema.golden.yaml", "charts/web", testHelmSource, "default",
		map[string]int{"ConfigMap web-three": 1})
	wantHelmObjects(t, req, want)
}

func TestHelmReleaseNamespace(t *testing.T) {
	cases := map[string]struct {
		namespace, golden, want string
	}{
		"request namespace":  {"team-a", "relns-team-a.golden.yaml", "team-a"},
		"empty is default":   {"", "relns.golden.yaml", "default"},
		"default is default": {"default", "relns.golden.yaml", "default"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := testHelmRequest("", testHelmTree(t, "relns")...)
			req.Namespace = tc.namespace
			want := wantHelmGolden(t, tc.golden, "", testHelmSource, tc.want,
				map[string]int{"ConfigMap web-set": 1, "ConfigMap web-unset": 1})
			wantHelmObjects(t, req, want)
		})
	}
}

func TestHelmReleaseValuesOfAFirstInstall(t *testing.T) {
	req := testHelmRequest("", testHelmTree(t, "release")...)
	want := wantHelmGolden(t, "release.golden.yaml", "", testHelmSource, "default",
		map[string]int{"ConfigMap web-r1-true-false": 1})
	wantHelmObjects(t, req, want)
}

func TestHelmCommentOnlyDocumentsAreSkipped(t *testing.T) {
	// cm.yaml holds a comment on line 1, then comment-only documents around
	// its object, which starts on line 6; gone.yaml renders only a comment.
	req := testHelmRequest("", testHelmTree(t, "comments")...)
	wantHelmObjects(t, req, wantHelmGoldenObject(t, "comments.golden.yaml", "", 6))
}

func TestHelmDefaultIgnoreRule(t *testing.T) {
	// Helm's defaults ignore templates/.?*, so the truncated dot file is not read.
	files := append(testHelmTree(t, "root"), rpc.File{Path: "templates/.notes.yaml", Truncated: true})
	want := wantHelmGolden(t, "root.golden.yaml", "", testHelmSource, "default", map[string]int{"ConfigMap web-root": 2})
	wantHelmObjects(t, testHelmRequest("", files...), want)
}

func TestHelmFailedSortNamesTheFirstTemplateInSortedOrder(t *testing.T) {
	// Both templates are invalid; b is listed first, a sorts first.
	files := []rpc.File{
		{Path: "charts/web/templates/b.yaml", Content: []byte("a: 1\n\tc: 2\n")},
		{Path: "charts/web/templates/a.yaml", Content: []byte(testHelmBadTab)},
		{Path: "charts/web/Chart.yaml", Content: []byte(testHelmChart)},
	}
	const file = "charts/web/templates/a.yaml"
	wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
		"invalid YAML in "+file+":3", file, 3)
}

func TestHelmErrorTokenThatNamesNoTemplate(t *testing.T) {
	// A broken string given to tpl: the CLI's error starts with "template:
	// shop/templates/x.yaml:4:11: executing ..." and carries the inner
	// template's own name "gotpl" after it. The renderer places no location.
	const head = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n"
	cases := map[string]string{
		"tpl syntax error":    head + "  name: {{ tpl \"{{ .Values.a.b }\" . }}\n",
		"tpl execution error": head + "  name: {{ tpl \"{{ .Values.a.b }}\" . }}\n",
	}
	for name, tmpl := range cases {
		t.Run(name, func(t *testing.T) {
			files := testHelmFiles("templates/x.yaml", tmpl)
			wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
				"template error in charts/web", "charts/web", 0)
		})
	}
}
