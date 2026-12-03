package render

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	testExpFile = "app/suiro-expectations.yaml"
	// testExpHead is the two-line header, testExpList the header and the
	// list key, so the first entry is on line 4.
	testExpHead = "apiVersion: suiro/v1\nkind: Expectations\n"
	testExpList = testExpHead + "expectations:\n"

	testMsgParse     = "expectations file does not parse"
	testMsgHeader    = "expectations file has another apiVersion or kind"
	testMsgLimit     = "expectations file has more entries than the limit"
	testMsgNoName    = "expectations entry without a name"
	testMsgDuplicate = "two expectations entries with the same name"
)

func testFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "expectations", name)) //nolint:gosec // fixture name from the test
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// testEntries is a valid file of the named entries, one line each.
func testEntries(names ...string) string {
	doc := testExpList
	for _, n := range names {
		doc += "- name: " + n + "\n"
	}
	return doc
}

// testExpRequest renders app/, holding one ConfigMap and the given file.
func testExpRequest(doc string) rpc.RenderRequest {
	return testRequest("app", testFiles("app/m.yaml", testCM("m"), testExpFile, doc)...)
}

func testManifestObjects(t *testing.T) []model.Object {
	t.Helper()
	return wantSnapshotObjects(t, testFiles("app/m.yaml", testCM("m")), "app/m.yaml")
}

// wantEntries returns the objects testutil.Expectations publishes for doc,
// reordered from key order to file order.
func wantEntries(t *testing.T, file, doc string) []model.Object {
	t.Helper()
	s := testutil.Expectations(t, model.Snapshot{Key: model.ReadKey{Source: testSource}}, file, doc)
	out := slices.Clone(s.Objects)
	slices.SortFunc(out, func(a, b model.Object) int { return a.Origin.Line - b.Origin.Line })
	return out
}

func wantNoProblems(t *testing.T, res rpc.RenderResult) {
	t.Helper()
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v, want none", res.Problems)
	}
}

func TestExpectationsEntriesFollowManifests(t *testing.T) {
	doc := testFixture(t, "example.yaml")
	entries := wantEntries(t, testExpFile, doc)
	// The oracle's lines are those of the two "- name:" lines of the file.
	if len(entries) != 2 || entries[0].Origin.Line != 4 || entries[1].Origin.Line != 10 {
		t.Fatalf("oracle entries = %+v", entries)
	}
	res := testRender(t, nil, testExpRequest(doc))
	wantNoProblems(t, res)
	wantObjectsEqual(t, res.Objects, append(testManifestObjects(t), entries...))
	for i, name := range []string{"api-reaches-db", "web-reaches-payments"} {
		key := model.NewObjectKey(model.KindExpectation, "", string(testSource)+"#"+name)
		if len(res.Objects) == 3 && res.Objects[i+1].Key != key {
			t.Errorf("entry %d key = %q, want %q", i, res.Objects[i+1].Key, key)
		}
	}
}

func TestExpectationsKeepFileOrderNotNameOrder(t *testing.T) {
	// The second manifest sorts after the expectations file by path, and
	// still comes before the entries.
	doc := testEntries("zeta", "alpha", "mid")
	files := testFiles(testExpFile, doc, "app/z.yaml", testCM("z"), "app/m.yaml", testCM("m"))
	want := wantSnapshotObjects(t, files, "app/m.yaml", "app/z.yaml")
	want = append(want, wantEntries(t, testExpFile, doc)...)
	res := testRender(t, nil, testRequest("app", files...))
	wantNoProblems(t, res)
	wantObjectsEqual(t, res.Objects, want)
}

