package render

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// The inputs below follow the contract's criteria 7 to 10.

func testSubChart(name, version, deps string) string {
	return "apiVersion: v2\nname: " + name + "\nversion: " + version + "\n" + deps
}

func testSubCM(name string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n"
}

// testObjectFiles returns the sorted Origin.File of every object, and fails
// when the result holds a problem.
func testObjectFiles(t *testing.T, res rpc.RenderResult) []string {
	t.Helper()
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v, want none", res.Problems)
	}
	var files []string
	for _, o := range res.Objects {
		files = append(files, o.Origin.File)
	}
	slices.Sort(files)
	return files
}

func TestKustomizeBuildMetadataSpellings(t *testing.T) {
	const pod = "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\nspec:\n  containers:\n    - name: c\n      image: i\n"
	render := func(key string) rpc.RenderResult {
		k := "resources:\n  - pod.yaml\n" + key + ":\n  - managedByLabel\n"
		return testRender(t, nil, testKustApp("app/kustomization.yaml", k, "app/pod.yaml", pod))
	}
	want := render("buildMetadata")
	if len(want.Problems) != 0 || len(want.Objects) != 1 {
		t.Fatalf("reference = %d objects, problems %+v", len(want.Objects), want.Problems)
	}
	for _, key := range []string{"BuildMetadata", "buildmetadata", "BUILDMETADATA"} {
		t.Run(key, func(t *testing.T) {
			got := render(key)
			if len(got.Problems) != 0 {
				t.Fatalf("problems = %+v", got.Problems)
			}
			wantObjectsEqual(t, got.Objects, want.Objects)
			if got.Objects[0].Origin.File != want.Objects[0].Origin.File {
				t.Errorf("Origin.File = %q, want %q", got.Objects[0].Origin.File, want.Objects[0].Origin.File)
			}
		})
	}
}

func TestHelmSubchartDirectories(t *testing.T) {
	const parent = "charts/web/"
	aliased := testHelmChart + "dependencies:\n  - name: sub\n    version: 0.1.0\n    alias: al\n"
	t.Run("aliased subchart keeps its directory", func(t *testing.T) {
		files := testHelmFiles("Chart.yaml", aliased,
			"charts/sub/Chart.yaml", testSubChart("sub", "0.1.0", ""),
			"charts/sub/templates/cm.yaml", testSubCM("from-sub"))
		got := testObjectFiles(t, testRender(t, nil, testHelmCase(files)))
		want := []string{parent + "charts/sub/templates/cm.yaml", parent + "templates/cm.yaml"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("files = %v, want %v", got, want)
		}
	})
	t.Run("a chart nested below an aliased one", func(t *testing.T) {
		inner := "dependencies:\n  - name: inner\n    version: 0.1.0\n    alias: in\n"
		files := testHelmFiles("Chart.yaml", aliased,
			"charts/sub/Chart.yaml", testSubChart("sub", "0.1.0", inner),
			"charts/sub/charts/inner/Chart.yaml", testSubChart("inner", "0.1.0", ""),
			"charts/sub/charts/inner/templates/cm.yaml", testSubCM("from-inner"))
		got := testObjectFiles(t, testRender(t, nil, testHelmCase(files)))
		want := []string{parent + "charts/sub/charts/inner/templates/cm.yaml", parent + "templates/cm.yaml"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("files = %v, want %v", got, want)
		}
	})
	t.Run("a directory holding a chart of another name", func(t *testing.T) {
		files := testHelmFiles("Chart.yaml", testHelmChart+"dependencies:\n  - name: sub\n    version: 0.1.0\n",
			"charts/dir/Chart.yaml", testSubChart("sub", "0.1.0", ""),
			"charts/dir/templates/cm.yaml", testSubCM("from-sub"))
		got := testObjectFiles(t, testRender(t, nil, testHelmCase(files)))
		want := []string{parent + "charts/dir/templates/cm.yaml", parent + "templates/cm.yaml"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("files = %v, want %v", got, want)
		}
	})
	t.Run("a subchart's template error names its directory", func(t *testing.T) {
		const head = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n"
		bad := head + "  name: {{ .Values.a.b }}\n"
		cases := map[string]struct {
			chart, dir string
		}{
			"aliased": {aliased, "sub"},
			"other directory name": {
				testHelmChart + "dependencies:\n  - name: sub\n    version: 0.1.0\n", "dir",
			},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				dir := "charts/" + tc.dir
				files := testHelmFiles("Chart.yaml", tc.chart,
					dir+"/Chart.yaml", testSubChart("sub", "0.1.0", ""),
					dir+"/templates/y.yaml", bad)
				file := parent + dir + "/templates/y.yaml"
				wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
					fmt.Sprintf("template error in %s:4", file), file, 4)
			})
		}
	})
}

