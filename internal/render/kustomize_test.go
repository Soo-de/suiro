package render

import (
	"bytes"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testKustTree reads testdata/kustomize/<dir> as a repository tree.
func testKustTree(t *testing.T, dir string) []rpc.File {
	t.Helper()
	root := filepath.Join("testdata", "kustomize", dir)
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

func testKustRequest(dir string, files ...rpc.File) rpc.RenderRequest {
	req := testRequest(dir, files...)
	req.Kind = model.RenderKustomize
	return req
}

// testReplaceFile returns files with the content of p changed by f.
func testReplaceFile(t *testing.T, files []rpc.File, p string, f func(string) string) []rpc.File {
	t.Helper()
	out := slices.Clone(files)
	for i := range out {
		if out[i].Path == p {
			out[i].Content = []byte(f(string(out[i].Content)))
			return out
		}
	}
	t.Fatalf("no file %s in the tree", p)
	return nil
}

// testRenamePath returns files with the file at from moved to to.
func testRenamePath(t *testing.T, files []rpc.File, from, to string) []rpc.File {
	t.Helper()
	out := slices.Clone(files)
	for i := range out {
		if out[i].Path == from {
			out[i].Path = to
			return out
		}
	}
	t.Fatalf("no file %s in the tree", from)
	return nil
}

// wantGolden returns the objects of a golden file in golden order, for a
// render of dir with default namespace ns: an object without a namespace
// gets ns unless its kind is in clusterKinds; Origin.File comes from the
// golden's origin annotation as the contract describes; bodies are reduced
// by model.ReduceBody (through testutil.Snapshot) and the annotation is
// dropped.
func wantGolden(t *testing.T, golden, dir, ns string, clusterKinds ...string) []model.Object {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "kustomize", golden)) //nolint:gosec // fixture path
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Object
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		var m map[string]any
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
			t.Fatalf("%s: %v", golden, err)
		}
		if m == nil {
			continue
		}
		meta, _ := m["metadata"].(map[string]any)
		ann, _ := meta["annotations"].(map[string]any)
		origin, _ := ann["config.kubernetes.io/origin"].(string)
		if origin == "" {
			t.Fatalf("%s: object without an origin annotation", golden)
		}
		var o struct {
			Path         string `json:"path"`
			ConfiguredIn string `json:"configuredIn"`
		}
		if err := yaml.Unmarshal([]byte(origin), &o); err != nil {
			t.Fatalf("%s: origin: %v", golden, err)
		}
		file := dir
		switch {
		case o.Path != "":
			file = path.Join(dir, o.Path)
		case o.ConfiguredIn != "":
			file = path.Join(dir, o.ConfiguredIn)
		}
		if file == "" {
			file = "."
		}
		delete(ann, "config.kubernetes.io/origin")
		if len(ann) == 0 {
			delete(meta, "annotations")
		}
		if _, has := meta["namespace"]; !has && !slices.Contains(clusterKinds, m["kind"].(string)) {
			meta["namespace"] = ns
		}
		text, err := yaml.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		s := testutil.Snapshot(t, model.ReadKey{Source: testSource}, file, string(text))
		obj := s.Objects[0]
		obj.Origin = model.Origin{Source: testSource, File: file, Line: 0}
		out = append(out, obj)
	}
	return out
}

func wantKinds(objs []model.Object) []string {
	var out []string
	for _, o := range objs {
		out = append(out, string(o.Kind))
	}
	return out
}

func wantNoWarnings(t *testing.T, res rpc.RenderResult) {
	t.Helper()
	if len(res.Problems) != 0 {
		t.Fatalf("Problems = %+v, want none", res.Problems)
	}
}

// testProdRequest renders apps/prod with the overlay's own namespace as the
// destination, so no namespace-mismatch warning is expected.
func testProdRequest(files ...rpc.File) rpc.RenderRequest {
	req := testKustRequest("apps/prod", files...)
	req.Namespace = "prod"
	return req
}