func TestExpectationsReducedBody(t *testing.T) {
	doc := testFixture(t, "body.yaml")
	want := wantEntries(t, testExpFile, doc)
	res := testRender(t, nil, testRequest("app", testFiles(testExpFile, doc)...))
	wantNoProblems(t, res)
	wantObjectsEqual(t, res.Objects, want)
	if len(res.Objects) != 1 {
		return
	}
	var body map[string]any
	if err := json.Unmarshal(res.Objects[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["note"]; ok {
		t.Errorf("unknown field kept: %s", res.Objects[0].Body)
	}
	if !reflect.DeepEqual(body["sources"], map[string]any{"all": true}) {
		t.Errorf("sources = %v, want the rejected form kept", body["sources"])
	}
}

func TestExpectationsAtRootPath(t *testing.T) {
	const file = "suiro-expectations.yaml"
	doc := testEntries("a")
	for _, p := range []string{"", "."} {
		t.Run("path "+p, func(t *testing.T) {
			res := testRender(t, nil, testRequest(p, testFiles(file, doc)...))
			wantNoProblems(t, res)
			wantObjectsEqual(t, res.Objects, wantEntries(t, file, doc))
		})
	}
}

func TestExpectationsOnlyAtTopOfPath(t *testing.T) {
	t.Run("a nested file is a manifest", func(t *testing.T) {
		const nested = "app/sub/suiro-expectations.yaml"
		res := testRender(t, nil, testRequest("app", testFiles(nested, testEntries("a"))...))
		wantProblem(t, res, model.ReasonRenderFailed,
			"object without a valid apiVersion, kind or name in "+nested+":1", testOrigin(nested, 1))
	})
	t.Run("a file above Path is not read", func(t *testing.T) {
		files := testFiles("app/m.yaml", testCM("m"), "suiro-expectations.yaml", testEntries("a"))
		res := testRender(t, nil, testRequest("app", files...))
		wantNoProblems(t, res)
		wantObjectsEqual(t, res.Objects, testManifestObjects(t))
	})
	t.Run("no file", func(t *testing.T) {
		res := testRender(t, nil, testRequest("app", testFiles("app/m.yaml", testCM("m"))...))
		wantNoProblems(t, res)
		wantObjectsEqual(t, res.Objects, testManifestObjects(t))
	})
}

func TestExpectationsValidWithoutEntries(t *testing.T) {
	cases := map[string]string{
		"absent":     testExpHead,
		"null":       testExpHead + "expectations: null\n",
		"empty key":  testExpHead + "expectations:\n",
		"empty list": testExpHead + "expectations: []\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			res := testRender(t, nil, testExpRequest(doc))
			wantNoProblems(t, res)
			wantObjectsEqual(t, res.Objects, testManifestObjects(t))
		})
	}
}

func TestExpectationsValidForms(t *testing.T) {
	cases := map[string]string{
		"leading separator and comments": "# top\n---\n# below\n" + testEntries("a", "b"),
		"trailing empty document":        testEntries("a") + "---\n# nothing\n",
		"only a name":                    testEntries("a"),
		"quoted YAML 1.1 words":          testEntries(`"on"`, `"no"`, `"y"`, `"5"`),
		"name with other characters":     testEntries("a/b c#d"),
		"indented list":                  testExpList + "  - name: a\n    ports: []\n  - name: b\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			want := append(testManifestObjects(t), wantEntries(t, testExpFile, doc)...)
			res := testRender(t, nil, testExpRequest(doc))
			wantNoProblems(t, res)
			wantObjectsEqual(t, res.Objects, want)
		})
	}
}

func TestExpectationsEntryLineIsWhereItsMappingStarts(t *testing.T) {
	// The second entry starts on line 5 and writes its name on line 6.
	doc := testExpList + "- name: a\n- sources: {self: true}\n  name: b\n"
	res := testRender(t, nil, testRequest("app", testFiles(testExpFile, doc)...))
	wantNoProblems(t, res)
	if len(res.Objects) != 2 {
		t.Fatalf("objects = %v, want two entries", testKeys(res.Objects))
	}
	for i, line := range []int{4, 5} {
		if got, want := res.Objects[i].Origin, *testOrigin(testExpFile, line); got != want {
			t.Errorf("entry %d origin = %+v, want %+v", i, got, want)
		}
	}
}

