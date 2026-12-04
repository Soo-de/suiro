package render

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Keys that read as the same JSON key under sigs.k8s.io/yaml (YAML 1.1,
// yaml.org/type/bool, int, float and merge) fail the render. In the cases
// below the line that must be reported carries the trailing marker "#!", so
// no expected line number is counted by hand.

const (
	testKeyHead   = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n"
	testKeyMarker = " #!"
	// testKeyWord stands for document content that must not reach a message.
	testKeyWord = "ZEBRAWORD"
)

func testKeyLimits() limits { return limits{objects: 1000, message: 1 << 20, expectations: 100} }

// testKeyData is a ConfigMap whose data holds the given lines; top is added
// before data, for anchors.
func testKeyData(top string, lines ...string) string {
	return testKeyHead + top + "data:\n  " + strings.Join(lines, "\n  ") + "\n"
}

// testKeyMarkerLine returns the one line of text that carries the marker.
func testKeyMarkerLine(t *testing.T, text string) int {
	t.Helper()
	line := 0
	for i, l := range strings.Split(text, "\n") {
		if strings.HasSuffix(l, testKeyMarker) {
			if line != 0 {
				t.Fatalf("two marked lines in %q", text)
			}
			line = i + 1
		}
	}
	if line == 0 {
		t.Fatalf("no marked line in %q", text)
	}
	return line
}

// testKeyCase is one collision: files to render at path "" and where the
// failure is. exp means the collision is in the expectations file, which only
// warns.
type testKeyCase struct {
	name  string
	files []rpc.File
	file  string // file holding the collision
	text  string // its content, with one marked line
	exp   bool
}

func testKeyMsg(file string, line int) string {
	return fmt.Sprintf("two keys of one mapping read as the same key in %s:%d", file, line)
}

func (c testKeyCase) request() rpc.RenderRequest { return testRequest("", c.files...) }

func (c testKeyCase) line(t *testing.T) int { return testKeyMarkerLine(t, c.text) }

// check compares a result with what the contract gives for the case.
func (c testKeyCase) check(t *testing.T, res rpc.RenderResult) {
	t.Helper()
	line := c.line(t)
	if c.exp {
		wantInvalidExpectations(t, res.Problems, c.file, testMsgParse, line)
		wantObjectsEqual(t, res.Objects, testManifestObjects(t))
		return
	}
	wantProblem(t, res, model.ReasonRenderFailed, testKeyMsg(c.file, line), testOrigin(c.file, line))
}

func testKeyManifest(name, text string) testKeyCase {
	return testKeyCase{name: name, files: testFiles("f.yaml", text), file: "f.yaml", text: text}
}

func testKeyExpectations(name, doc string) testKeyCase {
	return testKeyCase{
		name:  name,
		files: testFiles("app/m.yaml", testCM("m"), testExpFile, doc),
		file:  testExpFile, text: doc, exp: true,
	}
}

func (c testKeyCase) req() rpc.RenderRequest {
	if c.exp {
		return testRequest("app", c.files...)
	}
	return c.request()
}

// testKeyOK renders text as f.yaml and wants its one ConfigMap and no Problem.
func testKeyOK(t *testing.T, text string) {
	t.Helper()
	res := run(testRequest("", testFiles("f.yaml", text)...), testKeyLimits())
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v, want none for %q", res.Problems, text)
	}
	if len(res.Objects) != 1 {
		t.Fatalf("objects = %v, want one", testKeys(res.Objects))
	}
}

// testKeyFails runs text as f.yaml and wants the collision at its marked line.
func testKeyFails(t *testing.T, text string) {
	t.Helper()
	c := testKeyManifest("", text)
	c.check(t, run(c.request(), testKeyLimits()))
}

