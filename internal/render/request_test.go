package render

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const testConfigMap = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\n"

func TestNewRejectsLimitsNotAboveZero(t *testing.T) {
	if _, err := New(testOptions()); err != nil {
		t.Fatalf("New with valid options: %v", err)
	}
	for _, bad := range []int{0, -1} {
		cases := map[string]func(*Options){
			"Timeout":           func(o *Options) { o.Timeout = 0 },
			"MemoryLimit":       func(o *Options) { o.MemoryLimit = int64(bad) },
			"Workers":           func(o *Options) { o.Workers = bad },
			"ObjectLimit":       func(o *Options) { o.ObjectLimit = bad },
			"MessageLimit":      func(o *Options) { o.MessageLimit = bad },
			"ExpectationsLimit": func(o *Options) { o.ExpectationsLimit = bad },
		}
		if bad < 0 {
			cases["Timeout"] = func(o *Options) { o.Timeout = -1 }
		}
		for name, mod := range cases {
			o := testOptions()
			mod(&o)
			if s, err := New(o); err == nil {
				t.Errorf("New with %s = %d: no error (service %v)", name, bad, s)
			}
		}
	}
}

func TestNewAcceptsEmptyTempDirAndNilLogger(t *testing.T) {
	o := testOptions()
	o.TempDir, o.Logger = "", nil
	if s, err := New(o); err != nil || s == nil {
		t.Fatalf("New = %v, %v; want a service", s, err)
	}
}

func TestRenderCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := testRequest("", testFiles("a.yaml", testConfigMap)...)
	res, err := testService(t, nil).Render(ctx, req)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if !reflect.DeepEqual(res, rpc.RenderResult{}) {
		t.Errorf("result = %+v, want the zero result", res)
	}
}

func TestRenderInvalidFilePaths(t *testing.T) {
	const msg = "invalid file path in the request"
	// Each tree breaks one rule of the tree check; a second, valid file
	// makes sure the whole request is rejected, not just the file.
	cases := []struct {
		name  string
		files []rpc.File
	}{
		{"empty", testFiles("", testConfigMap, "ok.yaml", testConfigMap)},
		{"absolute", testFiles("/etc/x.yaml", testConfigMap, "ok.yaml", testConfigMap)},
		{"double slash", testFiles("a//b.yaml", testConfigMap, "ok.yaml", testConfigMap)},
		{"dot prefix", testFiles("./a.yaml", testConfigMap, "ok.yaml", testConfigMap)},
		{"trailing slash", testFiles("a/", testConfigMap, "ok.yaml", testConfigMap)},
		{"dot segment", testFiles("a/./b.yaml", testConfigMap, "ok.yaml", testConfigMap)},
		{"leading dotdot", testFiles("../x.yaml", testConfigMap, "ok.yaml", testConfigMap)},
		{"middle dotdot", testFiles("a/../b.yaml", testConfigMap, "ok.yaml", testConfigMap)},
		{"trailing dotdot", testFiles("a/b/..", testConfigMap, "ok.yaml", testConfigMap)},
		{"duplicate", testFiles("a.yaml", testConfigMap, "a.yaml", testConfigMap)},
		{"file and directory", testFiles("a", "x", "a/b.yaml", testConfigMap)},
		{"file and deep directory", testFiles("a/b", "x", "a/b/c/d.yaml", testConfigMap)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", tc.files...))
			wantProblem(t, res, model.ReasonRenderFailed, msg, nil)
		})
	}
}

func TestRenderInvalidFilePathBeatsPathCheck(t *testing.T) {
	// The tree is checked before Path, so a bad tree never reports the path.
	req := testRequest("nowhere", testFiles("/abs.yaml", testConfigMap)...)
	wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, "invalid file path in the request", nil)
}

func TestRenderPathChecks(t *testing.T) {
	const msg = "source path not found"
	files := testFiles(
		"deploy/a.yaml", testConfigMap,
		"deploy/sub/b.yaml", testConfigMap,
		"top.yaml", testConfigMap,
	)
	bad := map[string]string{
		"missing":             "nothing",
		"missing nested":      "deploy/nothing",
		"names a file":        "top.yaml",
		"names a nested file": "deploy/a.yaml",
		"absolute":            "/deploy",
		"absolute root":       "/",
		"escaping":            "../x",
		"escaping to parent":  "..",
		"trailing slash":      "deploy/",
		"not clean":           "deploy//sub",
		"dot prefix":          "./deploy",
		"dotdot inside":       "deploy/../deploy",
		"a prefix of a name":  "dep",
	}
	for name, p := range bad {
		t.Run(name, func(t *testing.T) {
			res := testRender(t, nil, testRequest(p, files...))
			wantProblem(t, res, model.ReasonSourcePathMissing, msg, nil)
		})
	}
}

func TestRenderRootPaths(t *testing.T) {
	files := testFiles("a.yaml", testConfigMap, "dir/b.yaml", strings.ReplaceAll(testConfigMap, "name: cm", "name: other"))
	for _, p := range []string{"", "."} {
		t.Run("path "+p, func(t *testing.T) {
			res := testRender(t, nil, testRequest(p, files...))
			if len(res.Problems) != 0 || len(res.Objects) != 2 {
				t.Fatalf("result = %+v, want two objects from the root", res)
			}
			if f := res.Objects[0].Origin.File; f != "a.yaml" {
				t.Errorf("first object file = %q, want a.yaml", f)
			}
			if f := res.Objects[1].Origin.File; f != "dir/b.yaml" {
				t.Errorf("second object file = %q, want dir/b.yaml (repository-relative)", f)
			}
		})
	}
}