func TestExpectationsEntryLimit(t *testing.T) {
	doc := testEntries("a", "b", "c")
	res := testRender(t, func(o *Options) { o.ExpectationsLimit = 3 }, testExpRequest(doc))
	wantNoProblems(t, res)
	wantObjectsEqual(t, res.Objects, append(testManifestObjects(t), wantEntries(t, testExpFile, doc)...))
}

func TestExpectationsCountTowardObjectLimit(t *testing.T) {
	req := testExpRequest(testEntries("a", "b"))
	res := testRender(t, func(o *Options) { o.ObjectLimit = 3 }, req)
	wantNoProblems(t, res)
	if len(res.Objects) != 3 {
		t.Errorf("objects = %v, want 3", testKeys(res.Objects))
	}
	res = testRender(t, func(o *Options) { o.ObjectLimit = 2 }, req)
	wantProblem(t, res, model.ReasonRenderLimit, "more objects than the snapshot object limit", nil)
}

func TestExpectationsCountTowardResultSize(t *testing.T) {
	var names []string
	for i := range 40 {
		names = append(names, fmt.Sprintf("e%02d", i))
	}
	doc := testEntries(names...)
	req := testExpRequest(doc)
	want := append(testManifestObjects(t), wantEntries(t, testExpFile, doc)...)
	enc, err := json.Marshal(rpc.RenderResult{Objects: want})
	if err != nil {
		t.Fatal(err)
	}
	size := len(enc)
	request := 0
	for _, f := range req.Files {
		request += len(f.Path) + len(f.Content)
	}
	if request >= size-1 {
		t.Fatalf("request of %d bytes does not fit under the result limit %d", request, size-1)
	}
	limit := func(n int) func(*Options) { return func(o *Options) { o.MessageLimit = n } }

	res := testRender(t, limit(size), req)
	wantNoProblems(t, res)
	wantObjectsEqual(t, res.Objects, want)
	wantProblem(t, testRender(t, limit(size-1), req), model.ReasonRenderLimit, "result over the message size limit", nil)
}

func TestExpectationsDeterministicAndPure(t *testing.T) {
	build := func() []rpc.File {
		return testFiles("app/a.yaml", testCM("a"), "app/b.yaml", testCM("b"), testExpFile, testEntries("z", "y1"))
	}
	files := build()
	first := testRender(t, nil, testRequest("app", files...))
	if !reflect.DeepEqual(files, build()) {
		t.Error("Render changed the request")
	}
	rev := build()
	slices.Reverse(rev)
	if got := testRender(t, nil, testRequest("app", rev...)); !reflect.DeepEqual(first, got) {
		t.Errorf("reversing Files changed the result: %+v and %+v", first, got)
	}
	if len(first.Objects) != 4 {
		t.Errorf("objects = %v, want two manifests and two entries", testKeys(first.Objects))
	}
}

type testInvalidCase struct {
	name string
	doc  string
	text string
	line int
}

// testRunInvalid checks that each file leaves the manifest's object as it is,
// adds no entry and gives exactly the one warning.
func testRunInvalid(t *testing.T, mod func(*Options), cases []testInvalidCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, mod, testExpRequest(tc.doc))
			wantObjectsEqual(t, res.Objects, testManifestObjects(t))
			wantInvalidExpectations(t, res.Problems, testExpFile, tc.text, tc.line)
		})
	}
}