func testKeyW(t *testing.T, spelling string) string {
	t.Helper()
	b, err := yaml.YAMLToJSON([]byte(spelling + ": 1\n"))
	if err != nil {
		t.Fatalf("YAMLToJSON(%q): %v", spelling, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || len(m) != 1 {
		t.Fatalf("YAMLToJSON(%q) = %s, want one key", spelling, b)
	}
	for k := range m {
		return k
	}
	return ""
}

func testKeyQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func TestYAMLKeyConversionFollowsLibrary(t *testing.T) {
	spellings := []string{
		`on`, `On`, `ON`, `y`, `Yes`, `NO`, `off`, `TRUE`, `0x1`, `017`, `0o17`, `0b101`, `-0b101`, `+1`,
		`1_000`, `1e3`, `1.0`, `.5`, `.inf`, `-.Inf`, `.NaN`, `08`, `2001-01-01`, `1:20:30`,
		`'on'`, `"0x1"`, `"\x41"`,
		`!!str 1`, `!!int "0x1"`, `!!float 16777217`, `!!bool yes`, `!!binary aGVsbG8=`, `!foo on`,
		`!!str 0x1`, `~`, `null`, `18446744073709551615`,
	}
	for _, x := range spellings {
		if _, err := yaml.YAMLToJSON([]byte(x + ": 1\n")); err != nil {
			// The library has no JSON key for it (null), so there is no W; the
			// render must not hand out objects for it.
			t.Run(x, func(t *testing.T) {
				res := run(testRequest("", testFiles("f.yaml", testKeyData("", x+": 1"))...), testKeyLimits())
				if len(res.Objects) != 0 || len(res.Problems) == 0 {
					t.Errorf("result = %+v, want a problem and no objects", res)
				}
			})
			continue
		}
		w := testKeyW(t, x)
		t.Run(x, func(t *testing.T) {
			testKeyFails(t, testKeyData("", x+": 1", testKeyQuote(w)+": 2"+testKeyMarker))
			testKeyFails(t, testKeyData("", testKeyQuote(w)+": 1", x+": 2"+testKeyMarker))
			testKeyOK(t, testKeyData("", x+": 1", testKeyQuote(w+"-x")+": 2"))
		})
	}
}

// !!str keeps the text, so its key is 0x1 and not the integer 1.
func TestYAMLKeyStrTagStaysText(t *testing.T) {
	if w := testKeyW(t, `!!str 0x1`); w != "0x1" {
		t.Fatalf("W = %q, want 0x1", w)
	}
	testKeyFails(t, testKeyData("", "!!str 0x1: 1", "'0x1': 2"+testKeyMarker))
	testKeyOK(t, testKeyData("", "!!str 0x1: 1", "'1': 2"))
}

func testKeyManifestCases() []testKeyCase {
	var cs []testKeyCase
	// Written differently (criterion 2), each in both orders.
	for _, p := range [][2]string{
		{`on`, `"true"`}, {`0x1`, `"1"`}, {`1`, `1.0`}, {`1e3`, `1000`}, {`08`, `8`}, {`.nan`, `.NaN`},
	} {
		cs = append(cs,
			testKeyManifest("differently "+p[0]+" "+p[1], testKeyData("", p[0]+": a", p[1]+": b"+testKeyMarker)),
			testKeyManifest("differently "+p[1]+" "+p[0], testKeyData("", p[1]+": a", p[0]+": b"+testKeyMarker)))
	}
	// Written twice (3).
	cs = append(cs,
		testKeyManifest("twice", testKeyData("", "name: x", "name: y"+testKeyMarker)),
		testKeyManifest("twice with other keys between", testKeyData("", "name: x", "other: 1", "name: y"+testKeyMarker)))
	// Merges (4).
	anchors := "status: &a {name: b}\nextra: &b {name: c}\n"
	cs = append(cs,
		testKeyManifest("merge inline after", testKeyData("", "name: a", "<<: {name: b}"+testKeyMarker)),
		testKeyManifest("merge inline before", testKeyData("", "<<: {name: b}", "name: a"+testKeyMarker)),
		testKeyManifest("merge alias after", testKeyData(anchors, "name: a", "<<: *a"+testKeyMarker)),
		testKeyManifest("merge alias before", testKeyData(anchors, "<<: *a", "name: a"+testKeyMarker)),
		testKeyManifest("merge list of aliases", testKeyData(anchors, "<<: [*a, *b]"+testKeyMarker)),
		testKeyManifest("merge list of aliases and own key", testKeyData(anchors, "z: 1", "<<: [*a, *b]"+testKeyMarker)),
		testKeyManifest("merge differently written", testKeyData("", "on: a", "<<: {\"true\": b}"+testKeyMarker)))
	// A merge value that starts on a later line: the line is the << key's.
	cs = append(cs,
		testKeyManifest("merge block mapping on next line", testKeyData("", "name: a", "<<:"+testKeyMarker+"\n    name: b")),
		testKeyManifest("merge block mapping on next line, before", testKeyData("", "<<:\n    name: b", "name: a"+testKeyMarker)),
		testKeyManifest("merge flow list over lines", testKeyData("", "name: a", "<<: ["+testKeyMarker+"\n    {name: b},\n    {z: 1}]")),
		testKeyManifest("merge flow list over lines, both bring key", testKeyData("", "<<: ["+testKeyMarker+"\n    {z: 1},\n    {z: 2}]")))
	// Several collisions in one file: the smallest line (5).
	cs = append(cs,
		testKeyManifest("smallest of two mappings", testKeyData("", "k: 1", "k: 2"+testKeyMarker, "n:\n    on: 1\n    \"true\": 2")),
		testKeyManifest("smallest, nested one later", testKeyData("", "a:\n    on: 1\n    \"true\": 2"+testKeyMarker, "k: 1", "k: 2")),
		testKeyManifest("smallest of two documents", testKeyData("", "k: 1", "k: 2"+testKeyMarker)+"---\n"+testKeyData("", "on: 1", "\"true\": 2")),
		testKeyManifest("smallest, merge before written key", testKeyData("", "<<: {n: 1}", "n: 2"+testKeyMarker, "m: 1", "m: 2")))
	// Where it is found (5).
	cs = append(cs,
		testKeyManifest("three deep", testKeyHead+"spec:\n  a:\n    b:\n      on: 1\n      \"true\": 2"+testKeyMarker+"\n"),
		testKeyManifest("second sequence element", testKeyHead+"items:\n  - ok: 1\n  - on: 1\n    \"true\": 2"+testKeyMarker+"\n"),
		testKeyManifest("second document", testCM("a")+"---\n"+testKeyData("", "name: x", "name: y"+testKeyMarker)),
		testKeyManifest("second document after a blank file head", "# c\n\n"+testCM("a")+"---\n# d\n"+testKeyData("", "0x1: x", "\"1\": y"+testKeyMarker)),
	)
	jsonText := "{\n  \"apiVersion\": \"v1\",\n  \"kind\": \"ConfigMap\",\n  \"metadata\": {\n    \"name\": \"x\",\n    \"name\": \"y\"\n  }\n}\n"
	cs = append(cs, testKeyCase{
		name: "json", files: testFiles("d/f.json", jsonText), file: "d/f.json",
		text: strings.Replace(jsonText, "\"name\": \"y\"", "\"name\": \"y\""+testKeyMarker, 1),
	})
	secret := base64.StdEncoding.EncodeToString([]byte("hunter2-" + testKeyWord))
	cs = append(cs, testKeyManifest("dropped Secret data",
		"apiVersion: v1\nkind: "+"Secret\nmetadata:\n  name: s\ndata:\n  on: "+secret+"\n  \"true\": "+secret+testKeyMarker+"\n"))
	return cs
}

func testKeyExpectationCases() []testKeyCase {
	return []testKeyCase{
		testKeyExpectations("integer spellings", testExpList+"  - name: a\n    0x1: x\n    \"1\": y"+testKeyMarker+"\n"),
		testKeyExpectations("nested boolean spellings", testExpList+"  - name: a\n    sources:\n      on: 1\n      \"true\": 2"+testKeyMarker+"\n"),
		testKeyExpectations("second entry", testExpList+"  - name: a\n  - name: b\n    sources:\n      on: 1\n      \"true\": 2"+testKeyMarker+"\n"),
		testKeyExpectations("written twice", testExpList+"  - name: a\n    name: b"+testKeyMarker+"\n"),
		testKeyExpectations("merge after", testExpList+"  - name: a\n    <<: {name: b}"+testKeyMarker+"\n"),
		testKeyExpectations("merge before", testExpList+"  - <<: {name: b}\n    name: a"+testKeyMarker+"\n"),
		testKeyExpectations("merge block mapping on next line", testExpList+"  - name: a\n    <<:"+testKeyMarker+"\n      name: b\n"),
		testKeyExpectations("merge flow list over lines", testExpList+"  - name: a\n    <<: ["+testKeyMarker+"\n      {name: b},\n      {x: 1}]\n"),
		testKeyExpectations("smallest of two entries", testExpList+"  - name: a\n    name: b"+testKeyMarker+"\n  - name: c\n    on: 1\n    \"true\": 2\n"),
		testKeyExpectations("smallest, nested one later", testExpList+"  - name: a\n    s:\n      on: 1\n      \"true\": 2"+testKeyMarker+"\n    k: 1\n    k: 2\n"),
		testKeyExpectations("merge of aliases", testExpList+"  - name: b\n    note: &a {name: z}\n  - name: a\n    <<: *a"+testKeyMarker+"\n"),
	}
}

func testKeyAllCases() []testKeyCase {
	cs := testKeyManifestCases()
	cs = append(cs, testKeyExpectationCases()...)
	return cs
}

func TestYAMLKeyManifestCollisions(t *testing.T) {
	for _, c := range testKeyManifestCases() {
		t.Run(c.name, func(t *testing.T) {
			c.check(t, run(c.req(), testKeyLimits()))
		})
	}
}

func TestYAMLKeyCollisionInSecondDocumentHidesFirst(t *testing.T) {
	c := testKeyManifest("", testCM("a")+"---\n"+testKeyData("", "on: 1", "\"true\": 2"+testKeyMarker))
	res := run(c.request(), testKeyLimits())
	c.check(t, res)
	if len(res.Objects) != 0 {
		t.Errorf("objects = %v, want none", testKeys(res.Objects))
	}
}

func TestYAMLKeyNoFalseRefusals(t *testing.T) {
	for _, p := range [][2]string{{`on`, `"on"`}, {`Name`, `name`}, {`01`, `"01"`}, {`1`, `"1.0"`}} {
		t.Run(p[0]+" "+p[1], func(t *testing.T) {
			testKeyOK(t, testKeyData("", p[0]+": a", p[1]+": b"))
			testKeyOK(t, testKeyData("", p[1]+": a", p[0]+": b"))
		})
	}
}

// Merges without overlap give the objects of the same file with the merges
// written out in place, on the same lines.
func TestYAMLKeyMergesWithoutOverlap(t *testing.T) {
	tail := "---\n" + testCM("after")
	svc := func(anchors string, selector ...string) string {
		return "apiVersion: v1\nkind: Service\nmetadata:\n  name: x\n" + anchors +
			"spec:\n  selector:\n    " + strings.Join(selector, "\n    ") + "\n  ports:\n    - port: 80\n" + tail
	}
	one := "  labels: &l {app: web}\n"
	two := "  labels: &a {app: web}\n  annotations: &b {tier: front}\n"
	cases := []struct {
		name           string
		merged, writes string
	}{
		{"alias and extra keys",
			svc(one, "<<: *l", "env: prod"), svc(one, "app: web", "env: prod")},
		{"inline and extra keys",
			svc(one, "<<: {app: web}", "env: prod"), svc(one, "app: web", "env: prod")},
		{"list of disjoint aliases",
			svc(two, "<<: [*a, *b]", "# pad", "env: prod"), svc(two, "app: web", "tier: front", "env: prod")},
		{"two merge keys",
			svc(two, "<<: *a", "<<: *b", "env: prod"), svc(two, "app: web", "tier: front", "env: prod")},
		{"merge after extra keys",
			svc(one, "env: prod", "<<: *l"), svc(one, "env: prod", "app: web")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want := run(testRequest("", testFiles("f.yaml", c.writes)...), testKeyLimits())
			if len(want.Problems) != 0 || len(want.Objects) != 2 {
				t.Fatalf("written-out file: %+v", want)
			}
			got := run(testRequest("", testFiles("f.yaml", c.merged)...), testKeyLimits())
			if len(got.Problems) != 0 {
				t.Fatalf("problems = %+v, want none", got.Problems)
			}
			wantObjectsEqual(t, got.Objects, want.Objects)
		})
	}
}

// Through Service.Render: a plain tree, a Helm chart and an expectations file.
func TestYAMLKeyThroughService(t *testing.T) {
	t.Run("plain", func(t *testing.T) {
		c := testKeyManifest("", testKeyData("", "on: 1", "\"true\": 2"+testKeyMarker))
		c.check(t, testRender(t, nil, c.request()))
	})
	t.Run("expectations", func(t *testing.T) {
		c := testKeyExpectationCases()[0]
		c.check(t, testRender(t, nil, c.req()))
	})
	const file = "charts/web/templates/x.yaml"
	t.Run("helm", func(t *testing.T) {
		tmpl := testKeyHead + "data:\n  on: 1\n  \"true\": 2\n"
		files := testHelmFiles("templates/cm.yaml", "", "templates/x.yaml", tmpl)
		wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
			testKeyMsg(file, 7), file, 7)
	})
	t.Run("helm, template lines shift", func(t *testing.T) {
		// The first line renders as two, so the second key is on line 8 of the
		// template and line 9 of its output.
		tmpl := "{{ \"# a\\n# b\" }}\n" + testKeyHead + "data:\n  on: 1\n  \"true\": 2\n"
		files := testHelmFiles("templates/cm.yaml", "", "templates/x.yaml", tmpl)
		wantHelmProblem(t, testRender(t, nil, testHelmCase(files)), model.ReasonRenderFailed,
			testKeyMsg(file, 9), file, 9)
	})
	t.Run("helm without collision", func(t *testing.T) {
		tmpl := testKeyHead + "data:\n  on: 1\n  \"on\": 2\n"
		res := testRender(t, nil, testHelmCase(testHelmFiles("templates/cm.yaml", "", "templates/x.yaml", tmpl)))
		if len(res.Problems) != 0 {
			t.Errorf("problems = %+v, want none", res.Problems)
		}
	})
}