func TestRenderPathDirectoryWithoutManifests(t *testing.T) {
	// A directory that exists but holds no manifest is an empty render, not
	// a missing path.
	files := testFiles("docs/readme.md", "text", "x.yaml", testConfigMap)
	res := testRender(t, nil, testRequest("docs", files...))
	if len(res.Problems) != 0 || len(res.Objects) != 0 {
		t.Errorf("result = %+v, want no objects and no problems", res)
	}
}

func TestRenderUnsupportedKinds(t *testing.T) {
	files := testFiles("a.yaml", testConfigMap)
	for _, k := range []model.RenderKind{"jsonnet", model.RenderKustomize, model.RenderHelm, ""} {
		t.Run(string(k), func(t *testing.T) {
			req := testRequest("", files...)
			req.Kind = k
			if k == model.RenderHelm {
				req.Helm = &model.HelmSource{}
			}
			wantProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, "unsupported render kind", nil)
		})
	}
}

func TestRenderRequestOverMessageLimit(t *testing.T) {
	const msg = "request over the message size limit"
	files := testFiles("ab.yaml", testConfigMap, "dir/c.yaml", "# comment\n")
	size := 0
	for _, f := range files {
		size += len(f.Path) + len(f.Content)
	}
	limit := func(n int) func(*Options) { return func(o *Options) { o.MessageLimit = n } }

	t.Run("one byte over", func(t *testing.T) {
		wantProblem(t, testRender(t, limit(size-1), testRequest("", files...)), model.ReasonRenderLimit, msg, nil)
	})
	t.Run("paths count", func(t *testing.T) {
		// Content alone fits; only the paths push the request over.
		content := 0
		for _, f := range files {
			content += len(f.Content)
		}
		wantProblem(t, testRender(t, limit(content), testRequest("", files...)), model.ReasonRenderLimit, msg, nil)
	})
	t.Run("exactly the limit", func(t *testing.T) {
		// A request at the limit is accepted by the request check; the
		// one-object result is not asserted here.
		res := testRender(t, limit(size), testRequest("", files...))
		for _, p := range res.Problems {
			if p.Message == msg {
				t.Errorf("request of %d bytes at limit %d rejected as over the limit", size, size)
			}
		}
	})
	t.Run("before the tree check", func(t *testing.T) {
		bad := testFiles("/abs.yaml", strings.Repeat("x", 100))
		wantProblem(t, testRender(t, limit(10), testRequest("", bad...)), model.ReasonRenderLimit, msg, nil)
	})
	t.Run("truncated files count their path only", func(t *testing.T) {
		fs := []rpc.File{{Path: "big.bin", Truncated: true}}
		res := testRender(t, limit(len("big.bin")), testRequest("", fs...))
		for _, p := range res.Problems {
			if p.Message == "request over the message size limit" {
				t.Errorf("truncated file content counted toward the request size: %+v", p)
			}
		}
	})
}

func TestRenderDoesNotModifyRequest(t *testing.T) {
	files := testFiles("b.yaml", testConfigMap, "a.yaml", strings.ReplaceAll(testConfigMap, "cm", "dm"))
	req := testRequest("", files...)
	want := testRequest("", testFiles("b.yaml", testConfigMap, "a.yaml", strings.ReplaceAll(testConfigMap, "cm", "dm"))...)
	testRender(t, nil, req)
	if !reflect.DeepEqual(req, want) {
		t.Errorf("request changed by Render: %+v", req)
	}
}

func TestRenderFilePathDot(t *testing.T) {
	// "." is the repository root, which is never a file.
	cases := map[string][]rpc.File{
		"alone":             testFiles(".", testConfigMap),
		"beside a file":     testFiles("ok.yaml", testConfigMap, ".", testConfigMap),
		"not a manifest":    testFiles(".", "text", "ok.yaml", testConfigMap),
		"sent as truncated": {{Path: ".", Truncated: true}},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", files...))
			wantProblem(t, res, model.ReasonRenderFailed, "invalid file path in the request", nil)
		})
	}
}

func TestRenderRequestChecksComeBeforeKind(t *testing.T) {
	// Request size, tree and Path are all checked before the kind, so a
	// kind that is not rendered never hides their Problem.
	for _, kind := range []model.RenderKind{model.RenderHelm, model.RenderKustomize, "jsonnet"} {
		request := func(path string, files ...rpc.File) rpc.RenderRequest {
			req := testRequest(path, files...)
			req.Kind = kind
			if kind == model.RenderHelm {
				req.Helm = &model.HelmSource{}
			}
			return req
		}
		t.Run(string(kind)+"/missing path", func(t *testing.T) {
			res := testRender(t, nil, request("nowhere", testFiles("a.yaml", testConfigMap)...))
			wantProblem(t, res, model.ReasonSourcePathMissing, "source path not found", nil)
		})
		t.Run(string(kind)+"/duplicate file", func(t *testing.T) {
			res := testRender(t, nil, request("", testFiles("a.yaml", testConfigMap, "a.yaml", testConfigMap)...))
			wantProblem(t, res, model.ReasonRenderFailed, "invalid file path in the request", nil)
		})
		t.Run(string(kind)+"/over the request size", func(t *testing.T) {
			limit := func(o *Options) { o.MessageLimit = 10 }
			res := testRender(t, limit, request("", testFiles("a.yaml", testConfigMap)...))
			wantProblem(t, res, model.ReasonRenderLimit, "request over the message size limit", nil)
		})
	}
}