func TestExpectationsDoNotParse(t *testing.T) {
	valid := testEntries("a") // four lines
	testRunInvalid(t, nil, []testInvalidCase{
		{"syntax error on the first line", "x: y: z\n", testMsgParse, 1},
		{"syntax error after the header", testExpHead + "x: y: z\n", testMsgParse, 3},
		{"syntax error after blank lines", "\n\n\nx: y: z\n", testMsgParse, 4},
		{"syntax error in a later document", valid + "---\nx: y: z\n", testMsgParse, 6},
		{"top-level key twice", testExpHead + "kind: Expectations\n", testMsgParse, 3},
		{"key twice in an entry", testExpList + "- name: a\n  ports: []\n  ports: []\n", testMsgParse, 6},
		{"name twice in an entry", testExpList + "- name: a\n  name: b\n", testMsgParse, 5},
		{"key twice in a nested mapping", testExpList + "- name: a\n  sources:\n    self: true\n    self: true\n", testMsgParse, 7},
		{"second document", valid + "---\n# c\na: 1\n", testMsgParse, 7},
		{"second document that is a scalar", valid + "---\ntext\n", testMsgParse, 6},
		{"the file twice", valid + "---\n" + valid, testMsgParse, 6},
		{"empty file", "", testMsgParse, 0},
		{"comments only", "# one\n# two\n", testMsgParse, 0},
		{"separators only", "---\n---\n", testMsgParse, 0},
		{"top level list", "- name: a\n", testMsgParse, 0},
		{"top level scalar", "text\n", testMsgParse, 0},
		{"unknown top-level key", testExpHead + "extra: 1\n", testMsgParse, 3},
		{"capitalized Kind for kind", "apiVersion: suiro/v1\nKind: Expectations\n", testMsgParse, 2},
		{"capitalized twin of expectations", testExpHead + "expectations: []\nExpectations: []\n", testMsgParse, 4},
		{"expectations is a mapping", testExpHead + "expectations: {name: a}\n", testMsgParse, 0},
		{"expectations is a scalar", testExpHead + "expectations: 3\n", testMsgParse, 0},
	})
}

func TestExpectationsOtherHeader(t *testing.T) {
	cases := map[string]string{
		"apiVersion suiro/v2":   "apiVersion: suiro/v2\nkind: Expectations\n",
		"other kind":            "apiVersion: suiro/v1\nkind: Other\n",
		"kind in another case":  "apiVersion: suiro/v1\nkind: expectations\n",
		"missing kind":          "apiVersion: suiro/v1\n",
		"missing apiVersion":    "kind: Expectations\n",
		"apiVersion a number":   "apiVersion: 1\nkind: Expectations\n",
		"kind a list":           "apiVersion: suiro/v1\nkind: [Expectations]\n",
		"apiVersion null":       "apiVersion: null\nkind: Expectations\n",
		"empty mapping":         "{}\n",
		"bad header, valid use": "apiVersion: suiro/v2\nkind: Expectations\nexpectations:\n- name: a\n",
	}
	var list []testInvalidCase
	for name, doc := range cases {
		list = append(list, testInvalidCase{name, doc, testMsgHeader, 0})
	}
	testRunInvalid(t, nil, list)
}

func TestExpectationsOverEntryLimit(t *testing.T) {
	testRunInvalid(t, func(o *Options) { o.ExpectationsLimit = 2 }, []testInvalidCase{
		{"one over", testEntries("a", "b", "c"), testMsgLimit, 6},
		{"two over, entries of two lines", testExpList + "- name: a\n  ports: []\n- name: b\n  ports: []\n- name: c\n- name: d\n", testMsgLimit, 8},
	})
}

func TestExpectationsEntryWithoutName(t *testing.T) {
	// A good entry on lines 4 and 5 puts the bad one on line 6.
	entries := map[string]string{
		"no name":               "- sources: {self: true}\n",
		"empty name":            "- name: \"\"\n",
		"number":                "- name: 5\n",
		"YAML 1.1 on":           "- name: on\n",
		"YAML 1.1 no":           "- name: no\n",
		"YAML 1.1 y":            "- name: y\n",
		"null name":             "- name: null\n",
		"name a list":           "- name: [a]\n",
		"name a mapping":        "- name: {a: b}\n",
		"only Name":             "- Name: x\n",
		"entry is a string":     "- just-text\n",
		"entry is a number":     "- 7\n",
		"entry is null":         "- null\n",
		"entry is a flow list":  "- [a]\n",
		"empty mapping entry":   "- {}\n",
		"name only in a nested": "- sources: {name: x}\n",
	}
	var cases []testInvalidCase
	for name, e := range entries {
		cases = append(cases, testInvalidCase{name, testExpList + "- name: ok\n  ports: []\n" + e, testMsgNoName, 6})
	}
	testRunInvalid(t, nil, cases)
}