func TestYAMLKeyExpectationsWithoutOverlap(t *testing.T) {
	cases := []struct{ name, merged, written string }{
		{"inline",
			testExpList + "  - name: a\n    <<: {sourceQuantifier: all}\n",
			testExpList + "  - name: a\n    sourceQuantifier: all\n"},
		{"alias",
			testExpList + "  - name: b\n    note: &q {sourceQuantifier: all}\n  - name: a\n    <<: *q\n    destinationQuantifier: any\n",
			testExpList + "  - name: b\n    note: &q {sourceQuantifier: all}\n  - name: a\n    sourceQuantifier: all\n    destinationQuantifier: any\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want := wantEntries(t, testExpFile, c.written)
			res := run(testExpRequest(c.merged), testKeyLimits())
			wantNoProblems(t, res)
			wantObjectsEqual(t, res.Objects, append(testManifestObjects(t), want...))
		})
	}
}

func TestYAMLKeyExpectationCollisions(t *testing.T) {
	for _, c := range testKeyExpectationCases() {
		t.Run(c.name, func(t *testing.T) {
			c.check(t, run(c.req(), testKeyLimits()))
		})
	}
}

// A render is a function of the request alone: the same collision gives the
// same result every time.
func TestYAMLKeyDeterministic(t *testing.T) {
	for _, c := range testKeyAllCases() {
		t.Run(c.name, func(t *testing.T) {
			req := c.req()
			first := run(req, testKeyLimits())
			c.check(t, first)
			for i := 1; i < 200; i++ {
				if got := run(req, testKeyLimits()); !reflect.DeepEqual(got, first) {
					t.Fatalf("run %d = %+v, want %+v", i, got, first)
				}
			}
		})
	}
}