func TestKustomizeBuildOverlayWithBaseOutsidePath(t *testing.T) {
	files := testKustTree(t, "overlay")
	cluster := []string{"ClusterRole"}
	withOrigins := func(s string) string { return s + "buildMetadata:\n  - originAnnotations\n" }

	t.Run("namespace of the kustomization", func(t *testing.T) {
		res := testRender(t, nil, testProdRequest(files...))
		wantNoWarnings(t, res)
		wantObjectsEqual(t, res.Objects, wantGolden(t, "overlay-prod.golden.yaml", "apps/prod", "default", cluster...))
	})
	t.Run("fixture lists originAnnotations itself", func(t *testing.T) {
		f := testReplaceFile(t, files, "apps/prod/kustomization.yaml", withOrigins)
		res := testRender(t, nil, testProdRequest(f...))
		wantNoWarnings(t, res)
		wantObjectsEqual(t, res.Objects, wantGolden(t, "overlay-prod.golden.yaml", "apps/prod", "default", cluster...))
	})
	t.Run("buildMetadata with other entries", func(t *testing.T) {
		f := testReplaceFile(t, files, "apps/prod/kustomization.yaml", func(s string) string {
			return s + "buildMetadata:\n  - managedByLabel\n"
		})
		res := testRender(t, nil, testProdRequest(f...))
		wantNoWarnings(t, res)
		// managedByLabel adds a label to every object; the golden has none,
		// so only the file of each object is compared.
		want := wantGolden(t, "overlay-prod.golden.yaml", "apps/prod", "default", cluster...)
		if len(res.Objects) != len(want) {
			t.Fatalf("got %v, want %v", testKeys(res.Objects), testKeys(want))
		}
		for i := range want {
			if res.Objects[i].Key != want[i].Key || res.Objects[i].Origin != want[i].Origin {
				t.Errorf("object %d = %s %+v, want %s %+v", i, res.Objects[i].Key, res.Objects[i].Origin, want[i].Key, want[i].Origin)
			}
		}
	})
	t.Run("request namespace differs from the kustomization's", func(t *testing.T) {
		req := testKustRequest("apps/prod", files...)
		req.Namespace = "elsewhere"
		res := testRender(t, nil, req)
		want := wantGolden(t, "overlay-prod.golden.yaml", "apps/prod", "default", cluster...)
		wantObjectsEqual(t, res.Objects, want)
		var namespaced []model.Object
		for _, o := range want {
			if o.Kind != "k8s:rbac.authorization.k8s.io/ClusterRole" {
				namespaced = append(namespaced, o)
			}
		}
		if len(res.Problems) != len(namespaced) {
			t.Fatalf("warnings = %+v, want one per namespaced object (%d)", res.Problems, len(namespaced))
		}
		for i, p := range res.Problems {
			o := namespaced[i]
			if p.Reason != model.ReasonNamespaceMismatch || p.Subject != string(o.Key) {
				t.Errorf("warning %d = %+v, want namespace mismatch for %s", i, p, o.Key)
			}
			if p.Origin == nil || *p.Origin != o.Origin {
				t.Errorf("warning %d origin = %+v, want %+v", i, p.Origin, o.Origin)
			}
			if lv := model.LevelOf(p.Reason); lv != model.LevelWarning {
				t.Errorf("warning %d level = %q, want warning", i, lv)
			}
		}
	})
	t.Run("files in reverse order", func(t *testing.T) {
		rev := slices.Clone(files)
		slices.Reverse(rev)
		res := testRender(t, nil, testProdRequest(rev...))
		wantObjectsEqual(t, res.Objects, wantGolden(t, "overlay-prod.golden.yaml", "apps/prod", "default", cluster...))
	})
	t.Run("request namespace fills objects without one", func(t *testing.T) {
		req := testKustRequest("apps/dev", files...)
		req.Namespace = "team-a"
		res := testRender(t, nil, req)
		wantNoWarnings(t, res)
		want := wantGolden(t, "overlay-dev.golden.yaml", "apps/dev", "team-a", cluster...)
		wantObjectsEqual(t, res.Objects, want)
		for _, o := range res.Objects {
			ns := testBodyNamespace(t, o)
			if o.Kind == "k8s:rbac.authorization.k8s.io/ClusterRole" {
				if ns != "" {
					t.Errorf("cluster-scoped %s has namespace %q", o.Key, ns)
				}
			} else if ns != "team-a" {
				t.Errorf("%s has namespace %q, want team-a", o.Key, ns)
			}
		}
	})
}

func TestKustomizeBuildOrder(t *testing.T) {
	files := testKustTree(t, "order")
	fifo := wantGolden(t, "order-fifo.golden.yaml", "fifo", "default", "Namespace")
	legacy := wantGolden(t, "order-legacy.golden.yaml", "legacy", "default", "Namespace")
	if slices.Equal(wantKinds(fifo), wantKinds(legacy)) && slices.Equal(testKeys(fifo), testKeys(legacy)) {
		t.Fatal("fixture error: both goldens have the same order")
	}
	t.Run("fifo", func(t *testing.T) {
		res := testRender(t, nil, testKustRequest("fifo", files...))
		wantNoWarnings(t, res)
		wantObjectsEqual(t, res.Objects, fifo)
	})
	t.Run("legacy", func(t *testing.T) {
		res := testRender(t, nil, testKustRequest("legacy", files...))
		wantNoWarnings(t, res)
		wantObjectsEqual(t, res.Objects, legacy)
	})
}

func TestKustomizeBuildNamePrefix(t *testing.T) {
	files := testKustTree(t, "prefix")
	want := wantGolden(t, "prefix.golden.yaml", "", "default")
	for _, o := range want {
		if !strings.Contains(string(o.Key), "/ongame-demo") {
			t.Fatalf("fixture error: golden key %s has no \"on\" prefix", o.Key)
		}
	}
	res := testRender(t, nil, testKustRequest("", files...))
	wantNoWarnings(t, res)
	wantObjectsEqual(t, res.Objects, want)
}

// A bare `namePrefix: on` is a YAML 1.1 boolean to kustomize; the oracle's
// build fails on it too, so the render ends as a build failure.
func TestKustomizeErrorsBareNamePrefixOn(t *testing.T) {
	req := testKustApp(
		"app/kustomization.yaml", "namePrefix: on\nresources:\n  - cm.yaml\n",
		"app/cm.yaml", testKustCM)
	wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
		"kustomize build failed in app/kustomization.yaml", testOrigin("app/kustomization.yaml", 0))
}

