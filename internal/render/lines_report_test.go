package render

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// The inputs below follow the contract's criteria 1 to 6, 11 and 12. testKeyHead
// is the valid four-line ConfigMap head ("5 lines + X": X starts on line 5).

const (
	testMsgInvalid = "invalid YAML in "
	testMsgAfter   = "content after the end of a YAML document in "
	testMsgName    = "object without a valid apiVersion, kind or name in "
)

// wantFailedAt checks the one render-failed problem "<text><file>:<line>".
func wantFailedAt(t *testing.T, res rpc.RenderResult, text, file string, line int) {
	t.Helper()
	wantProblem(t, res, model.ReasonRenderFailed, fmt.Sprintf("%s%s:%d", text, file, line), testOrigin(file, line))
}

// wantRendered checks that the result has n objects and no problem.
func wantRendered(t *testing.T, res rpc.RenderResult, n int) {
	t.Helper()
	if len(res.Problems) != 0 || len(res.Objects) != n {
		t.Errorf("result = %d objects, problems %+v; want %d objects and no problem", len(res.Objects), res.Problems, n)
	}
}

func TestPlainErrorLines(t *testing.T) {
	cases := []struct {
		name string
		text string
		line int
	}{
		{"list item after the head", testKeyHead + "- a\n", 5},
		{"unclosed flow, next key follows", testKeyHead + "a: [1, 2\nb: c\n", 6},
		{"unclosed flow as the last content", testKeyHead + "a: [1, 2\n", 5},
		{"unclosed flow, blank lines follow", testKeyHead + "a: [1, 2\n\n\n", 5},
		{"unclosed flow, comment lines follow", testKeyHead + "a: [1, 2\n# c\n# d\n", 5},
		{"unclosed quote, next key follows", testKeyHead + "a: \"open\nb: 1\n", 6},
		{"tab as indentation", testKeyHead + "\tb: c\n", 5},
		{"nested mapping on one line", testKeyHead + "b: c: d\n", 5},
		{"list then mapping in a file of its own", "- a\nb: 1\n", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", testFiles("f.yaml", tc.text)...))
			wantFailedAt(t, res, testMsgInvalid, "f.yaml", tc.line)
		})
	}
}

// A line number inside a scalar's text is never taken for the error's line.
func TestPlainErrorLineIgnoresTextInTheDocument(t *testing.T) {
	text := testKeyHead + "a: !!int \"yaml: line 99: x\"\n"
	t.Run("first document", func(t *testing.T) {
		res := testRender(t, nil, testRequest("", testFiles("f.yaml", text)...))
		if len(res.Problems) != 1 || res.Problems[0].Origin == nil {
			t.Fatalf("result = %+v, want one problem with an origin", res)
		}
		if l := res.Problems[0].Origin.Line; l != 1 {
			t.Errorf("line = %d, want 1 (the object's first line)", l)
		}
		wantFailedAt(t, res, testMsgInvalid, "f.yaml", 1)
	})
	t.Run("second document", func(t *testing.T) {
		files := testFiles("f.yaml", testKeyHead+"---\n# c\n"+text) // the document starts on line 7
		wantFailedAt(t, testRender(t, nil, testRequest("", files...)), testMsgInvalid, "f.yaml", 7)
	})
}

func TestHelmValueFileErrorLines(t *testing.T) {
	const vals = "charts/web/values.yaml"
	t.Run("error in the third document of a value file", func(t *testing.T) {
		req := testHelmCase(testHelmFiles("v.yaml", "a: 1\n---\nb: 1\nc: d: e\n"))
		req.Helm.ValueFiles = []string{"v.yaml"}
		wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed,
			testMsgInvalid+"charts/web/v.yaml:4", "charts/web/v.yaml", 4)
	})
	t.Run("values.yaml", func(t *testing.T) {
		req := testHelmCase(testHelmFiles("values.yaml", "a: b: c\n"))
		wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, testMsgInvalid+vals+":1", vals, 1)
	})
	t.Run("a close value file renders", func(t *testing.T) {
		req := testHelmCase(testHelmFiles("v.yaml", "a: 1\n---\nb: 1\nc: {d: e}\n"))
		req.Helm.ValueFiles = []string{"v.yaml"}
		wantRendered(t, testRender(t, nil, req), 1)
	})
}