func TestHelmMissingDependencySpellings(t *testing.T) {
	const file = "charts/web/Chart.yaml"
	sub := testSubChart("sub", "0.1.0", "")
	first := "  - name: sub\n    version: 0.1.0\n"
	cases := []struct {
		name  string
		chart string
		line  int
	}{
		{"Dependencies", testHelmChart + "Dependencies:\n" + first + "  - name: gone\n    version: 0.1.0\n", 7},
		{"Name", testHelmChart + "dependencies:\n" + first + "  - Name: gone\n    version: 0.1.0\n", 7},
		{"NAME", testHelmChart + "dependencies:\n" + first + "  - NAME: gone\n    version: 0.1.0\n", 7},
		{"quoted key", testHelmChart + "dependencies:\n" + first + "  - \"name\": gone\n    version: 0.1.0\n", 7},
		{"alias as the key", testHelmChart + "k: &n name\ndependencies:\n" + first + "  - *n : gone\n    version: 0.1.0\n", 8},
		{"plain spelling", testHelmChart + "dependencies:\n" + first + "  - name: gone\n    version: 0.1.0\n", 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := testHelmFiles("Chart.yaml", tc.chart, "charts/sub/Chart.yaml", sub)
			wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRemoteResource,
				fmt.Sprintf("chart dependency not in the repository in %s:%d", file, tc.line), file, tc.line)
		})
	}
}

func TestHelmSameChartUnderTwoAliases(t *testing.T) {
	const parent = "charts/web/"
	render := func(files []rpc.File) rpc.RenderResult { return testRender(t, nil, testHelmCase(files)) }
	t.Run("two versions under two aliases", func(t *testing.T) {
		deps := "dependencies:\n  - name: sub\n    version: 0.1.0\n    alias: a\n  - name: sub\n    version: 0.2.0\n    alias: b\n"
		files := testHelmFiles("Chart.yaml", testHelmChart+deps,
			"charts/a/Chart.yaml", testSubChart("sub", "0.1.0", ""),
			"charts/a/templates/cm.yaml", testSubCM("from-a"),
			"charts/b/Chart.yaml", testSubChart("sub", "0.2.0", ""),
			"charts/b/templates/cm.yaml", testSubCM("from-b"))
		want := []string{parent + "charts/a/templates/cm.yaml", parent + "charts/b/templates/cm.yaml", parent + "templates/cm.yaml"}
		first := render(files)
		if got := testObjectFiles(t, first); !reflect.DeepEqual(got, want) {
			t.Errorf("files = %v, want %v", got, want)
		}
		for range 10 {
			if res := render(files); !reflect.DeepEqual(res, first) {
				t.Fatalf("render is not deterministic:\n%+v\n%+v", res, first)
			}
		}
	})
	t.Run("one aliased version beside an unlisted one", func(t *testing.T) {
		deps := "dependencies:\n  - name: sub\n    version: 0.1.0\n    alias: a\n"
		files := testHelmFiles("Chart.yaml", testHelmChart+deps,
			"charts/a/Chart.yaml", testSubChart("sub", "0.1.0", ""),
			"charts/a/templates/cm.yaml", testSubCM("from-a"),
			"charts/other/Chart.yaml", testSubChart("sub", "0.2.0", ""),
			"charts/other/templates/cm.yaml", testSubCM("from-other"))
		want := []string{parent + "charts/a/templates/cm.yaml", parent + "charts/other/templates/cm.yaml", parent + "templates/cm.yaml"}
		if got := testObjectFiles(t, render(files)); !reflect.DeepEqual(got, want) {
			t.Errorf("files = %v, want %v", got, want)
		}
	})
	const msg = "two subcharts with the same name in charts/web/Chart.yaml"
	t.Run("two subcharts for one entry", func(t *testing.T) {
		deps := "dependencies:\n  - name: sub\n    version: 0.1.0\n"
		files := testHelmFiles("Chart.yaml", testHelmChart+deps,
			"charts/sub/Chart.yaml", testSubChart("sub", "0.1.0", ""),
			"charts/sub2/Chart.yaml", testSubChart("sub", "0.1.0", ""))
		for range 5 {
			wantHelmProblem(t, render(files), model.ReasonRenderFailed, msg, "charts/web/Chart.yaml", 0)
		}
	})
	t.Run("an alias equal to another chart's name", func(t *testing.T) {
		deps := "dependencies:\n  - name: sub\n    version: 0.1.0\n    alias: other\n"
		files := testHelmFiles("Chart.yaml", testHelmChart+deps,
			"charts/sub/Chart.yaml", testSubChart("sub", "0.1.0", ""),
			"charts/other/Chart.yaml", testSubChart("other", "0.1.0", ""))
		for range 5 {
			wantHelmProblem(t, render(files), model.ReasonRenderFailed, msg, "charts/web/Chart.yaml", 0)
		}
	})
}