// A quoted "<<" is an ordinary key: nothing is expanded.
func TestYAMLKeyQuotedMergeKeyIsOrdinary(t *testing.T) {
	anchors := "status: &a {name: b}\n"
	for _, k := range []string{`"<<"`, `'<<'`} {
		testKeyOK(t, testKeyData("", "name: a", k+": {name: b}"))
		testKeyOK(t, testKeyData(anchors, "name: a", k+": *a"))
		testKeyOK(t, testKeyData(anchors, k+": *a", "name: a"))
	}
}

// A merge that refers to its own anchor ends, with one failure, every time.
func TestYAMLKeySelfReferencingMergeEnds(t *testing.T) {
	req := testRequest("", testFiles("f.yaml", testKeyHead+"a: &a {<<: *a, k: 1}\n")...)
	done := make(chan []rpc.RenderResult, 1)
	go func() {
		var rs []rpc.RenderResult
		for i := 0; i < 20; i++ {
			rs = append(rs, run(req, testKeyLimits()))
		}
		done <- rs
	}()
	select {
	case rs := <-done:
		for i, r := range rs {
			if len(r.Objects) != 0 || len(r.Problems) != 1 || r.Problems[0].Reason != model.ReasonRenderFailed {
				t.Fatalf("run %d = %+v, want one render-failed problem and no objects", i, r)
			}
			if !reflect.DeepEqual(r, rs[0]) {
				t.Fatalf("run %d = %+v, want %+v", i, r, rs[0])
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("render did not end")
	}
}

// Problem messages are the template with file and line, never a key or a value.
func TestYAMLKeyMessagesHoldNoContent(t *testing.T) {
	w := testKeyWord
	manifests := []struct{ name, text string }{
		{"same key twice", testKeyData("", w+": a", w+": b"+testKeyMarker)},
		{"merge", testKeyData("", w+": a", "<<: {"+w+": "+w+"}"+testKeyMarker)},
		{"different spellings", testKeyData("", "'"+w+"': 1", "\""+w+"\": "+w+testKeyMarker)},
		{"in the value of a colliding key", testKeyData("", "on: "+w, "\"true\": "+w+testKeyMarker)},
	}
	for _, m := range manifests {
		t.Run(m.name, func(t *testing.T) {
			c := testKeyManifest("", m.text)
			res := run(c.request(), testKeyLimits())
			c.check(t, res)
			if s := fmt.Sprintf("%+v %+v", res.Problems, res.Problems); strings.Contains(s, w) {
				t.Errorf("result carries content: %s", s)
			}
		})
	}
	exps := map[string]string{
		"same key twice": testExpList + "  - name: a\n    " + w + ": 1\n    " + w + ": 2" + testKeyMarker + "\n",
		"merge":          testExpList + "  - name: " + w + "\n    <<: {name: " + w + "}" + testKeyMarker + "\n",
	}
	for name, doc := range exps {
		t.Run("expectations "+name, func(t *testing.T) {
			c := testKeyExpectations("", doc)
			res := run(c.req(), testKeyLimits())
			c.check(t, res)
			if s := fmt.Sprintf("%+v", res.Problems); strings.Contains(s, w) {
				t.Errorf("result carries content: %s", s)
			}
		})
	}
	t.Run("Secret data", func(t *testing.T) {
		for _, c := range testKeyManifestCases() {
			if c.name != "dropped Secret data" {
				continue
			}
			res := run(c.request(), testKeyLimits())
			c.check(t, res)
			secret := base64.StdEncoding.EncodeToString([]byte("hunter2-" + w))
			if s := fmt.Sprintf("%+v", res.Problems); strings.Contains(s, secret) || strings.Contains(s, w) {
				t.Errorf("message carries Secret content: %s", s)
			}
		}
	})
}