// testAfterEnd is one "..." case: a file that must be refused at line, or
// (line 0) rendered into objects objects.
type testAfterEnd struct {
	name    string
	text    string
	line    int
	objects int
}

func testAfterEndCases() []testAfterEnd {
	other := strings.Replace(testKeyHead, "name: x", "name: other", 1)
	return []testAfterEnd{
		{"second manifest after the marker", testKeyHead + "...\n" + other, 6, 0},
		{"not YAML after the marker", testKeyHead + "...\nnot: [yaml\n", 6, 0},
		{"CRLF line ends", strings.ReplaceAll(testKeyHead+"...\n"+other, "\n", "\r\n"), 6, 0},
		{"CRLF, not YAML after the marker", strings.ReplaceAll(testKeyHead+"...\n[x\n", "\n", "\r\n"), 6, 0},
		{"text on the marker's own line", testKeyHead + "... foo\n", 5, 0},
		{"blank lines then content", testKeyHead + "...\n\n# c\n" + other, 8, 0},
		// Close inputs that stay rendered.
		{"only blank lines after the marker", testKeyHead + "...\n\n\n", 0, 1},
		{"only comments after the marker", testKeyHead + "...\n# c\n\n# d\n", 0, 1},
		{"marker, then a document start", testKeyHead + "...\n---\n" + other, 0, 2},
		{"marker, directive, document start", testKeyHead + "...\n%YAML 1.1\n---\n" + other, 0, 2},
		{"marker inside a block scalar", testKeyHead + "data:\n  k: |\n    a\n    ...\n    b\n", 0, 1},
		{"key starting with the marker", testKeyHead + "data:\n  ...x: y\n", 0, 1},
	}
}

func TestPlainContentAfterDocumentEnd(t *testing.T) {
	for _, tc := range testAfterEndCases() {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", testFiles("f.yaml", tc.text)...))
			if tc.line > 0 {
				wantFailedAt(t, res, testMsgAfter, "f.yaml", tc.line)
			} else {
				wantRendered(t, res, tc.objects)
			}
		})
	}
}

func TestKustomizeContentAfterDocumentEnd(t *testing.T) {
	const file = "app/cm.yaml"
	for _, tc := range testAfterEndCases() {
		t.Run(tc.name, func(t *testing.T) {
			req := testKustApp("app/kustomization.yaml", "resources:\n  - cm.yaml\n", file, tc.text)
			res := testRender(t, nil, req)
			if tc.line > 0 {
				wantFailedAt(t, res, testMsgAfter, file, tc.line)
			} else {
				wantRendered(t, res, tc.objects)
			}
		})
	}
}

func TestHelmContentAfterDocumentEnd(t *testing.T) {
	// Helm output: a static template renders to itself, so lines carry over.
	const tpl = "charts/web/templates/cm.yaml"
	for _, tc := range testAfterEndCases() {
		t.Run("template "+tc.name, func(t *testing.T) {
			res := testRender(t, nil, testHelmCase(testHelmFiles("templates/cm.yaml", tc.text)))
			if tc.line > 0 {
				wantFailedAt(t, res, testMsgAfter, tpl, tc.line)
			} else if len(res.Problems) != 0 {
				t.Errorf("problems = %+v, want none", res.Problems)
			}
		})
	}
	valueCases := []struct {
		name string
		text string
		line int
	}{
		{"second mapping after the marker", "a: 1\n...\nb: 2\n", 3},
		{"not YAML after the marker", "a: 1\n...\nb: [x\n", 3},
		{"CRLF", "a: 1\r\n...\r\nb: 2\r\n", 3},
		{"text on the marker's line", "a: 1\n... foo\n", 2},
		{"in the second document", "a: 1\n---\nb: 1\n...\nc: 2\n", 5},
		{"only comments after the marker", "a: 1\n...\n# c\n", 0},
		{"marker, then a document start", "a: 1\n...\n---\nb: 2\n", 0},
		{"key starting with the marker", "a:\n  ...x: 1\n", 0},
	}
	for _, tc := range valueCases {
		t.Run("value file "+tc.name, func(t *testing.T) {
			req := testHelmCase(testHelmFiles("v.yaml", tc.text))
			req.Helm.ValueFiles = []string{"v.yaml"}
			res := testRender(t, nil, req)
			if tc.line > 0 {
				wantFailedAt(t, res, testMsgAfter, "charts/web/v.yaml", tc.line)
			} else {
				wantRendered(t, res, 1)
			}
		})
	}
	t.Run("a second document in Chart.yaml stays ignored", func(t *testing.T) {
		chart := testHelmChart + "---\nname: other\nversion: 9.9.9\n"
		wantRendered(t, testRender(t, nil, testHelmCase(testHelmFiles("Chart.yaml", chart))), 1)
	})
}