func TestExpectationsDuplicateName(t *testing.T) {
	testRunInvalid(t, nil, []testInvalidCase{
		{"adjacent", testEntries("a", "a"), testMsgDuplicate, 5},
		{"apart", testExpList + "- name: a\n  ports: []\n- name: b\n- name: a\n", testMsgDuplicate, 7},
		{"quoted and plain", testEntries("a", `"a"`), testMsgDuplicate, 5},
	})
}

func TestExpectationsFirstFailureDecides(t *testing.T) {
	testRunInvalid(t, func(o *Options) { o.ExpectationsLimit = 2 }, []testInvalidCase{
		{"parse before header", "kind: Other\nextra: 1\n", testMsgParse, 2},
		{"parse before count", testEntries("a", "b", "c") + "extra: 1\n", testMsgParse, 7},
		{"header before count", "apiVersion: suiro/v2\nkind: Expectations\nexpectations:\n- name: a\n- name: b\n- name: c\n", testMsgHeader, 0},
		{"count before entries", testExpList + "- ports: []\n- name: a\n- name: a\n", testMsgLimit, 6},
	})
	testRunInvalid(t, nil, []testInvalidCase{
		{"unnamed before a duplicate", testExpList + "- name: a\n- ports: []\n- name: a\n", testMsgNoName, 5},
		{"duplicate before an unnamed", testExpList + "- name: a\n- name: a\n- ports: []\n", testMsgDuplicate, 5},
	})
}

func TestExpectationsWarningComesAfterManifestWarnings(t *testing.T) {
	manifest := strings.ReplaceAll(testCM("m"), "namespace: default", "namespace: elsewhere")
	without := testRender(t, nil, testRequest("app", testFiles("app/m.yaml", manifest)...))
	if len(without.Problems) != 1 || without.Problems[0].Reason != model.ReasonNamespaceMismatch {
		t.Fatalf("problems without the file = %+v, want one namespace-mismatch", without.Problems)
	}
	res := testRender(t, nil, testRequest("app", testFiles("app/m.yaml", manifest, testExpFile, testEntries("a", "a"))...))
	wantObjectsEqual(t, res.Objects, without.Objects)
	if len(res.Problems) != 2 {
		t.Fatalf("problems = %+v, want two warnings", res.Problems)
	}
	if !reflect.DeepEqual(res.Problems[0], without.Problems[0]) {
		t.Errorf("first warning = %+v, want the manifest's %+v", res.Problems[0], without.Problems[0])
	}
	wantExpectationsWarning(t, res.Problems[1], testExpFile, testMsgDuplicate, 5)
}

// testExpClosedMessage is the closed list of messages this file adds.
var testExpClosedMessage = regexp.MustCompile(`^(` + testMsgParse + `|` + testMsgHeader + `|` + testMsgLimit +
	`|` + testMsgNoName + `|` + testMsgDuplicate + `) in app/suiro-expectations\.yaml(:[0-9]+)?$`)

func TestExpectationsMessagesCarryNoContent(t *testing.T) {
	const plant = "PLANTED-MARKER"
	cases := map[string]string{
		"syntax error":      testExpHead + plant + ": y: z\n",
		"key twice":         testExpHead + plant + ": 1\n" + plant + ": 2\n",
		"unknown key":       testExpHead + plant + ": 1\n",
		"unknown alias":     testExpHead + "expectations: *" + plant + "\n",
		"second document":   testEntries("a") + "---\n" + plant + "\n",
		"header":            "apiVersion: " + plant + "\nkind: " + plant + "\n",
		"over the limit":    testEntries(plant+"1", plant+"2", plant+"3"),
		"unnamed":           testExpList + "- " + plant + "\n",
		"duplicate":         testEntries(plant, plant),
		"expectations text": testExpHead + "expectations: " + plant + "\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			res := testRender(t, func(o *Options) { o.ExpectationsLimit = 2 }, testExpRequest(doc))
			if len(res.Problems) != 1 {
				t.Fatalf("problems = %+v, want one warning", res.Problems)
			}
			p := res.Problems[0]
			if p.Reason != model.ReasonExpectationsInvalid {
				t.Errorf("reason = %q", p.Reason)
			}
			if strings.Contains(p.Message, plant) {
				t.Errorf("message %q holds file content", p.Message)
			}
			if !testExpClosedMessage.MatchString(p.Message) {
				t.Errorf("message %q is not one of the fixed templates", p.Message)
			}
		})
	}
}

