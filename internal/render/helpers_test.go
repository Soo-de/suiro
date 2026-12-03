package render

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testSource model.SourceID = "git:app"

// testOptions are generous limits; tests lower the one under test.
func testOptions() Options {
	return Options{
		Timeout:           10e9,
		MemoryLimit:       1 << 30,
		Workers:           1,
		ObjectLimit:       1000,
		MessageLimit:      1 << 20,
		ExpectationsLimit: 100,
	}
}

func testService(t *testing.T, mod func(*Options)) *Service {
	t.Helper()
	o := testOptions()
	if mod != nil {
		mod(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// testFiles builds files from alternating path, content arguments.
func testFiles(pairs ...string) []rpc.File {
	var out []rpc.File
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, rpc.File{Path: pairs[i], Content: []byte(pairs[i+1])})
	}
	return out
}

func testRequest(path string, files ...rpc.File) rpc.RenderRequest {
	return rpc.RenderRequest{Source: testSource, Kind: model.RenderPlain, Path: path, Namespace: "default", Files: files}
}

func testRender(t *testing.T, mod func(*Options), req rpc.RenderRequest) rpc.RenderResult {
	t.Helper()
	res, err := testService(t, mod).Render(context.Background(), req)
	if err != nil {
		t.Fatalf("Render: unexpected error %v", err)
	}
	return res
}

// testLoadTree reads testdata/plain/<dir> as a repository tree.
func testLoadTree(t *testing.T, dir string) []rpc.File {
	t.Helper()
	root := filepath.Join("testdata", "plain", dir)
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

func testContent(files []rpc.File, path string) string {
	for _, f := range files {
		if f.Path == path {
			return string(f.Content)
		}
	}
	return ""
}

// wantProblem checks the failure shape: no objects and one input-level
// Problem about testSource.
func wantProblem(t *testing.T, res rpc.RenderResult, reason model.ReasonCode, message string, origin *model.Origin) {
	t.Helper()
	if res.Objects != nil {
		t.Errorf("Objects = %d objects, want nil", len(res.Objects))
	}
	if len(res.Problems) != 1 {
		t.Fatalf("Problems = %+v, want exactly one", res.Problems)
	}
	p := res.Problems[0]
	if p.Reason != reason {
		t.Errorf("Reason = %q, want %q (message %q)", p.Reason, reason, p.Message)
	}
	if p.Message != message {
		t.Errorf("Message = %q, want %q", p.Message, message)
	}
	if p.Subject != string(testSource) {
		t.Errorf("Subject = %q, want %q", p.Subject, testSource)
	}
	if !reflect.DeepEqual(p.Origin, origin) {
		t.Errorf("Origin = %+v, want %+v", p.Origin, origin)
	}
	if lv := model.LevelOf(p.Reason); lv != model.LevelInput {
		t.Errorf("level of %q = %q, want input", p.Reason, lv)
	}
}

func testOrigin(file string, line int) *model.Origin {
	return &model.Origin{Source: testSource, File: file, Line: line}
}

// wantSnapshotObjects returns what testutil.Snapshot reads from each named
// file (every namespace written): file by file in the given order, and by
// line within a file, which is the renderer's output order.
func wantSnapshotObjects(t *testing.T, files []rpc.File, paths ...string) []model.Object {
	t.Helper()
	var out []model.Object
	for _, p := range paths {
		s := testutil.Snapshot(t, model.ReadKey{Source: testSource}, p, testContent(files, p))
		objs := slices.Clone(s.Objects)
		slices.SortFunc(objs, func(a, b model.Object) int { return a.Origin.Line - b.Origin.Line })
		out = append(out, objs...)
	}
	return out
}

func testJSONEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(x, y)
}

func wantObjectsEqual(t *testing.T, got, want []model.Object) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d objects, want %d:\n got %v\nwant %v", len(got), len(want), testKeys(got), testKeys(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Kind != w.Kind || g.Key != w.Key || g.Origin != w.Origin {
			t.Errorf("object %d = {%s %s %+v}, want {%s %s %+v}", i, g.Kind, g.Key, g.Origin, w.Kind, w.Key, w.Origin)
			continue
		}
		if !testJSONEqual(g.Body, w.Body) {
			t.Errorf("object %d (%s) body = %s, want %s", i, g.Key, g.Body, w.Body)
		}
	}
}

// wantInvalidExpectations checks that problems is exactly the one warning for
// an invalid expectations file; line 0 means the message names no line.
func wantInvalidExpectations(t *testing.T, problems []model.Problem, file, text string, line int) {
	t.Helper()
	if len(problems) != 1 {
		t.Fatalf("Problems = %+v, want exactly one warning", problems)
	}
	wantExpectationsWarning(t, problems[0], file, text, line)
}

func wantExpectationsWarning(t *testing.T, got model.Problem, file, text string, line int) {
	t.Helper()
	message := text + " in " + file
	if line > 0 {
		message += ":" + strconv.Itoa(line)
	}
	want := model.Problem{
		Reason:  model.ReasonExpectationsInvalid,
		Subject: file,
		Message: message,
		Origin:  testOrigin(file, line),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("warning = %+v (origin %+v), want %+v (origin %+v)", got, got.Origin, want, want.Origin)
	}
	if lv := model.LevelOf(got.Reason); lv != model.LevelWarning {
		t.Errorf("level of %q = %q, want warning", got.Reason, lv)
	}
}

func testKeys(objs []model.Object) []model.ObjectKey {
	var ks []model.ObjectKey
	for _, o := range objs {
		ks = append(ks, o.Key)
	}
	return ks
}