// testNameSpelling is a value no object name or namespace may hold, as a YAML
// scalar and as a JSON string; json is empty where JSON cannot spell it.
type testNameSpelling struct{ label, yaml, json string }

func testBadNames() []testNameSpelling {
	return []testNameSpelling{
		{"NUL", `"a\0b"`, `"a\u0000b"`},
		{"line break", `"a\nb"`, `"a\nb"`},
		{"space", `"a b"`, `"a b"`},
		{"U+0085", `"a\Nb"`, `"a\u0085b"`},
		{"U+00A0", `"a\_b"`, `"a\u00a0b"`},
		{"U+2028", `"a\Lb"`, `"a\u2028b"`},
		{"binary", `!!binary /w==`, ""},
	}
}

func testNamedYAML(apiVersion, name, namespace string) string {
	return "apiVersion: " + apiVersion + "\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n  namespace: " + namespace + "\n"
}

func TestPlainInvalidNames(t *testing.T) {
	for _, s := range testBadNames() {
		t.Run("YAML name "+s.label, func(t *testing.T) {
			text := "# c\n" + testNamedYAML("v1", s.yaml, "default")
			wantFailedAt(t, testRender(t, nil, testRequest("", testFiles("f.yaml", text)...)), testMsgName, "f.yaml", 2)
		})
		t.Run("YAML namespace "+s.label, func(t *testing.T) {
			text := "# c\n" + testNamedYAML("v1", "x", s.yaml)
			wantFailedAt(t, testRender(t, nil, testRequest("", testFiles("f.yaml", text)...)), testMsgName, "f.yaml", 2)
		})
		t.Run("YAML apiVersion group "+s.label, func(t *testing.T) {
			// The bad value is the whole apiVersion for the binary spelling, else the group.
			apiVersion := "!!binary /w=="
			if s.label != "binary" {
				apiVersion = strings.TrimSuffix(s.yaml, `"`) + `/v1"`
			}
			text := "# c\n" + testNamedYAML(apiVersion, "x", "default")
			wantFailedAt(t, testRender(t, nil, testRequest("", testFiles("f.yaml", text)...)), testMsgName, "f.yaml", 2)
		})
		if s.json == "" {
			continue
		}
		t.Run("JSON name "+s.label, func(t *testing.T) {
			text := `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":` + s.json + `}}`
			wantFailedAt(t, testRender(t, nil, testRequest("", testFiles("f.json", text)...)), testMsgName, "f.json", 1)
		})
		t.Run("JSON namespace "+s.label, func(t *testing.T) {
			text := `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"x","namespace":` + s.json + `}}`
			wantFailedAt(t, testRender(t, nil, testRequest("", testFiles("f.json", text)...)), testMsgName, "f.json", 1)
		})
	}
	t.Run("close names still render", func(t *testing.T) {
		for _, n := range []string{"ab", "a-b", "a.b", "a_b", "é"} {
			text := testNamedYAML("v1", `"`+n+`"`, "default")
			wantRendered(t, testRender(t, nil, testRequest("", testFiles("f.yaml", text)...)), 1)
		}
	})
}

func TestHelmInvalidNames(t *testing.T) {
	const tpl = "charts/web/templates/cm.yaml"
	for _, s := range testBadNames() {
		t.Run("name "+s.label, func(t *testing.T) {
			text := testNamedYAML("v1", s.yaml, "default")
			res := testRender(t, nil, testHelmCase(testHelmFiles("templates/cm.yaml", text)))
			wantHelmProblem(t, res, model.ReasonRenderFailed, fmt.Sprintf("%s%s:1", testMsgName, tpl), tpl, 1)
		})
		t.Run("namespace "+s.label, func(t *testing.T) {
			text := testNamedYAML("v1", "x", s.yaml)
			res := testRender(t, nil, testHelmCase(testHelmFiles("templates/cm.yaml", text)))
			wantHelmProblem(t, res, model.ReasonRenderFailed, fmt.Sprintf("%s%s:1", testMsgName, tpl), tpl, 1)
		})
	}
}