func TestExpectationsTruncatedEndsTheJob(t *testing.T) {
	// The manifest's namespace warning is dropped with the objects.
	manifest := strings.ReplaceAll(testCM("m"), "namespace: default", "namespace: elsewhere")
	for _, tc := range []struct{ path, manifest, file string }{
		{"app", "app/m.yaml", testExpFile},
		{"", "m.yaml", "suiro-expectations.yaml"},
	} {
		t.Run("path "+tc.path, func(t *testing.T) {
			files := append(testFiles(tc.manifest, manifest), rpc.File{Path: tc.file, Truncated: true})
			res := testRender(t, nil, testRequest(tc.path, files...))
			wantProblem(t, res, model.ReasonRenderLimit, "file sent truncated in "+tc.file,
				&model.Origin{Source: testSource, File: tc.file})
		})
	}
}

// testBigEntry keeps a port beyond 2^53; its mapping starts on line 5.
const testBigEntry = testExpList + "- name: fine\n" +
	"- name: big\n  ports: [{protocol: tcp, from: 9007199254740993, to: 9007199254740993}]\n"

func TestExpectationsNumberTooLarge(t *testing.T) {
	t.Run("kept field ends the job", func(t *testing.T) {
		manifest := strings.ReplaceAll(testCM("m"), "namespace: default", "namespace: elsewhere")
		res := testRender(t, nil, testRequest("app", testFiles("app/m.yaml", manifest, testExpFile, testBigEntry)...))
		wantProblem(t, res, model.ReasonNumberTooLarge,
			"number beyond 2^53 in a kept field in "+testExpFile+":5", testOrigin(testExpFile, 5))
	})
	t.Run("unknown entry field is dropped", func(t *testing.T) {
		doc := testExpList + "- name: a\n  note: 9007199254740993\n"
		want := append(testManifestObjects(t), wantEntries(t, testExpFile, doc)...)
		res := testRender(t, nil, testExpRequest(doc))
		wantNoProblems(t, res)
		wantObjectsEqual(t, res.Objects, want)
	})
	t.Run("invalid file is never reduced", func(t *testing.T) {
		testRunInvalid(t, nil, []testInvalidCase{
			{"duplicate name", testBigEntry + "- name: fine\n", testMsgDuplicate, 7},
		})
	})
}

func TestExpectationsManifestProblemComesAlone(t *testing.T) {
	files := map[string]rpc.File{
		"valid":     {Path: testExpFile, Content: []byte(testEntries("a"))},
		"invalid":   {Path: testExpFile, Content: []byte("x: y: z\n")},
		"truncated": {Path: testExpFile, Truncated: true},
		"too large": {Path: testExpFile, Content: []byte(testBigEntry)},
	}
	for name, f := range files {
		t.Run(name, func(t *testing.T) {
			// z.yaml sorts after the expectations file.
			for _, m := range []string{"app/m.yaml", "app/z.yaml"} {
				res := testRender(t, nil, testRequest("app", append(testFiles(m, "x: y: z\n"), f)...))
				wantProblem(t, res, model.ReasonRenderFailed, "invalid YAML in "+m+":1", testOrigin(m, 1))
			}
		})
	}
}

