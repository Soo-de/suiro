package render

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// A second object that is not introduced by "---" ends the render in
// render-failed, "content after the end of a YAML document in <file>[:<line>]",
// with the line the YAML parser reports: from the last line of the first
// object up to the first line of the second.

const (
	testFlowA = "{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n"
	testFlowB = "{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}\n"
	// testFlowSplit is one object over three lines.
	testFlowSplit = "{apiVersion: v1,\n kind: ConfigMap,\n metadata: {name: a}}\n"
	testBlockA    = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
	testBlockB    = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n"
	testJSONA     = `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "a"}}` + "\n"
	testJSONB     = `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "b"}}` + "\n"
)

// testSecondObject is one input: refused when hi > 0, rendered into objects
// objects otherwise. A refusal names a line from lo to hi, or none when
// anyLine is set (two objects on one line).
type testSecondObject struct {
	name    string
	text    string
	lo, hi  int
	anyLine bool
	objects int
	// helmInvalid: Helm's splitter trims the first line's indent, so the
	// template route reports invalid YAML instead.
	helmInvalid bool
	// invalid: the text cannot be parsed, so the refusal is "invalid YAML in
	// <file>". nullFirst: the first document reads as null.
	invalid, nullFirst bool
}

func (c testSecondObject) refused() bool { return c.hi > 0 || c.anyLine || c.invalid }

// wantRefusal checks the refusal the case names.
func wantRefusal(t *testing.T, res rpc.RenderResult, file string, c testSecondObject) {
	t.Helper()
	if c.invalid {
		wantHelmInvalidYAML(t, res, file)
		return
	}
	wantSecondObjectRefused(t, res, file, c)
}

// wantAnyRefusal accepts any one render-failed problem and no object.
func wantAnyRefusal(t *testing.T, res rpc.RenderResult) {
	t.Helper()
	if len(res.Objects) != 0 || len(res.Problems) != 1 || res.Problems[0].Reason != model.ReasonRenderFailed {
		t.Fatalf("result = %d objects, problems %+v; want no object and one render-failed", len(res.Objects), res.Problems)
	}
}

// wantSecondObjectRefused checks the one problem and that nothing rendered.
func wantSecondObjectRefused(t *testing.T, res rpc.RenderResult, file string, c testSecondObject) {
	t.Helper()
	if len(res.Objects) != 0 || len(res.Problems) != 1 {
		t.Fatalf("result = %d objects, problems %+v; want no object and one problem", len(res.Objects), res.Problems)
	}
	p := res.Problems[0]
	if p.Reason != model.ReasonRenderFailed {
		t.Errorf("reason = %q, want %q", p.Reason, model.ReasonRenderFailed)
	}
	rest, ok := strings.CutPrefix(p.Message, testMsgAfter+file)
	if !ok {
		t.Fatalf("message = %q, want it to start %q", p.Message, testMsgAfter+file)
	}
	if p.Origin == nil || p.Origin.File != file {
		t.Fatalf("origin = %+v, want file %s", p.Origin, file)
	}
	if rest == "" {
		if !c.anyLine {
			t.Errorf("message = %q, want a line from %d to %d", p.Message, c.lo, c.hi)
		}
		return
	}
	line, err := strconv.Atoi(strings.TrimPrefix(rest, ":"))
	if err != nil || !strings.HasPrefix(rest, ":") {
		t.Fatalf("message = %q, want <file>:<line>", p.Message)
	}
	if !c.anyLine && (line < c.lo || line > c.hi) {
		t.Errorf("line = %d, want %d to %d", line, c.lo, c.hi)
	}
	if p.Origin.Line != line {
		t.Errorf("origin line = %d, message line %d", p.Origin.Line, line)
	}
}

// wantHelmInvalidYAML checks the "invalid YAML in <file>" refusal.
func wantHelmInvalidYAML(t *testing.T, res rpc.RenderResult, file string) {
	t.Helper()
	if len(res.Objects) != 0 || len(res.Problems) != 1 {
		t.Fatalf("result = %d objects, problems %+v; want no object and one problem", len(res.Objects), res.Problems)
	}
	if p := res.Problems[0]; p.Reason != model.ReasonRenderFailed || !strings.HasPrefix(p.Message, "invalid YAML in "+file) {
		t.Fatalf("problem = %+v, want render-failed starting %q", p, "invalid YAML in "+file)
	}
}