// wantKustName checks a Kustomize refusal of a bad name: one render-failed
// problem about some file, with no line.
func wantKustName(t *testing.T, res rpc.RenderResult) {
	t.Helper()
	if res.Objects != nil || len(res.Problems) != 1 {
		t.Fatalf("result = %+v, want exactly one problem", res)
	}
	p := res.Problems[0]
	if p.Reason != model.ReasonRenderFailed || p.Origin == nil || p.Origin.Line != 0 || p.Origin.File == "" {
		t.Fatalf("problem = %+v (origin %+v), want render-failed with a file and no line", p, p.Origin)
	}
	if want := testMsgName + p.Origin.File; p.Message != want {
		t.Errorf("Message = %q, want %q", p.Message, want)
	}
}

func TestKustomizeInvalidNames(t *testing.T) {
	const kfile = "app/kustomization.yaml"
	for _, s := range testBadNames() {
		t.Run("resource name "+s.label, func(t *testing.T) {
			cm := testNamedYAML("v1", s.yaml, "default")
			wantKustName(t, testRender(t, nil, testKustApp(kfile, "resources:\n  - cm.yaml\n", "app/cm.yaml", cm)))
		})
		t.Run("resource namespace "+s.label, func(t *testing.T) {
			cm := testNamedYAML("v1", "x", s.yaml)
			wantKustName(t, testRender(t, nil, testKustApp(kfile, "resources:\n  - cm.yaml\n", "app/cm.yaml", cm)))
		})
		if s.json == "" {
			continue
		}
		// The JSON string is a valid YAML double-quoted scalar for these.
		t.Run("namePrefix "+s.label, func(t *testing.T) {
			k := "namePrefix: " + s.yaml + "\nresources:\n  - cm.yaml\n"
			wantKustName(t, testRender(t, nil, testKustApp(kfile, k, "app/cm.yaml", testKustCM)))
		})
		t.Run("namespace "+s.label, func(t *testing.T) {
			k := "namespace: " + s.yaml + "\nresources:\n  - cm.yaml\n"
			wantKustName(t, testRender(t, nil, testKustApp(kfile, k, "app/cm.yaml", testKustCM)))
		})
	}
	t.Run("close prefix and namespace still render", func(t *testing.T) {
		k := "namePrefix: \"a-\"\nnamespace: ns\nresources:\n  - cm.yaml\n"
		req := testKustApp(kfile, k, "app/cm.yaml", testKustCM)
		req.Namespace = "ns"
		wantRendered(t, testRender(t, nil, req), 1)
	})
}

// testAmbiguous is a Helm file with two keys that read as one; line is the
// second key's, or the merge key's when the merge brings in the second.
type testAmbiguous struct {
	name string
	file string // path relative to the chart
	text string
	line int
}

func testAmbiguousCases() []testAmbiguous {
	return []testAmbiguous{
		{"values.yaml, one line", "values.yaml", "d: {on: 1, \"true\": 2}\n", 1},
		{"values.yaml, separate lines", "values.yaml", "d:\n  on: 1\n  \"true\": 2\n", 3},
		{"values.yaml, later block", "values.yaml", "a: 1\nb: 2\nd:\n  on: 1\n  \"true\": 2\n", 5},
		{"values.yaml, merged key", "values.yaml", "d:\n  \"true\": 2\n  <<: {on: 1}\n", 3},
		{"value file", "v.yaml", "d:\n  on: 1\n  \"true\": 2\n", 3},
		{"value file, second document", "v.yaml", "a: 1\n---\nd:\n  on: 1\n  \"true\": 2\n", 5},
		{"value file, merged key", "v.yaml", "d:\n  \"true\": 2\n  <<: {on: 1}\n", 3},
		{"subchart values.yaml", "charts/sub/values.yaml", "d:\n  on: 1\n  \"true\": 2\n", 3},
		{"Chart.yaml annotations", "Chart.yaml", testHelmChart + "annotations:\n  on: a\n  \"true\": b\n", 6},
	}
}