func TestKustomizeBuildRootAndFileNames(t *testing.T) {
	files := testKustTree(t, "prefix")
	want := wantGolden(t, "prefix.golden.yaml", "", "default")
	for _, tc := range []struct {
		name, path, kustomization string
	}{
		{"empty Path", "", "kustomization.yaml"},
		{"dot Path", ".", "kustomization.yaml"},
		{"kustomization.yml", "", "kustomization.yml"},
		{"Kustomization", "", "Kustomization"},
		{"Kustomization with dot Path", ".", "Kustomization"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := testRenamePath(t, files, "kustomization.yaml", tc.kustomization)
			res := testRender(t, nil, testKustRequest(tc.path, f...))
			wantNoWarnings(t, res)
			wantObjectsEqual(t, res.Objects, want)
		})
	}
	// Two kustomization files in one directory fail as `kustomize build` does
	// ("Found multiple kustomization files"); the oracle's output is noted in
	// ORACLE.md. The Problem names the first by the contract's order.
	for _, other := range []string{"kustomization.yml", "Kustomization"} {
		t.Run("kustomization.yaml and "+other, func(t *testing.T) {
			req := testKustApp(
				"app/kustomization.yaml", "resources:\n  - cm.yaml\n",
				"app/"+other, "resources:\n  - cm.yaml\n",
				"app/cm.yaml", testKustCM)
			wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
				"kustomize build failed in app/kustomization.yaml", testOrigin("app/kustomization.yaml", 0))
		})
	}
	t.Run("kustomization.yml and Kustomization", func(t *testing.T) {
		req := testKustApp(
			"app/kustomization.yml", "resources:\n  - cm.yaml\n",
			"app/Kustomization", "resources:\n  - cm.yaml\n",
			"app/cm.yaml", testKustCM)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in app/kustomization.yml", testOrigin("app/kustomization.yml", 0))
	})
}