func TestExpectationsParseEdgeCases(t *testing.T) {
	lines := func(ls ...string) string { return strings.Join(ls, "\n") + "\n" }
	testRunInvalid(t, nil, []testInvalidCase{
		{"alias key duplicating a name", lines("apiVersion: suiro/v1", "kind: Expectations", "expectations:",
			"- &n name: a", "- name: b", "  *n : c"), testMsgParse, 6},
		{"alias key at the top level", lines("apiVersion: suiro/v1", "kind: &k Expectations", "*k : x",
			"expectations: []"), testMsgParse, 3},
		{"alias key that repeats nothing", lines("apiVersion: suiro/v1", "kind: Expectations", "expectations:",
			"- name: a", "  &t team: x", "- name: b", "  *t : z"), testMsgParse, 7},
		{"repeated key inside an entry comes first", lines("apiVersion: suiro/v1", "kind: Expectations",
			"expectations:", "- name: a", "  name: b", "kind: Expectations"), testMsgParse, 5},
		{"repeated key at the top level comes first", lines("apiVersion: suiro/v1", "apiVersion: suiro/v1",
			"kind: Expectations", "expectations:", "- name: a", "  name: b"), testMsgParse, 2},
		{"repeated key decides over an earlier unknown key", lines("apiVersion: suiro/v1", "extra: 1",
			"kind: Expectations", "expectations:", "- name: a", "  name: b"), testMsgParse, 6},
		{"no content line", "#\n\t# x\n", testMsgParse, 2},
		{"error without a line", lines("apiVersion: suiro/v1", "kind: Expectations", "expectations:",
			"- name: !!int abc"), testMsgParse, 1},
		{"error without a line after empty documents", lines("---", "---", "apiVersion: suiro/v1",
			"kind: Expectations", "expectations:", "- name: !!int abc"), testMsgParse, 3},
	})
}

func TestExpectationsAliasValues(t *testing.T) {
	doc := testExpList + "- name: a\n  ports: &p [{protocol: tcp, from: 80, to: 80}]\n" +
		"- name: b\n  ports: *p\n"
	want := append(testManifestObjects(t), wantEntries(t, testExpFile, doc)...)
	res := testRender(t, nil, testExpRequest(doc))
	wantNoProblems(t, res)
	wantObjectsEqual(t, res.Objects, want)
}

func TestExpectationsLineBreaksAndEmptyDocuments(t *testing.T) {
	const empties = "---\n---\n" + testExpList + "- name: a\n- name: b\n"
	cases := []struct {
		name, doc string
		names     []string
		lines     []int
	}{
		{"empty documents first", empties, []string{"a", "b"}, []int{6, 7}},
		{"empty documents first, CRLF", strings.ReplaceAll(empties, "\n", "\r\n"), []string{"a", "b"}, []int{6, 7}},
		{"empty documents first, lone CR", strings.ReplaceAll(empties, "\n", "\r"), []string{"a", "b"}, []int{6, 7}},
		{"comments and empty documents first",
			"# c\n---\n# d\n---\n" + testExpList + "- name: a\n",
			[]string{"a"}, []int{8}},
		{"lone CR breaks",
			"apiVersion: suiro/v1\rkind: Expectations\rexpectations:\r- name: a\r",
			[]string{"a"}, []int{4}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testExpRequest(tc.doc))
			wantNoProblems(t, res)
			// The oracle does not read empty documents: it reads the plain file
			// and the expected lines are set here.
			want := wantEntries(t, testExpFile, testEntries(tc.names...))
			for i := range want {
				want[i].Origin.Line = tc.lines[i]
			}
			got := res.Objects
			if len(got) != 1+len(tc.lines) {
				t.Fatalf("objects = %v, want the manifest and %d entries", testKeys(got), len(tc.lines))
			}
			for i, l := range tc.lines {
				if got[i+1].Origin.Line != l {
					t.Errorf("entry %d line = %d, want %d", i, got[i+1].Origin.Line, l)
				}
			}
			wantObjectsEqual(t, got, append(testManifestObjects(t), want...))
		})
	}
}

func TestExpectationsTruncatedValidFile(t *testing.T) {
	files := append(testFiles("app/m.yaml", testCM("m")),
		rpc.File{Path: testExpFile, Content: []byte(testEntries("a")), Truncated: true})
	res := testRender(t, nil, testRequest("app", files...))
	wantProblem(t, res, model.ReasonRenderLimit, "file sent truncated in "+testExpFile,
		&model.Origin{Source: testSource, File: testExpFile})
}
