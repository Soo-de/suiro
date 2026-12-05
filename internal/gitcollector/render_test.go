package gitcollector

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/render"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Sources: rpc.Renderer contract (rpc/renderer.go) for what a request holds
// and what the renderer does with truncated files; the trees are the
// Kubernetes, kustomize and Helm layouts the renderer's own tests use.

const (
	testPNG = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00"

	testNetworkPolicy = `apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-web
  namespace: default
spec:
  podSelector:
    matchLabels:
      app: web
  policyTypes:
    - Ingress
  ingress:
    - from:
        - podSelector:
            matchLabels:
              app: gateway
`

	testService = `apiVersion: v1
kind: Service
metadata:
  name: web
  namespace: default
spec:
  selector:
    app: web
  ports:
    - port: 80
`

	testConfigMap = `apiVersion: v1
kind: ConfigMap
metadata:
  name: cfg
  namespace: default
data:
  mode: base
`
)

// testChartArchive packages a small subchart as helm package would.
func testChartArchive(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, f := range []struct{ name, body string }{
		{"sub/Chart.yaml", "apiVersion: v2\nname: sub\nversion: 0.1.0\n"},
		{"sub/templates/svc.yaml", "apiVersion: v1\nkind: Service\nmetadata:\n  name: {{ .Release.Name }}-sub\nspec:\n  ports:\n    - port: 8080\n"},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// testCase is one tree both read from a tarball and sent directly.
type testCase struct {
	tree  *fakeTree
	src   model.Source
	files []rpc.File // the same tree as the collector must send it
}

func testPlainCase() testCase {
	src := testSource("app")
	return testCase{
		tree: fakeNewTree().
			file("app/np.yaml", testNetworkPolicy).
			link("app/svc.yaml", "../shared/svc.yaml").
			file("shared/svc.yaml", testService).
			file("docs/logo.png", testPNG),
		src: src,
		files: []rpc.File{
			{Path: "app/np.yaml", Content: []byte(testNetworkPolicy)},
			{Path: "app/svc.yaml", Content: []byte(testService)},
			{Path: "docs/logo.png", Truncated: true},
			{Path: "shared/svc.yaml", Content: []byte(testService)},
		},
	}
}

func testKustomizeCase() testCase {
	src := testSource("overlays/prod")
	src.Git.Render = model.RenderKustomize
	const base = "resources:\n  - cm.yaml\n"
	const overlay = "resources:\n  - ../../base\nnamePrefix: prod-\n"
	return testCase{
		tree: fakeNewTree().
			file("base/kustomization.yaml", base).
			file("base/cm.yaml", testConfigMap).
			file("overlays/prod/kustomization.yaml", overlay).
			file("docs/logo.png", testPNG),
		src: src,
		files: []rpc.File{
			{Path: "base/cm.yaml", Content: []byte(testConfigMap)},
			{Path: "base/kustomization.yaml", Content: []byte(base)},
			{Path: "docs/logo.png", Truncated: true},
			{Path: "overlays/prod/kustomization.yaml", Content: []byte(overlay)},
		},
	}
}

func testHelmCase(t *testing.T) testCase {
	t.Helper()
	const (
		chart  = "apiVersion: v2\nname: web\nversion: 0.1.0\ndependencies:\n  - name: sub\n    version: 0.1.0\n"
		values = "greeting: hello\n"
		cm     = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-cfg\ndata:\n  greeting: {{ .Values.greeting }}\n"
	)
	sub := testChartArchive(t)
	src := testSource("charts/web")
	src.Git.Render = model.RenderHelm
	src.Git.Helm = &model.HelmSource{ReleaseName: "web"}
	return testCase{
		tree: fakeNewTree().
			file("charts/web/Chart.yaml", chart).
			file("charts/web/values.yaml", values).
			file("charts/web/templates/cm.yaml", cm).
			file("charts/web/charts/sub-0.1.0.tgz", sub).
			file("docs/logo.png", testPNG),
		src: src,
		files: []rpc.File{
			{Path: "charts/web/Chart.yaml", Content: []byte(chart)},
			{Path: "charts/web/charts/sub-0.1.0.tgz", Content: []byte(sub)},
			{Path: "charts/web/templates/cm.yaml", Content: []byte(cm)},
			{Path: "charts/web/values.yaml", Content: []byte(values)},
			{Path: "docs/logo.png", Truncated: true},
		},
	}
}

// testObjectsOf sorts a render result's objects by key, as a snapshot does.
func testObjectsOf(res rpc.RenderResult) []model.Object {
	out := slices.Clone(res.Objects)
	slices.SortFunc(out, func(a, b model.Object) int { return testCompareKeys(a.Key, b.Key) })
	return out
}

// testEnvWithService reads through the real renderer and keeps the request it got.
func testEnvWithService(t *testing.T, tree *fakeTree) (*testEnv, *render.Service) {
	t.Helper()
	svc := testRenderService(t)
	e := testNewEnv(t, tree)
	e.renderer.fn = svc.Render
	return e, svc
}

func TestInProcessMatchesDirectRender(t *testing.T) {
	cases := map[string]testCase{
		"plain":     testPlainCase(),
		"kustomize": testKustomizeCase(),
		"helm":      testHelmCase(t),
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e, svc := testEnvWithService(t, tc.tree)
			snap := e.mustRead(tc.src)
			testEnvelope(t, snap, e.gh.sha)
			req := testRendered(t, e)
			testSameFiles(t, req.Files, tc.files)

			direct, err := svc.Render(context.Background(), rpc.RenderRequest{
				Source: tc.src.ID, Kind: tc.src.Git.Render, Path: tc.src.Git.Path,
				Namespace: tc.src.Git.Namespace, Helm: tc.src.Git.Helm, Files: tc.files,
			})
			if err != nil {
				t.Fatalf("direct Render: %v", err)
			}
			if len(direct.Objects) == 0 {
				t.Fatalf("the direct render made no objects; problems %s", testFmtProblems(direct.Problems))
			}
			if len(direct.Problems) != 0 || len(snap.Problems) != 0 {
				t.Fatalf("problems: direct %s, collector %s", testFmtProblems(direct.Problems), testFmtProblems(snap.Problems))
			}
			if want := testObjectsOf(direct); !reflect.DeepEqual(snap.Objects, want) {
				t.Errorf("objects differ:\n got %+v\nwant %+v", snap.Objects, want)
			}
		})
	}
}