// testSecondObjectCases are the inputs for a file of objects.
func testSecondObjectCases() []testSecondObject {
	return []testSecondObject{
		{name: "two flow mappings", text: testFlowA + testFlowB, lo: 1, hi: 2},
		{name: "two flow mappings and a blank line", text: testFlowA + "\n" + testFlowB, lo: 1, hi: 3},
		{name: "first object over three lines", text: testFlowSplit + testFlowB, lo: 3, hi: 4},
		{name: "three flow mappings", text: testFlowA + testFlowB + testFlowA, lo: 1, hi: 2},
		{name: "two objects on one line", text: strings.TrimSuffix(testFlowA, "\n") + " " + testFlowB, anyLine: true},
		{name: "two flow mappings and a closing end marker", text: testFlowA + testFlowB + "...\n", lo: 1, hi: 2},
		{name: "indented block object, then a less indented one, then an end marker",
			text: " apiVersion: v1\n kind: ConfigMap\n metadata:\n  name: a\n" + testBlockB + "...\n", lo: 4, hi: 5, helmInvalid: true},
		{name: "a %YAML line between the objects", text: testFlowA + "%YAML 2.0\n" + testFlowB, lo: 1, hi: 3},
		// Close inputs that still render.
		{name: "block objects after %YAML and ---", text: testBlockA + "...\n%YAML 1.1\n---\n" + testBlockB, objects: 2},
		{name: "block objects after %TAG and ---", text: testBlockA + "...\n%TAG !e! tag:example.com,2000:\n---\n" + testBlockB, objects: 2},
		{name: "block objects after %YAML and --- without an end marker", text: testBlockA + "%YAML 1.1\n---\n" + testBlockB, lo: 4, hi: 5},
		{name: "block objects after %TAG and --- without an end marker", text: testBlockA + "%TAG !e! tag:example.com,2000:\n---\n" + testBlockB, lo: 4, hi: 5},
		{name: "one object, a byte order mark after", text: testFlowA + "\uFEFF", lo: 1, hi: 2},
		{name: "one object, an end marker and nothing else", text: testFlowA + "...\n", objects: 1},
		{name: "one object", text: testFlowA, objects: 1},
		{name: "one object, blank lines after", text: testFlowA + "\n\n\n", objects: 1},
		{name: "one object, comments after", text: testFlowA + "# c\n\n# d\n", objects: 1},
		{name: "two objects with ---", text: testFlowA + "---\n" + testFlowB, objects: 2},
		{name: "two objects with --- and a comment", text: testFlowA + "# c\n---\n" + testFlowB, objects: 2},
		{name: "one object, --- and nothing", text: testFlowA + "---\n", objects: 1},
		// A first document that reads as null must not hide the second object.
		{name: "null, comment, indented ---, block object", text: "null\n# c\n ---\n" + testBlockA, invalid: true, nullFirst: true},
		{name: "null, comment, null, block object", text: "null\n# c\nnull\n" + testBlockA, invalid: true, nullFirst: true},
		{name: "null, comment, indented ---, block object, end marker, block object",
			text: "null\n# c\n ---\n" + testBlockA + "...\n" + testBlockB, invalid: true, nullFirst: true},
		{name: "null, comment, block object", text: "null\n# c\n" + testBlockA, lo: 1, hi: 3, nullFirst: true},
		{name: "null, ---, block object", text: "null\n---\n" + testBlockA, objects: 1},
		{name: "comment, ---, block object", text: "# c\n---\n" + testBlockA, objects: 1},
	}
}

func TestPlainSecondObjectWithoutSeparator(t *testing.T) {
	cases := testSecondObjectCases()
	cases = append(cases,
		testSecondObject{name: "json file, two objects", text: testJSONA + testJSONB, lo: 1, hi: 2},
		testSecondObject{name: "json file, one object", text: testJSONA, objects: 1},
	)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := "f.yaml"
			if strings.HasPrefix(c.name, "json") {
				file = "f.json"
			}
			res := testRender(t, nil, testRequest("", testFiles(file, c.text)...))
			if c.refused() {
				wantRefusal(t, res, file, c)
			} else {
				wantRendered(t, res, c.objects)
			}
		})
	}
	t.Run("one object, end marker, %YAML and nothing", func(t *testing.T) {
		res := testRender(t, nil, testRequest("", testFiles("f.yaml", testFlowA+"...\n%YAML 1.1\n")...))
		wantRendered(t, res, 1)
	})
}