func TestKustomizeBuildBuiltinTransformer(t *testing.T) {
	files := testKustTree(t, "transformer")
	want := wantGolden(t, "transformer.golden.yaml", "", "default")
	res := testRender(t, nil, testKustRequest("", files...))
	wantNoWarnings(t, res)
	wantObjectsEqual(t, res.Objects, want)
	// Labels are dropped from a Service body; the effect is in spec.selector.
	var body struct {
		Spec struct {
			Selector map[string]string `json:"selector"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(res.Objects[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Spec.Selector["tier"] != "frontend" {
		t.Errorf("selector = %v, want tier: frontend from the transformer", body.Spec.Selector)
	}
	if strings.Contains(string(res.Objects[0].Body), "labels") {
		t.Errorf("body %s holds labels", res.Objects[0].Body)
	}
}

func TestKustomizeBuildExpectationsAfterObjects(t *testing.T) {
	files := testKustTree(t, "expectations")
	doc := testContent(files, testExpFile)
	if doc == "" {
		t.Fatal("fixture error: no expectations file")
	}
	want := append(wantGolden(t, "expectations.golden.yaml", "app", "default"), wantEntries(t, testExpFile, doc)...)
	res := testRender(t, nil, testKustRequest("app", files...))
	wantNoWarnings(t, res)
	wantObjectsEqual(t, res.Objects, want)
}

// testKustApp builds a Path "app" request from alternating path, content
// arguments.
func testKustApp(pairs ...string) rpc.RenderRequest {
	return testKustRequest("app", testFiles(pairs...)...)
}

const testKustCM = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: game-demo\n"

func TestKustomizeRefusesRemoteResources(t *testing.T) {
	entries := []string{
		"https://github.com/kubernetes-sigs/kustomize/examples/helloWorld?ref=v1.0.6",
		"http://example.com/base",
		"ssh://git@example.com/org/repo.git",
		"file:///etc/kustomize/base",
		"git::https://example.com/org/repo.git//base",
		"GIT::https://example.com/org/repo.git",
		"HTTPS://example.com/base",
		"git@github.com:org/repo",
		"github.com/org/repo/x?ref=v1",
		"GitHub.com/org/repo/x",
		"github.com:org/repo",
	}
	for _, entry := range entries {
		for _, field := range []string{"resources", "bases", "components"} {
			t.Run(field+" "+entry, func(t *testing.T) {
				// The entry is on line 2 of the top kustomization.
				req := testKustApp("app/kustomization.yaml", field+":\n  - \""+entry+"\"\n")
				wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
					"remote resource in app/kustomization.yaml:2", testOrigin("app/kustomization.yaml", 2))
			})
		}
		t.Run("inside a base "+entry, func(t *testing.T) {
			req := testKustApp(
				"app/kustomization.yaml", "resources:\n  - ../base\n",
				"base/kustomization.yaml", "resources:\n  - cm.yaml\n  - \""+entry+"\"\n",
				"base/cm.yaml", testKustCM)
			wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
				"remote resource in base/kustomization.yaml:3", testOrigin("base/kustomization.yaml", 3))
		})
	}
}

func TestKustomizeRefusesRemoteDepthFirst(t *testing.T) {
	t.Run("first base in file order wins", func(t *testing.T) {
		req := testKustApp(
			"app/kustomization.yaml", "resources:\n  - ../a\n  - ../b\n",
			"a/kustomization.yaml", "resources:\n  - https://example.com/a\n",
			"b/kustomization.yaml", "resources:\n  - https://example.com/b\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in a/kustomization.yaml:2", testOrigin("a/kustomization.yaml", 2))
	})
	t.Run("two levels down", func(t *testing.T) {
		req := testKustApp(
			"app/kustomization.yaml", "resources:\n  - ../mid\n",
			"mid/kustomization.yaml", "resources:\n  - ../leaf\n",
			"leaf/kustomization.yaml", "# note\nresources:\n  - https://example.com/leaf\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in leaf/kustomization.yaml:3", testOrigin("leaf/kustomization.yaml", 3))
	})
	t.Run("a cycle ends the scan", func(t *testing.T) {
		req := testKustApp(
			"app/kustomization.yaml", "resources:\n  - ../b\n",
			"b/kustomization.yaml", "resources:\n  - ../app\n  - https://example.com/b\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in b/kustomization.yaml:3", testOrigin("b/kustomization.yaml", 3))
	})
	t.Run("a cycle without findings fails the build", func(t *testing.T) {
		req := testKustApp(
			"app/kustomization.yaml", "resources:\n  - ../b\n",
			"b/kustomization.yaml", "resources:\n  - ../app\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in app/kustomization.yaml", testOrigin("app/kustomization.yaml", 0))
	})
}

func TestKustomizeRefusesHelmInflation(t *testing.T) {
	const want = "Helm inflation in kustomize"
	const file = "app/kustomization.yaml"
	for _, tc := range []struct{ name, kustomization string }{
		// The key is on line 3 in each.
		{"helmCharts", "resources:\n  - cm.yaml\nhelmCharts:\n  - name: minecraft\n    repo: https://itzg.github.io/minecraft-server-charts\n"},
		{"helmGlobals", "resources:\n  - cm.yaml\nhelmGlobals:\n  chartHome: charts\n"},
		{"helmChartInflationGenerator", "resources:\n  - cm.yaml\nhelmChartInflationGenerator:\n  - chartName: minecraft\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := testKustApp(file, tc.kustomization, "app/cm.yaml", testKustCM)
			wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource, want+" in "+file+":3", testOrigin(file, 3))
		})
	}
	t.Run("inside a base", func(t *testing.T) {
		req := testKustApp(
			file, "resources:\n  - ../base\n",
			"base/kustomization.yaml", "helmCharts:\n  - name: minecraft\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			want+" in base/kustomization.yaml:1", testOrigin("base/kustomization.yaml", 1))
	})
}

func TestKustomizeRefusesConfigs(t *testing.T) {
	const file = "app/kustomization.yaml"
	const helm = "apiVersion: builtin\nkind: HelmChartInflationGenerator\nmetadata:\n  name: x\nname: minecraft\n"
	fn := func(annotation string) string {
		return "apiVersion: builtin\nkind: ConfigMapGenerator\nmetadata:\n  name: x\n  annotations:\n    " + annotation +
			": |\n      container:\n        image: example.com/fn\n"
	}
	const plugin = "apiVersion: example.com/v1\nkind: ChartInflator\nmetadata:\n  name: x\n"
	docs := []struct {
		name, doc, message string
	}{
		{"builtin Helm inflation", helm, "Helm inflation in kustomize"},
		{"function annotation", fn("config.kubernetes.io/function"), "kustomize function"},
		{"function annotation, other domain", fn("config.k8s.io/function"), "kustomize function"},
		{"non-builtin apiVersion", plugin, "kustomize plugin"},
	}
	for _, field := range []string{"generators", "transformers", "validators"} {
		for _, d := range docs {
			t.Run(field+" local file "+d.name, func(t *testing.T) {
				req := testKustApp(file, field+":\n  - cfg.yaml\n", "app/cfg.yaml", d.doc)
				wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
					d.message+" in app/cfg.yaml:1", testOrigin("app/cfg.yaml", 1))
			})
			t.Run(field+" inline "+d.name, func(t *testing.T) {
				// The entry "- |-" is on line 3 of the kustomization below.
				inline := "    " + strings.ReplaceAll(strings.TrimSuffix(d.doc, "\n"), "\n", "\n    ") + "\n"
				req := testKustApp(file, "resources:\n  - cm.yaml\n"+field+":\n  - |-\n"+inline, "app/cm.yaml", testKustCM)
				wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
					d.message+" in "+file+":4", testOrigin(file, 4))
			})
		}
	}
	t.Run("second document of a local file", func(t *testing.T) {
		// The offending document starts on line 8, after the separator.
		cfg := "apiVersion: builtin\nkind: LabelTransformer\nmetadata:\n  name: a\nlabels:\n  x: y\n---\n" + plugin
		req := testKustApp(file, "transformers:\n  - cfg.yaml\n", "app/cfg.yaml", cfg)
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"kustomize plugin in app/cfg.yaml:8", testOrigin("app/cfg.yaml", 8))
	})
	t.Run("directory entry is scanned for remote references", func(t *testing.T) {
		req := testKustApp(
			file, "generators:\n  - ../gens\n",
			"gens/kustomization.yaml", "resources:\n  - https://example.com/gen\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in gens/kustomization.yaml:2", testOrigin("gens/kustomization.yaml", 2))
	})
}

func TestKustomizeRefusesNetworkFromThePatchPath(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: game-demo\ndata:\n  a: b\n"))
	}))
	defer srv.Close()
	// The pre-scan does not look at patches; the worker's network guard
	// stops the load and the renderer reports it as a remote resource.
	req := testKustApp(
		"app/kustomization.yaml", "resources:\n  - cm.yaml\npatches:\n  - path: "+srv.URL+"/p.yaml\n",
		"app/cm.yaml", testKustCM)
	wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
		"remote resource in app/kustomization.yaml", testOrigin("app/kustomization.yaml", 0))
	if n := hits.Load(); n != 0 {
		t.Errorf("the server saw %d requests, want none", n)
	}
}

func TestKustomizeRefusesTruncatedFiles(t *testing.T) {
	trunc := func(p string) rpc.File { return rpc.File{Path: p, Truncated: true} }
	const kfile = "app/kustomization.yaml"
	wantTruncated := func(t *testing.T, req rpc.RenderRequest, file string) {
		t.Helper()
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderLimit,
			"file sent truncated in "+file, testOrigin(file, 0))
	}
	patch := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: game-demo\ndata:\n  a: b\n"
	t.Run("control: nothing truncated", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - cm.yaml\npatches:\n  - path: p.yaml\n", "app/cm.yaml", testKustCM, "app/p.yaml", patch)
		res := testRender(t, nil, req)
		wantNoWarnings(t, res)
		if len(res.Objects) != 1 {
			t.Fatalf("objects = %v, want one", testKeys(res.Objects))
		}
	})
	t.Run("resource", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - cm.yaml\n")
		req.Files = append(req.Files, trunc("app/cm.yaml"))
		wantTruncated(t, req, "app/cm.yaml")
	})
	t.Run("patch", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - cm.yaml\npatches:\n  - path: p.yaml\n", "app/cm.yaml", testKustCM)
		req.Files = append(req.Files, trunc("app/p.yaml"))
		wantTruncated(t, req, "app/p.yaml")
	})
	t.Run("file read for a generator", func(t *testing.T) {
		req := testKustApp(kfile, "configMapGenerator:\n  - name: cfg\n    files:\n      - data.txt\n")
		req.Files = append(req.Files, trunc("app/data.txt"))
		wantTruncated(t, req, "app/data.txt")
	})
	t.Run("base kustomization", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - ../base\n")
		req.Files = append(req.Files, trunc("base/kustomization.yaml"))
		wantTruncated(t, req, "base/kustomization.yaml")
	})
	t.Run("top kustomization", func(t *testing.T) {
		req := testKustApp("app/cm.yaml", testKustCM)
		req.Files = append(req.Files, trunc(kfile))
		wantTruncated(t, req, kfile)
	})
	t.Run("file the build never reads", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - cm.yaml\n", "app/cm.yaml", testKustCM)
		req.Files = append(req.Files, trunc("app/unused.yaml"), trunc("other/big.yaml"), trunc("base/kustomization.yaml"))
		res := testRender(t, nil, req)
		wantNoWarnings(t, res)
		if len(res.Objects) != 1 {
			t.Errorf("objects = %v, want one", testKeys(res.Objects))
		}
	})
}

// testKustLog is a log sink safe for the writers of several goroutines.
type testKustLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *testKustLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *testKustLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestKustomizeErrors(t *testing.T) {
	const kfile = "app/kustomization.yaml"
	t.Run("missing local resource", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - missing.yaml\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in "+kfile, testOrigin(kfile, 0))
	})
	t.Run("no kustomization file", func(t *testing.T) {
		req := testKustApp("app/cm.yaml", testKustCM)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"no kustomization file in app", testOrigin("app", 0))
	})
	t.Run("kustomization one directory up is not found", func(t *testing.T) {
		req := testKustApp("kustomization.yaml", "resources:\n  - app/cm.yaml\n", "app/cm.yaml", testKustCM)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"no kustomization file in app", testOrigin("app", 0))
	})
	for _, p := range []string{"", "."} {
		t.Run("no kustomization file at the root, Path "+p, func(t *testing.T) {
			req := testKustRequest(p, testFiles("cm.yaml", testKustCM)...)
			wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
				"no kustomization file in .", testOrigin(".", 0))
		})
	}
	t.Run("YAML error in the top kustomization", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - cm.yaml\nbad: x: y\n", "app/cm.yaml", testKustCM)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"invalid YAML in "+kfile+":3", testOrigin(kfile, 3))
	})
	t.Run("YAML error in a base kustomization", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - ../base\n", "base/kustomization.yaml", "# note\na: b: c\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"invalid YAML in base/kustomization.yaml:2", testOrigin("base/kustomization.yaml", 2))
	})
	t.Run("an unknown kustomization field", func(t *testing.T) {
		// Not a pre-scan finding: the build rejects it, with the fixed text.
		req := testKustApp(kfile, "resources:\n  - cm.yaml\nnotAField: x\n", "app/cm.yaml", testKustCM)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in "+kfile, testOrigin(kfile, 0))
	})
	t.Run("the same resource twice", func(t *testing.T) {
		// Kustomize itself refuses two resources with one id.
		req := testKustApp(kfile, "resources:\n  - a.yaml\n  - b.yaml\n", "app/a.yaml", testKustCM, "app/b.yaml", testKustCM)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in "+kfile, testOrigin(kfile, 0))
	})
	t.Run("no kustomize error text in the result or the log", func(t *testing.T) {
		const token = "PLANTEDTOKEN"
		var logs testKustLog
		mod := func(o *Options) {
			o.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		}
		cases := map[string]rpc.RenderRequest{
			"missing resource": testKustApp(kfile, "resources:\n  - "+token+"-missing.yaml\n"),
			"missing base":     testKustApp(kfile, "resources:\n  - ../"+token+"-base\n"),
			"unknown field":    testKustApp(kfile, "resources:\n  - cm.yaml\n"+token+"Field: x\n", "app/cm.yaml", testKustCM),
			"bad patch":        testKustApp(kfile, "resources:\n  - cm.yaml\npatches:\n  - path: "+token+"-p.yaml\n", "app/cm.yaml", testKustCM),
		}
		for name, req := range cases {
			res := testRender(t, mod, req)
			if res.Objects != nil || len(res.Problems) != 1 {
				t.Fatalf("%s: result = %+v, want exactly one problem", name, res)
			}
			if p := res.Problems[0]; p.Reason != model.ReasonRenderFailed || p.Message != "kustomize build failed in "+kfile {
				t.Errorf("%s: problem = %+v, want render-failed %q", name, p, "kustomize build failed in "+kfile)
			}
			if out := fmt.Sprintf("%+v", res); strings.Contains(out, token) {
				t.Errorf("%s: result holds the token: %s", name, out)
			}
		}
		if strings.Contains(logs.String(), token) {
			t.Errorf("log holds the token:\n%.2000s", logs.String())
		}
	})
}

// Round 3: the pre-scan reads a kustomization as the library does. Each form
// below was checked against the oracle with a local entry (for example
// `Resources: [cm.yaml]` builds cm.yaml); a remote entry is not run through
// the oracle because it would try the network.
func TestKustomizeRefusesFormsTheLibraryReads(t *testing.T) {
	const file = "app/kustomization.yaml"
	const remote = "https://example.com/org/repo"
	wantRemote := func(t *testing.T, req rpc.RenderRequest, message string, line int) {
		t.Helper()
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			message+" in "+file+":"+strconv.Itoa(line), testOrigin(file, line))
	}
	for _, tc := range []struct {
		name, kustomization string
		line                int
	}{
		{"Resources key", "Resources:\n  - \"" + remote + "\"\n", 2},
		{"RESOURCES key", "RESOURCES:\n  - \"" + remote + "\"\n", 2},
		{"alias to an anchored scalar", "namePrefix: &p \"" + remote + "\"\nresources:\n  - *p\n", 1},
		{"alias to an anchor in the same list", "resources:\n  - &r \"" + remote + "\"\ncomponents:\n  - *r\n", 2},
		{"merge key with a mapping", "namespace: foo\n<<:\n  resources:\n    - \"" + remote + "\"\n", 4},
		{"merge key with an anchored mapping", "namespace: foo\n<<: &m\n  resources:\n    - \"" + remote + "\"\n", 4},
		{"merge key with a flow mapping", "namespace: foo\n<<: {resources: [\"" + remote + "\"]}\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantRemote(t, testKustApp(file, tc.kustomization), "remote resource", tc.line)
		})
	}
	t.Run("HelmCharts key", func(t *testing.T) {
		req := testKustApp(file, "resources:\n  - cm.yaml\nHelmCharts:\n  - name: minecraft\n", "app/cm.yaml", testKustCM)
		wantRemote(t, req, "Helm inflation in kustomize", 3)
	})
	t.Run("Generators key with an inline function config", func(t *testing.T) {
		inline := "  - |-\n    apiVersion: builtin\n    kind: ConfigMapGenerator\n    metadata:\n      name: x\n      annotations:\n" +
			"        config.kubernetes.io/function: |\n          container:\n            image: example.com/fn\n"
		req := testKustApp(file, "resources:\n  - cm.yaml\nGenerators:\n"+inline, "app/cm.yaml", testKustCM)
		wantRemote(t, req, "kustomize function", 4)
	})
}

func TestKustomizeRefusesRemoteConfigEntries(t *testing.T) {
	const file = "app/kustomization.yaml"
	for _, tc := range []struct{ field, entry string }{
		{"generators", "https://example.com/org/gen.yaml"},
		{"transformers", "git@github.com:org/repo"},
		{"validators", "github.com/org/repo/x?ref=v1"},
		{"generators", "git::https://example.com/org/repo.git//gen"},
		{"transformers", "ssh://git@example.com/org/repo.git"},
		{"validators", "file:///etc/kustomize/validate"},
	} {
		t.Run(tc.field+" "+tc.entry, func(t *testing.T) {
			req := testKustApp(file, tc.field+":\n  - \""+tc.entry+"\"\n")
			wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
				"remote resource in "+file+":2", testOrigin(file, 2))
		})
	}
	// A directory entry of a config field is scanned for remote references,
	// including its own generators, transformers and validators.
	for _, field := range []string{"generators", "transformers", "validators"} {
		for _, inner := range []string{"resources", "generators", "transformers", "validators"} {
			t.Run(field+" directory with remote "+inner, func(t *testing.T) {
				req := testKustApp(
					file, field+":\n  - ../gens\n",
					"gens/kustomization.yaml", inner+":\n  - \"https://example.com/org/repo\"\n")
				wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
					"remote resource in gens/kustomization.yaml:2", testOrigin("gens/kustomization.yaml", 2))
			})
		}
	}
	t.Run("directory entry two levels down", func(t *testing.T) {
		req := testKustApp(
			file, "generators:\n  - ../gens\n",
			"gens/kustomization.yaml", "generators:\n  - ../inner\n",
			"inner/kustomization.yaml", "# note\ntransformers:\n  - \"https://example.com/org/repo\"\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in inner/kustomization.yaml:3", testOrigin("inner/kustomization.yaml", 3))
	})
}

func TestKustomizeRefusesMoreRemoteForms(t *testing.T) {
	const file = "app/kustomization.yaml"
	for _, entry := range []string{
		"GitHub.com:org/repo",
		"git+ssh://host/org/repo",
		"Git-User@host:org/repo",
	} {
		for _, field := range []string{"resources", "bases", "components", "generators"} {
			t.Run(field+" "+entry, func(t *testing.T) {
				req := testKustApp(file, field+":\n  - \""+entry+"\"\n")
				wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
					"remote resource in "+file+":2", testOrigin(file, 2))
			})
		}
	}
}

// The request's files sit under one fixed directory, not at the filesystem
// root, so a path that would leave the repository finds nothing.
func TestKustomizeErrorsPathsPastTheRoot(t *testing.T) {
	t.Run("root kustomization listing a file above the root", func(t *testing.T) {
		req := testKustRequest("",
			testFiles("kustomization.yaml", "resources:\n  - ../cm.yaml\n", "cm.yaml", testKustCM)...)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in kustomization.yaml", testOrigin("kustomization.yaml", 0))
	})
	t.Run("base two levels up leaves the repository", func(t *testing.T) {
		req := testKustApp(
			"app/kustomization.yaml", "resources:\n  - ../../base\n",
			"base/kustomization.yaml", "resources:\n  - https://example.com/org/repo\n")
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in app/kustomization.yaml", testOrigin("app/kustomization.yaml", 0))
	})
}

// The oracle refuses the same: a file outside the kustomization root.
func TestKustomizeErrorsLoadRestrictions(t *testing.T) {
	req := testKustApp(
		"app/kustomization.yaml", "resources:\n  - ../cm.yaml\n",
		"cm.yaml", testKustCM)
	wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
		"kustomize build failed in app/kustomization.yaml", testOrigin("app/kustomization.yaml", 0))
}

// The scan reads a directory entry of generators for remote references only,
// so a non-builtin config listed as a resource there reaches the build, which
// refuses plugins (the oracle's build fails on it: "external plugins disabled").
func TestKustomizeRefusesPluginBackstop(t *testing.T) {
	req := testKustApp(
		"app/kustomization.yaml", "generators:\n  - ../gens\n",
		"gens/kustomization.yaml", "resources:\n  - plugin.yaml\n",
		"gens/plugin.yaml", "apiVersion: example.com/v1\nkind: ChartInflator\nmetadata:\n  name: x\n")
	wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
		"kustomize plugin in app/kustomization.yaml", testOrigin("app/kustomization.yaml", 0))
}

func TestKustomizeRefusesTruncatedFilesRound3(t *testing.T) {
	const kfile = "app/kustomization.yaml"
	t.Run("empty resource read while the build would succeed", func(t *testing.T) {
		// Intact, the same tree builds (the oracle does).
		files := testFiles(kfile, "resources:\n  - cm.yaml\n  - empty.yaml\n", "app/cm.yaml", testKustCM, "app/empty.yaml", "")
		res := testRender(t, nil, testKustRequest("app", files...))
		wantNoWarnings(t, res)
		if len(res.Objects) != 1 {
			t.Fatalf("control: objects = %v, want one", testKeys(res.Objects))
		}
		req := testKustApp(kfile, "resources:\n  - cm.yaml\n  - empty.yaml\n", "app/cm.yaml", testKustCM)
		req.Files = append(req.Files, rpc.File{Path: "app/empty.yaml", Truncated: true})
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderLimit,
			"file sent truncated in app/empty.yaml", testOrigin("app/empty.yaml", 0))
	})
	t.Run("truncated base kustomization before a remote entry", func(t *testing.T) {
		req := testKustApp(kfile, "resources:\n  - ../base\n  - https://example.com/org/repo\n")
		req.Files = append(req.Files, rpc.File{Path: "base/kustomization.yaml", Truncated: true})
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderLimit,
			"file sent truncated in base/kustomization.yaml", testOrigin("base/kustomization.yaml", 0))
	})
}

// Round 4: the tree's root directory cannot be named. A path that climbs past
// the repository or is absolute finds nothing, as on a checkout, so the build
// fails whatever the files hold (the oracle refuses a path that leaves the
// kustomization root or the repository too).
func TestKustomizeErrorsUnnameableRoot(t *testing.T) {
	const appFile = "app/kustomization.yaml"
	wantBuildFailed := func(t *testing.T, req rpc.RenderRequest, file string) {
		t.Helper()
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in "+file, testOrigin(file, 0))
	}
	t.Run("climbing to the root and re-entering a directory", func(t *testing.T) {
		wantBuildFailed(t, testKustApp(
			appFile, "resources:\n  - ../../repo/base\n",
			"base/kustomization.yaml", "resources:\n  - cm.yaml\n",
			"base/cm.yaml", testKustCM), appFile)
	})
	t.Run("climbing to the root and re-entering a remote entry", func(t *testing.T) {
		wantBuildFailed(t, testKustApp(
			appFile, "resources:\n  - ../../repo/base\n",
			"base/kustomization.yaml", "resources:\n  - https://example.com/org/repo\n"), appFile)
	})
	t.Run("absolute path through the fixed root name", func(t *testing.T) {
		wantBuildFailed(t, testKustApp(
			appFile, "resources:\n  - /repo/app/cm.yaml\n",
			"app/cm.yaml", testKustCM), appFile)
	})
	t.Run("absolute repository path", func(t *testing.T) {
		wantBuildFailed(t, testKustApp(
			appFile, "resources:\n  - /app/cm.yaml\n",
			"app/cm.yaml", testKustCM), appFile)
	})
	t.Run("absolute path at the repository root", func(t *testing.T) {
		req := testKustRequest("",
			testFiles("kustomization.yaml", "resources:\n  - /cm.yaml\n", "cm.yaml", testKustCM)...)
		wantBuildFailed(t, req, "kustomization.yaml")
	})
}

// An absolute config entry cannot be found by the library, so the render
// ends as a Problem; which one is not pinned here.
func TestKustomizeErrorsAbsoluteConfigEntry(t *testing.T) {
	req := testKustApp(
		"app/kustomization.yaml", "generators:\n  - /app/gen.yaml\n",
		"app/gen.yaml", "apiVersion: example.com/v1\nkind: Gen\nmetadata:\n  name: g\n")
	res := testRender(t, nil, req)
	if len(res.Objects) != 0 {
		t.Errorf("Objects = %v, want none", testKeys(res.Objects))
	}
	if len(res.Problems) != 1 {
		t.Fatalf("Problems = %+v, want exactly one", res.Problems)
	}
}

// A directory reached through a generators entry is scanned for remote
// references only, one reached through resources fully; the finding must not
// depend on which entry comes first (the oracle accepts ../shared under both).
func TestKustomizeRefusesVisitOrder(t *testing.T) {
	const shared = "shared/kustomization.yaml"
	const helm = "namespace: foo\nhelmCharts:\n  - name: minecraft\n"
	for _, tc := range []struct{ name, top string }{
		{"generators then resources", "generators:\n  - ../shared\nresources:\n  - ../shared\n"},
		{"resources then generators", "resources:\n  - ../shared\ngenerators:\n  - ../shared\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := testKustApp("app/kustomization.yaml", tc.top, shared, helm)
			wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
				"Helm inflation in kustomize in "+shared+":2", testOrigin(shared, 2))
		})
	}
}

// The line of a field's key, and the order of findings, come from the
// top-level keys, never from keys nested in a value.
func TestKustomizeRefusesNestedKeys(t *testing.T) {
	const file = "app/kustomization.yaml"
	req := testKustApp(
		file, "commonAnnotations:\n  helmCharts: x\nresources:\n  - cm.yaml\nHelmCharts:\n  - name: minecraft\n",
		"app/cm.yaml", testKustCM)
	wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
		"Helm inflation in kustomize in "+file+":5", testOrigin(file, 5))
}

func TestKustomizeRefusesFlowConfigEntry(t *testing.T) {
	const file = "app/kustomization.yaml"
	const flow = "{apiVersion: example.com/v1, kind: G, metadata: {name: g}}"
	for name, entry := range map[string]string{"single quoted": "'" + flow + "'", "double quoted": `"` + flow + `"`} {
		t.Run(name, func(t *testing.T) {
			req := testKustApp(file, "resources:\n  - cm.yaml\ngenerators:\n  - "+entry+"\n",
				"app/cm.yaml", testKustCM)
			wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
				"kustomize plugin in "+file+":4", testOrigin(file, 4))
		})
	}
	t.Run("unquoted", func(t *testing.T) {
		req := testKustApp(file, "resources:\n  - cm.yaml\ngenerators:\n  - "+flow+"\n",
			"app/cm.yaml", testKustCM)
		wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			"kustomize build failed in "+file, testOrigin(file, 0))
	})
}

// Round 5: the scan follows every local entry that resolves inside the root,
// whatever chain it is on, because the library walks fields in its own order.
// In the first two trees the library reaches lib first (bases are appended
// after resources, components are built after resources): with a local entry
// it fails on lib's content, with the remote entry it would reach the git
// clone path. In the third tree it fails with "cycle detected". Either way the
// build fails; the refusal that is named tells the remote entry apart.
func TestKustomizeRefusesSupersetScan(t *testing.T) {
	const remoteLib = "resources:\n  - github.com/org/repo//x?ref=v1\n"
	t.Run("bases then resources", func(t *testing.T) {
		// lib/x -> d -> lib: lib is above lib/x, which is on the chain.
		req := testKustApp(
			"app/kustomization.yaml", "bases:\n  - ../lib/x\nresources:\n  - ../d\n",
			"lib/x/kustomization.yaml", "resources:\n  - ../../d\n",
			"d/kustomization.yaml", "resources:\n  - ../lib\n",
			"lib/kustomization.yaml", remoteLib)
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in lib/kustomization.yaml:2", testOrigin("lib/kustomization.yaml", 2))
	})
	t.Run("components then resources", func(t *testing.T) {
		req := testKustApp(
			"app/kustomization.yaml", "components:\n  - ../lib/x\nresources:\n  - ../d\n",
			"lib/x/kustomization.yaml", "apiVersion: kustomize.config.k8s.io/v1alpha1\nkind: Component\nresources:\n  - ../../d\n",
			"d/kustomization.yaml", "resources:\n  - ../lib\n",
			"lib/kustomization.yaml", remoteLib)
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in lib/kustomization.yaml:2", testOrigin("lib/kustomization.yaml", 2))
	})
	t.Run("directory the library refuses as above the chain", func(t *testing.T) {
		// app -> b -> the repository root: the root is above app and b.
		req := testKustApp(
			"app/kustomization.yaml", "resources:\n  - ../b\n",
			"b/kustomization.yaml", "resources:\n  - ..\n",
			"kustomization.yaml", remoteLib)
		wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
			"remote resource in kustomization.yaml:2", testOrigin("kustomization.yaml", 2))
	})
}

func TestKustomizeRenderIsDeterministic(t *testing.T) {
	for name, req := range map[string]rpc.RenderRequest{
		"objects": testKustApp("app/kustomization.yaml", "resources:\n  - cm.yaml\n", "app/cm.yaml", testKustCM),
		"problem": testKustApp(
			"app/kustomization.yaml", "bases:\n  - ../lib/x\nresources:\n  - ../d\n",
			"lib/x/kustomization.yaml", "resources:\n  - ../../d\n",
			"d/kustomization.yaml", "resources:\n  - ../lib\n",
			"lib/kustomization.yaml", "resources:\n  - github.com/org/repo//x?ref=v1\n"),
		"two findings": testKustApp(
			"app/kustomization.yaml", "resources:\n  - ../a\n  - ../b\n",
			"a/kustomization.yaml", "resources:\n  - https://example.com/a\n",
			"b/kustomization.yaml", "resources:\n  - https://example.com/b\n"),
	} {
		t.Run(name, func(t *testing.T) {
			first := testRender(t, nil, req)
			second := testRender(t, nil, req)
			if !reflect.DeepEqual(first, second) {
				t.Errorf("results differ:\n%+v\n%+v", first, second)
			}
			if name == "two findings" {
				wantProblem(t, first, model.ReasonRemoteResource,
					"remote resource in a/kustomization.yaml:2", testOrigin("a/kustomization.yaml", 2))
			}
		})
	}
}

// The library reads a mapping merged with `<<` (the oracle refuses the merged
// helmCharts as inflation), so the line is that of the merged key.
func TestKustomizeRefusesMergedKeyLine(t *testing.T) {
	const file = "app/kustomization.yaml"
	req := testKustApp(file, "namespace: x\n<<:\n  helmCharts:\n    - name: minecraft\n")
	wantProblem(t, testRender(t, nil, req), model.ReasonRemoteResource,
		"Helm inflation in kustomize in "+file+":3", testOrigin(file, 3))
}