func TestABinaryFileElsewhereChangesNothing(t *testing.T) {
	cases := map[string]testCase{
		"plain":     testPlainCase(),
		"kustomize": testKustomizeCase(),
		"helm":      testHelmCase(t),
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			with, _ := testEnvWithService(t, tc.tree)
			a := with.mustRead(tc.src)

			without := fakeNewTree()
			for p, n := range tc.tree.nodes {
				if p != "docs/logo.png" {
					without.nodes[p] = n
				}
			}
			e2, _ := testEnvWithService(t, without)
			b := e2.mustRead(tc.src)
			if len(a.Objects) == 0 {
				t.Fatalf("no objects; problems %s", testFmtProblems(a.Problems))
			}
			if !reflect.DeepEqual(a.Objects, b.Objects) || a.Digest != b.Digest {
				t.Errorf("a binary file elsewhere changed the result:\n with    %+v\n without %+v", a.Objects, b.Objects)
			}
		})
	}
}

func TestVendoredChartArchiveReachesTheRenderer(t *testing.T) {
	tc := testHelmCase(t)
	e, _ := testEnvWithService(t, tc.tree)
	snap := e.mustRead(tc.src)
	var names []string
	for _, o := range snap.Objects {
		names = append(names, string(o.Key))
	}
	var sawSub bool
	for _, n := range names {
		if strings.HasSuffix(n, "/web-sub") {
			sawSub = true
		}
	}
	if !sawSub {
		t.Errorf("the subchart's Service is not in the output: %v (problems %s)", names, testFmtProblems(snap.Problems))
	}
}

func TestExportIgnoredManifestEndsAtTheRenderer(t *testing.T) {
	const want = "file sent truncated in app/np.yaml"
	tests := []struct {
		name string
		edit func(e *testEnv)
	}{
		{"left out of the archive", func(e *testEnv) {
			e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testDrop(es, "app/np.yaml") }
		}},
		{"changed by a working-tree conversion", func(e *testEnv) {
			e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testSetContent(es, "app/np.yaml", "# $Id$ expanded\n") }
		}},
		{"over the file limit", func(e *testEnv) { e.cfg.FileLimit = 10 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := testEnvWithService(t, testApp().file("app/np.yaml", testNetworkPolicy))
			tc.edit(e)
			snap := e.mustRead(testSource("app"))
			if len(snap.Objects) != 0 {
				t.Errorf("objects = %d, want none", len(snap.Objects))
			}
			var found bool
			for _, p := range snap.Problems {
				if p.Reason == model.ReasonRenderLimit && p.Message == want {
					found = true
				}
			}
			if !found {
				t.Errorf("problems = %s, want render-limit %q", testFmtProblems(snap.Problems), want)
			}
			testEnvelope(t, snap, e.gh.sha)
		})
	}
}

func TestLFSPointerManifestEndsAtTheRenderer(t *testing.T) {
	e, _ := testEnvWithService(t, testApp().file("app/np.yaml", testLFSPointer()))
	snap := e.mustRead(testSource("app"))
	if len(snap.Objects) != 0 {
		t.Errorf("objects = %d, want none", len(snap.Objects))
	}
	var found bool
	for _, p := range snap.Problems {
		if p.Reason == model.ReasonRenderLimit && p.Message == "file sent truncated in app/np.yaml" {
			found = true
		}
	}
	if !found {
		t.Errorf("problems = %s", testFmtProblems(snap.Problems))
	}
}

func TestExportIgnoredChartArchiveEndsAtTheRenderer(t *testing.T) {
	tc := testHelmCase(t)
	e, _ := testEnvWithService(t, tc.tree)
	e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testDrop(es, "charts/web/charts/sub-0.1.0.tgz") }
	snap := e.mustRead(tc.src)
	if len(snap.Objects) != 0 {
		t.Errorf("objects = %d, want none: a chart missing its dependency must not render without it", len(snap.Objects))
	}
	var found bool
	for _, p := range snap.Problems {
		if p.Reason == model.ReasonRenderLimit && strings.Contains(p.Message, "charts/web/charts/sub-0.1.0.tgz") {
			found = true
		}
	}
	if !found {
		t.Errorf("problems = %s", testFmtProblems(snap.Problems))
	}
}

func TestRenderedSnapshotIsStableAcrossReads(t *testing.T) {
	tc := testPlainCase()
	e, _ := testEnvWithService(t, tc.tree)
	a := e.mustRead(tc.src)
	e.gh.sha = testSHA(2)
	b := e.mustRead(tc.src)
	if a.Digest != b.Digest || a.Revision == b.Revision {
		t.Errorf("digests %q and %q, revisions %q and %q", a.Digest, b.Digest, a.Revision, b.Revision)
	}
}