func TestKustomizeSecondObjectWithoutSeparator(t *testing.T) {
	const file = "app/cm.yaml"
	for _, c := range testSecondObjectCases() {
		t.Run(c.name, func(t *testing.T) {
			res := testRender(t, nil, testKustApp("app/kustomization.yaml", "resources:\n  - cm.yaml\n", file, c.text))
			if c.nullFirst {
				wantAnyRefusal(t, res)
			} else if c.refused() {
				wantSecondObjectRefused(t, res, file, c)
			} else {
				wantRendered(t, res, c.objects)
			}
		})
	}
}

func TestHelmSecondObjectWithoutSeparator(t *testing.T) {
	const tpl = "charts/web/templates/cm.yaml"
	for _, c := range testSecondObjectCases() {
		t.Run("template "+c.name, func(t *testing.T) {
			res := testRender(t, nil, testHelmCase(testHelmFiles("templates/cm.yaml", c.text)))
			if c.helmInvalid || c.invalid {
				wantHelmInvalidYAML(t, res, tpl)
			} else if c.refused() {
				wantSecondObjectRefused(t, res, tpl, c)
			} else {
				wantRendered(t, res, c.objects)
			}
		})
	}

	const vals = "charts/web/v.yaml"
	values := []testSecondObject{
		{name: "two flow mappings", text: "{a: 1}\n{b: 2}\n", lo: 1, hi: 2},
		{name: "two mappings on one line", text: "{a: 1} {b: 2}\n", anyLine: true},
		{name: "second mapping in the second document", text: "a: 1\n---\n{b: 1}\n{c: 2}\n", lo: 3, hi: 4},
		{name: "two mappings and a closing end marker", text: "{a: 1}\n{b: 2}\n...\n", lo: 1, hi: 2},
		{name: "{..a}, a %YAML line, {..b}", text: "{..a}\n%YAML 2.0\n{..b}\n", lo: 1, hi: 3},
		{name: "one mapping", text: "{a: 1}\n", objects: 1},
		{name: "one mapping, comments after", text: "{a: 1}\n# c\n\n", objects: 1},
		{name: "two mappings with ---", text: "{a: 1}\n---\n{b: 2}\n", objects: 1},
	}
	for _, c := range values {
		t.Run("value file "+c.name, func(t *testing.T) {
			req := testHelmCase(testHelmFiles("v.yaml", c.text))
			req.Helm.ValueFiles = []string{"v.yaml"}
			res := testRender(t, nil, req)
			if c.refused() {
				wantSecondObjectRefused(t, res, vals, c)
			} else {
				wantRendered(t, res, c.objects)
			}
		})
	}

	t.Run("values.yaml with a closing end marker", func(t *testing.T) {
		res := testRender(t, nil, testHelmCase(testHelmFiles("values.yaml", "{a: 1}\n{b: 2}\n...\n")))
		wantSecondObjectRefused(t, res, "charts/web/values.yaml", testSecondObject{lo: 1, hi: 2})
	})

	t.Run("values.yaml", func(t *testing.T) {
		res := testRender(t, nil, testHelmCase(testHelmFiles("values.yaml", "{a: 1}\n{b: 2}\n")))
		wantSecondObjectRefused(t, res, "charts/web/values.yaml", testSecondObject{lo: 1, hi: 2})
	})
}

func TestPlainSecondObjectMessageIsTheMessageAfterTheEndMarker(t *testing.T) {
	// The same sentence as for content after "...": only the line differs.
	res := testRender(t, nil, testRequest("", testFiles("f.yaml", testFlowA+testFlowB)...))
	if len(res.Problems) != 1 || !strings.HasPrefix(res.Problems[0].Message, "content after the end of a YAML document in f.yaml") {
		t.Fatalf("problems = %+v", res.Problems)
	}
}