func (c testAmbiguous) request() rpc.RenderRequest {
	sub := "apiVersion: v2\nname: sub\nversion: 0.1.0\n"
	pairs := []string{c.file, c.text}
	if strings.HasPrefix(c.file, "charts/sub/") {
		pairs = append(pairs, "charts/sub/Chart.yaml", sub)
	}
	req := testHelmCase(testHelmFiles(pairs...))
	if c.file == "v.yaml" {
		req.Helm.ValueFiles = []string{"v.yaml"}
	}
	return req
}

func TestHelmAmbiguousKeys(t *testing.T) {
	for _, tc := range testAmbiguousCases() {
		t.Run(tc.name, func(t *testing.T) {
			file := "charts/web/" + tc.file
			msg := testKeyMsg(file, tc.line)
			// The same answer every run: the library would pick at random.
			for range 30 {
				wantHelmProblem(t, testRender(t, nil, tc.request()), model.ReasonRenderFailed, msg, file, tc.line)
				if t.Failed() {
					return
				}
			}
		})
	}
}

// Only keys the library picks from at random are refused in Helm's files.
func TestHelmAmbiguousKeysOnlyWhereRandom(t *testing.T) {
	ok := map[string]string{
		"merge, overriding key after":  "d: {<<: {a: 1}, a: 2}\n",
		"merge, overriding key before": "d: {a: 2, <<: {a: 1}}\n",
		"one key twice":                "d: {a: 1, a: 2}\n",
		"on beside yes":                "d: {on: 1, yes: 2}\n",
		"on beside off":                "d: {on: 1, off: 2}\n",
		"merge of a different key":     "d: {<<: {on: 1}, other: 2}\n",
	}
	for name, text := range ok {
		t.Run("values.yaml "+name, func(t *testing.T) {
			wantRendered(t, testRender(t, nil, testHelmCase(testHelmFiles("values.yaml", text))), 1)
		})
		t.Run("value file "+name, func(t *testing.T) {
			req := testHelmCase(testHelmFiles("v.yaml", text))
			req.Helm.ValueFiles = []string{"v.yaml"}
			wantRendered(t, testRender(t, nil, req), 1)
		})
	}
	t.Run("a manifest still refuses a repeated key", func(t *testing.T) {
		testKeyFails(t, testKeyData("", "a: 1", "a: 2"+testKeyMarker))
	})
	t.Run("a manifest still refuses on beside yes", func(t *testing.T) {
		testKeyFails(t, testKeyData("", "on: 1", "yes: 2"+testKeyMarker))
	})
}

// Helm reads only the first document of a Chart.yaml, so text after its "..."
// is ignored there, while a chart's values.yaml with such text is refused.
func TestHelmContentAfterDocumentEndInChartFiles(t *testing.T) {
	const tail = "...\nname: other\n"
	// The object's name carries the chart name the render saw.
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Chart.Name }}\n"
	wantName := func(t *testing.T, res rpc.RenderResult, name string) {
		t.Helper()
		wantRendered(t, res, 1)
		if len(res.Objects) != 1 {
			return
		}
		_, _, got, err := res.Objects[0].Key.Parse()
		if err != nil || got != name {
			t.Errorf("key = %q (%v), want name %q", res.Objects[0].Key, err, name)
		}
	}
	t.Run("Chart.yaml", func(t *testing.T) {
		files := testHelmFiles("Chart.yaml", testHelmChart+tail, "templates/cm.yaml", cm)
		wantName(t, testRender(t, nil, testHelmCase(files)), "shop")
	})
	t.Run("a subchart's Chart.yaml", func(t *testing.T) {
		files := testHelmFiles("templates/cm.yaml", "",
			"charts/sub/Chart.yaml", testSubChart("sub", "0.1.0", "")+tail,
			"charts/sub/templates/cm.yaml", cm)
		wantName(t, testRender(t, nil, testHelmCase(files)), "sub")
	})
	t.Run("values.yaml", func(t *testing.T) {
		const file = "charts/web/values.yaml"
		req := testHelmCase(testHelmFiles("values.yaml", "a: 1\n...\nb: 2\n"))
		wantHelmProblem(t, testRender(t, nil, req), model.ReasonRenderFailed, testMsgAfter+file+":3", file, 3)
	})
}
