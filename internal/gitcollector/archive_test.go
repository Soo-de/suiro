package gitcollector

import (
	"archive/tar"
	"bytes"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Sources: GitHub REST "Get a tree" (recursive; truncated; 100,000 entries /
// 7 MB); git's canon_mode; git-archive(1) for the layout; gitattributes(5)
// export-ignore, export-subst, ident, eol; the git-lfs pointer spec v1;
// Pro Git 10.2 for blob IDs.

// testRendered returns the one request the renderer got.
func testRendered(t *testing.T, e *testEnv) rpc.RenderRequest {
	t.Helper()
	reqs := e.renderer.requests()
	if len(reqs) != 1 {
		t.Fatalf("the renderer got %d requests, want 1", len(reqs))
	}
	return reqs[0]
}

func testFileAt(req rpc.RenderRequest, path string) (rpc.File, bool) {
	for _, f := range req.Files {
		if f.Path == path {
			return f, true
		}
	}
	return rpc.File{}, false
}

func testNoTarball(t *testing.T, e *testEnv) {
	t.Helper()
	if n := len(e.gh.requestsTo(fakeEndpointTarball)); n != 0 {
		t.Errorf("%d tarball requests, want none", n)
	}
}

// testPublished checks a snapshot that carries only input-level problems:
// no objects, the renderer not called, and the envelope of a complete read.
func testPublished(t *testing.T, e *testEnv, snap model.Snapshot, want ...model.Problem) {
	t.Helper()
	if len(snap.Objects) != 0 {
		t.Errorf("objects = %d, want none", len(snap.Objects))
	}
	testWantProblems(t, snap.Problems, want...)
	testNoRenderer(t, e)
	testEnvelope(t, snap, e.gh.sha)
}

func testRenderLimit(text string) model.Problem {
	return testSourceProblem(model.ReasonRenderLimit, text)
}

func TestTreeAndTarballAddressTheResolvedCommit(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.refs["main"] = testSHA(5)
	e.mustRead(testSource("app"))
	trees := e.gh.requestsTo(fakeEndpointTree)
	if len(trees) != 1 || trees[0].Path != "/repos/acme/payments/git/trees/"+testSHA(5) || trees[0].Query != "recursive=1" {
		t.Errorf("tree requests = %+v", trees)
	}
	tars := e.gh.requestsTo(fakeEndpointTarball)
	if len(tars) != 1 || tars[0].Path != "/repos/acme/payments/tarball/"+testSHA(5) {
		t.Errorf("tarball requests = %+v", tars)
	}
}

func TestTreeTruncatedPublishesAProblem(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.treeEdit = func(a *fakeTreeAnswer) { a.Truncated = true }
	snap := e.mustRead(testSource("app"))
	testPublished(t, e, snap, testRenderLimit("repository tree too large to list"))
	testNoTarball(t, e)
}

func TestTreeAnswerOver64MiB(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.treeBody = func() []byte {
		return []byte(`{"truncated":false,"tree":[],"pad":"` + strings.Repeat("a", 64<<20+1024) + `"}`)
	}
	snap := e.mustRead(testSource("app"))
	testPublished(t, e, snap, testRenderLimit("repository tree too large to list"))
	testNoTarball(t, e)
}

func TestArchiveLimitAgainstTheTreeTotal(t *testing.T) {
	tree := func() *fakeTree {
		return fakeNewTree().file("app/a.yaml", "0123456789").file("app/b.yaml", "0123456789")
	}
	t.Run("one byte over", func(t *testing.T) {
		e := testNewEnv(t, tree())
		e.cfg.ArchiveLimit = 19
		snap := e.mustRead(testSource("app"))
		testPublished(t, e, snap, testRenderLimit("repository over the archive limit"))
		testNoTarball(t, e)
	})
	t.Run("exactly the limit", func(t *testing.T) {
		e := testNewEnv(t, tree())
		e.cfg.ArchiveLimit = 20
		snap := e.mustRead(testSource("app"))
		if len(snap.Problems) != 0 {
			t.Errorf("problems = %s", testFmtProblems(snap.Problems))
		}
		if n := len(e.gh.requestsTo(fakeEndpointTarball)); n != 1 {
			t.Errorf("%d tarball requests, want 1", n)
		}
		testRendered(t, e)
	})
}

func TestPathBytesAloneOverTheMessageLimit(t *testing.T) {
	tree := func() *fakeTree { return fakeNewTree().file("app/a.yaml", "").file("app/b.yaml", "") }
	t.Run("over", func(t *testing.T) {
		e := testNewEnv(t, tree())
		e.cfg.MessageLimit = len("app/a.yaml") + len("app/b.yaml") - 1
		snap := e.mustRead(testSource("app"))
		testPublished(t, e, snap, testRenderLimit("request over the message size limit"))
		testNoTarball(t, e)
	})
	t.Run("exactly", func(t *testing.T) {
		e := testNewEnv(t, tree())
		e.cfg.MessageLimit = len("app/a.yaml") + len("app/b.yaml")
		snap := e.mustRead(testSource("app"))
		testNoRenderLimit(t, snap)
		testRendered(t, e)
	})
	t.Run("symlink and directory paths are not counted", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/a.yaml", "").link("app/a-very-long-link-name.yaml", "a.yaml"))
		e.cfg.MessageLimit = len("app/a.yaml") + len("app/a-very-long-link-name.yaml")
		snap := e.mustRead(testSource("app"))
		testNoRenderLimit(t, snap)
		testRendered(t, e)
	})
}

func TestSubmodules(t *testing.T) {
	tree := func() *fakeTree {
		return fakeNewTree().file("app/a.yaml", "a: 1\n").file("vendor/readme", "r").gitlink("vendor/lib")
	}
	gitlink := func(path string) model.Problem {
		return model.Problem{
			Reason:  model.ReasonSubmoduleUnread,
			Subject: string(testSourceID),
			Message: "submodule not read in " + path,
			Origin:  &model.Origin{Source: testSourceID, File: path},
		}
	}
	t.Run("outside Path is no problem and is not sent", func(t *testing.T) {
		e := testNewEnv(t, tree())
		snap := e.mustRead(testSource("app"))
		testWantProblems(t, snap.Problems)
		req := testRendered(t, e)
		if _, ok := testFileAt(req, "vendor/lib"); ok {
			t.Error("the submodule was sent")
		}
		if _, ok := testFileAt(req, "vendor/readme"); !ok {
			t.Error("a regular file next to it was not sent")
		}
	})
	t.Run("a sibling with the same name prefix is outside", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/a.yaml", "a").gitlink("app2/lib"))
		snap := e.mustRead(testSource("app"))
		testWantProblems(t, snap.Problems)
	})
	for _, path := range []string{"", ".", "vendor", "vendor/lib"} {
		t.Run("at or under Path "+path, func(t *testing.T) {
			e := testNewEnv(t, tree())
			snap := e.mustRead(testSource(path))
			testPublished(t, e, snap, gitlink("vendor/lib"))
			testNoTarball(t, e)
		})
	}
	t.Run("two under Path are sorted", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/a.yaml", "a").gitlink("app/z").gitlink("app/m/n"))
		snap := e.mustRead(testSource("app"))
		testPublished(t, e, snap, gitlink("app/m/n"), gitlink("app/z"))
	})
}

func TestSourcePathMissing(t *testing.T) {
	want := model.Problem{Reason: model.ReasonSourcePathMissing, Subject: string(testSourceID), Message: "source path not found"}
	tests := []struct {
		name string
		tree *fakeTree
		path string
	}{
		{"missing", fakeNewTree().file("app/a.yaml", "a"), "apps/web"},
		{"regular file", fakeNewTree().file("apps/web", "a: 1\n"), "apps/web"},
		{"executable file", fakeNewTree().exec("apps/web", "#!/bin/sh\n"), "apps/web"},
		{"symbolic link", fakeNewTree().file("real/x.yaml", "a").link("apps/web", "../real"), "apps/web"},
		{"parent is a file", fakeNewTree().file("apps", "x"), "apps/web"},
		{"prefix of a sibling only", fakeNewTree().file("apps/web2/a.yaml", "a"), "apps/web"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, tc.tree)
			snap := e.mustRead(testSource(tc.path))
			testPublished(t, e, snap, want)
			if snap.Problems[0].Origin != nil {
				t.Errorf("the problem has an Origin: %+v", snap.Problems[0].Origin)
			}
			testNoTarball(t, e)
		})
	}
}

func TestTheFirstStoppingStepWins(t *testing.T) {
	t.Run("path missing before the archive limit", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("a/big", strings.Repeat("x", 50)))
		e.cfg.ArchiveLimit = 10
		snap := e.mustRead(testSource("nope"))
		testPublished(t, e, snap, model.Problem{Reason: model.ReasonSourcePathMissing, Subject: string(testSourceID), Message: "source path not found"})
	})
	t.Run("submodule before the archive limit", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("a/big", strings.Repeat("x", 50)).gitlink("a/mod"))
		e.cfg.ArchiveLimit = 10
		snap := e.mustRead(testSource("a"))
		if len(snap.Problems) != 1 || snap.Problems[0].Reason != model.ReasonSubmoduleUnread {
			t.Errorf("problems = %s", testFmtProblems(snap.Problems))
		}
	})
	t.Run("truncated listing before the submodule", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("a/x", "x").gitlink("a/mod"))
		e.gh.treeEdit = func(a *fakeTreeAnswer) { a.Truncated = true }
		snap := e.mustRead(testSource("a"))
		testPublished(t, e, snap, testRenderLimit("repository tree too large to list"))
	})
	t.Run("archive limit before path bytes", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/long-file-name.yaml", strings.Repeat("x", 50)))
		e.cfg.ArchiveLimit = 10
		e.cfg.MessageLimit = 5
		snap := e.mustRead(testSource("app"))
		testPublished(t, e, snap, testRenderLimit("repository over the archive limit"))
	})
}

func testEditEntry(a *fakeTreeAnswer, path string, f func(*fakeTreeEntry)) {
	for i := range a.Tree {
		if a.Tree[i].Path == path {
			f(&a.Tree[i])
			return
		}
	}
	panic("testEditEntry: no entry " + path)
}

func TestInvalidTreeEntriesAreErrors(t *testing.T) {
	sha := testBlobID([]byte("x"))
	size := int64(1)
	add := func(e fakeTreeEntry) func(*fakeTreeAnswer) {
		return func(a *fakeTreeAnswer) { a.Tree = append(a.Tree, e) }
	}
	blob := func(path string) fakeTreeEntry {
		return fakeTreeEntry{Path: path, Mode: "100644", Type: "blob", SHA: sha, Size: &size}
	}
	tests := []struct {
		name string
		edit func(*fakeTreeAnswer)
	}{
		{".git/config", add(blob(".git/config"))},
		{"a/.GIT/x", add(blob("a/.GIT/x"))},
		{"dotdot", add(blob("../x"))},
		{"absolute", add(blob("/x"))},
		{"empty segment", add(blob("a//b"))},
		{"dot segment", add(blob("a/./b"))},
		{"empty path", add(blob(""))},
		{"duplicate", func(a *fakeTreeAnswer) { a.Tree = append(a.Tree, blob("app/np.yaml")) }},
		{"blob without size", add(fakeTreeEntry{Path: "x.yaml", Mode: "100644", Type: "blob", SHA: sha})},
		{"mode 100600 with type tree", add(fakeTreeEntry{Path: "dirx", Mode: "100600", Type: "tree", SHA: sha})},
		{"mode 777777", add(fakeTreeEntry{Path: "x.yaml", Mode: "777777", Type: "blob", SHA: sha, Size: &size})},
		{"unknown type", add(fakeTreeEntry{Path: "x.yaml", Mode: "100644", Type: "tag", SHA: sha, Size: &size})},
		{"mode not octal", add(fakeTreeEntry{Path: "x.yaml", Mode: "rw-r--r--", Type: "blob", SHA: sha, Size: &size})},
		{"sha too short", add(fakeTreeEntry{Path: "x.yaml", Mode: "100644", Type: "blob", SHA: sha[:39], Size: &size})},
		{"blob below a blob", add(blob("README.md/x"))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.treeEdit = tc.edit
			snap, err := e.read(testSource("app"))
			if err == nil {
				t.Fatalf("want an error, got %+v", snap)
			}
			testNoLeak(t, err)
			testNoTarball(t, e)
			testNoRenderer(t, e)
		})
	}
}

func TestTreeMode100664IsARegularFile(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.treeEdit = func(a *fakeTreeAnswer) {
		testEditEntry(a, "app/np.yaml", func(en *fakeTreeEntry) { en.Mode = "100664" })
	}
	e.mustRead(testSource("app"))
	f, ok := testFileAt(testRendered(t, e), "app/np.yaml")
	if !ok || f.Truncated || string(f.Content) != "kind: NetworkPolicy\n" {
		t.Errorf("app/np.yaml = %+v (found %v)", f, ok)
	}
}

func TestArchiveLayoutBecomesFiles(t *testing.T) {
	tree := fakeNewTree().
		file("app/np.yaml", "kind: NetworkPolicy\n").
		exec("app/run.sh", "#!/bin/sh\n").
		file("base/cm.yaml", "kind: ConfigMap\n").
		link("app/cm.yaml", "../base/cm.yaml").
		file("README.md", "# payments\n").
		file("docs/deep/er/x.md", "x\n").
		gitlink("vendor/lib")
	e := testNewEnv(t, tree)
	snap := e.mustRead(testSource("app"))
	testWantProblems(t, snap.Problems)
	req := testRendered(t, e)
	testSameFiles(t, req.Files, []rpc.File{
		wantSent("README.md", "# payments\n"),
		wantSent("app/cm.yaml", "kind: ConfigMap\n"),
		wantSent("app/np.yaml", "kind: NetworkPolicy\n"),
		wantSent("app/run.sh", "#!/bin/sh\n"),
		wantSent("base/cm.yaml", "kind: ConfigMap\n"),
		wantSent("docs/deep/er/x.md", "x\n"),
	})
}

func TestArchivePrefixSpelling(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.archivePrefix = "Acme-Payments-" + e.gh.sha[:7]
	e.mustRead(testSource("app"))
	if _, ok := testFileAt(testRendered(t, e), "app/np.yaml"); !ok {
		t.Error("app/np.yaml was not found under the prefix")
	}
}

func TestInvalidArchivesAreErrors(t *testing.T) {
	prefix := "acme-payments-" + testSHA(1)[:7]
	tests := []struct {
		name string
		edit func([]testTarEntry) []testTarEntry
	}{
		{"second top-level directory", func(es []testTarEntry) []testTarEntry {
			return append(es, testTarEntry{Name: "other-top-1234567/app/np.yaml", Type: tar.TypeReg, Content: []byte("x")})
		}},
		{"a file at the archive root", func(es []testTarEntry) []testTarEntry {
			return append(es, testTarEntry{Name: "stray.txt", Type: tar.TypeReg, Content: []byte("x")})
		}},
		{"entry not in the tree", func(es []testTarEntry) []testTarEntry {
			return append(es, testTarEntry{Path: "app/extra.yaml", Type: tar.TypeReg, Content: []byte("x")})
		}},
		{"the same path twice", func(es []testTarEntry) []testTarEntry {
			return append(es, testTarEntry{Path: "app/np.yaml", Type: tar.TypeReg, Content: []byte("kind: NetworkPolicy\n")})
		}},
		{"hard link", func(es []testTarEntry) []testTarEntry {
			return append(es, testTarEntry{Path: "app/hard", Type: tar.TypeLink, Linkname: prefix + "/app/np.yaml"})
		}},
		{"character device", func(es []testTarEntry) []testTarEntry {
			return append(es, testTarEntry{Path: "app/null", Type: tar.TypeChar})
		}},
		{"regular file where the tree has a symlink", func(es []testTarEntry) []testTarEntry {
			out := testDrop(es, "app/l")
			return append(out, testTarEntry{Path: "app/l", Type: tar.TypeReg, Content: []byte("np.yaml")})
		}},
		{"symlink where the tree has a regular file", func(es []testTarEntry) []testTarEntry {
			out := testDrop(es, "app/np.yaml")
			return append(out, testTarEntry{Path: "app/np.yaml", Type: tar.TypeSymlink, Linkname: "svc.yaml"})
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, testApp().link("app/l", "np.yaml"))
			e.gh.archiveEdit = tc.edit
			snap, err := e.read(testSource("app"))
			if err == nil {
				t.Fatalf("want an error, got %+v", snap)
			}
			if snap.Digest != "" || snap.Problems != nil {
				t.Errorf("an error comes with the zero snapshot, got %+v", snap)
			}
			testNoLeak(t, err)
			testNoRenderer(t, e)
		})
	}
}

func TestArchiveNameThatIsNotUTF8IsIgnored(t *testing.T) {
	e := testNewEnv(t, testApp())
	e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry {
		return append(es, testTarEntry{Name: "acme-payments-" + testSHA(1)[:7] + "/app/b\xffd.yaml", Type: tar.TypeReg, Content: []byte("x")})
	}
	e.mustRead(testSource("app"))
	req := testRendered(t, e)
	for _, f := range req.Files {
		if strings.Contains(f.Path, "\xff") {
			t.Errorf("sent %q", f.Path)
		}
	}
	if _, ok := testFileAt(req, "app/np.yaml"); !ok {
		t.Error("app/np.yaml is missing")
	}
}

func TestExportIgnoredFilesAreSentTruncated(t *testing.T) {
	tree := testApp().file(".gitattributes", "docs/ export-ignore\n")
	e := testNewEnv(t, tree)
	e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testDrop(es, "app/np.yaml", ".gitattributes") }
	snap := e.mustRead(testSource("app"))
	testWantProblems(t, snap.Problems)
	req := testRendered(t, e)
	testSameFiles(t, req.Files, []rpc.File{
		wantCut(".gitattributes"),
		wantSent("README.md", "# payments\n"),
		wantCut("app/np.yaml"),
		wantSent("app/svc.yaml", "kind: Service\n"),
	})
}

func TestArchivedContentIsUsedOnlyWhenItIsTheBlob(t *testing.T) {
	const lf = "a: 1\nb: 2\n"
	tests := []struct {
		name     string
		blob     string
		archived string
		want     rpc.File
	}{
		{"export-subst changes the bytes", "id: $Format:%H$\n", "id: 0123456789abcdef\n", wantCut("app/f.yaml")},
		{"ident changes the bytes", "v: $Id$\n", "v: $Id: f.yaml abc $\n", wantCut("app/f.yaml")},
		{"same size but different", "a: 1\n", "a: 2\n", wantCut("app/f.yaml")},
		{"CRLF working-tree conversion is undone", lf, "a: 1\r\nb: 2\r\n", wantSent("app/f.yaml", lf)},
		{"a blob with CRLF archived identically", "a\r\nb\r\n", "a\r\nb\r\n", wantSent("app/f.yaml", "a\r\nb\r\n")},
		{"CRLF that is not the inverse", "a: 1\n", "a: 2\r\n", wantCut("app/f.yaml")},
		{"exactly twice the tree size", "\n\n\n", "\r\n\r\n\r\n", wantSent("app/f.yaml", "\n\n\n")},
		{"over twice the tree size", "a: 1\n", "a: 1\n" + strings.Repeat("x", 100), wantCut("app/f.yaml")},
		{"LFS pointer archived as is", testLFSPointer(), testLFSPointer(), wantCut("app/f.yaml")},
		{"LFS content archived in place of the pointer", testLFSPointer(), "the real large file content\n", wantCut("app/f.yaml")},
		{"YAML that starts with a version key", "version: https://git-lfs.github.com/spec/v1\nk: v\n", "version: https://git-lfs.github.com/spec/v1\nk: v\n", wantSent("app/f.yaml", "version: https://git-lfs.github.com/spec/v1\nk: v\n")},
		{"unchanged", lf, lf, wantSent("app/f.yaml", lf)},
		{"empty file", "", "", wantSent("app/f.yaml", "")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, fakeNewTree().file("app/f.yaml", tc.blob))
			e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testSetContent(es, "app/f.yaml", tc.archived) }
			snap := e.mustRead(testSource("app"))
			testWantProblems(t, snap.Problems)
			f, ok := testFileAt(testRendered(t, e), "app/f.yaml")
			if !ok {
				t.Fatal("app/f.yaml was not sent")
			}
			testSameFiles(t, []rpc.File{f}, []rpc.File{tc.want})
		})
	}
}

func TestConvertedContentDoesNotKeepTheArchivedBuffer(t *testing.T) {
	lf := strings.Repeat("\n", 100000)
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	e := testNewEnv(t, fakeNewTree().file("app/f.yaml", lf))
	e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testSetContent(es, "app/f.yaml", crlf) }
	snap := e.mustRead(testSource("app"))
	testWantProblems(t, snap.Problems)
	f, ok := testFileAt(testRendered(t, e), "app/f.yaml")
	if !ok {
		t.Fatal("app/f.yaml was not sent")
	}
	if string(f.Content) != lf {
		t.Fatalf("content is not the LF blob (len %d, want %d)", len(f.Content), len(lf))
	}
	// A retained archived buffer would have about twice the length.
	if cap(f.Content) >= len(f.Content)*3/2 {
		t.Errorf("cap(Content) = %d for len %d: the archived buffer is kept", cap(f.Content), len(f.Content))
	}
}

func testLFSPointer() string {
	return "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("ef", 32) + "\nsize 12345\n"
}

func TestFileLimitIsAppliedToTheTreeSize(t *testing.T) {
	t.Run("one byte over is truncated even if the archive differs", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/f.yaml", "0123456789A"))
		e.cfg.FileLimit = 10
		e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry {
			return testSetContent(es, "app/f.yaml", "something else entirely\n")
		}
		snap := e.mustRead(testSource("app"))
		testWantProblems(t, snap.Problems)
		testSameFiles(t, testRendered(t, e).Files, []rpc.File{wantCut("app/f.yaml")})
	})
	t.Run("exactly the limit is sent", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/f.yaml", "0123456789"))
		e.cfg.FileLimit = 10
		e.mustRead(testSource("app"))
		testSameFiles(t, testRendered(t, e).Files, []rpc.File{wantSent("app/f.yaml", "0123456789")})
	})
	t.Run("a truncated file adds only its path to the request size", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/f.yaml", strings.Repeat("x", 500)))
		e.cfg.FileLimit = 10
		e.cfg.MessageLimit = len("app/f.yaml")
		snap := e.mustRead(testSource("app"))
		testNoRenderLimit(t, snap)
		testRendered(t, e)
	})
}

func TestArchivedBytesOverTheArchiveLimit(t *testing.T) {
	// The tree total is 8 bytes; the CRLF archive carries 12.
	e := testNewEnv(t, fakeNewTree().file("app/f.yaml", "a\nb\nc\nd\n"))
	e.cfg.ArchiveLimit = 10
	e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry {
		return testSetContent(es, "app/f.yaml", "a\r\nb\r\nc\r\nd\r\n")
	}
	snap := e.mustRead(testSource("app"))
	testPublished(t, e, snap, testRenderLimit("repository over the archive limit"))
	if n := len(e.gh.requestsTo(fakeEndpointTarball)); n != 1 {
		t.Errorf("%d tarball requests, want 1", n)
	}
}

func TestSkippedEntryDeclaredSizeCountsTowardTheArchiveLimit(t *testing.T) {
	tree := testApp()
	var total int64
	for _, n := range tree.nodes {
		if n.mode == ModeFile || n.mode == ModeExecutable {
			total += int64(len(n.content))
		}
	}
	e := testNewEnv(t, tree)
	e.cfg.ArchiveLimit = total
	e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry {
		// The name is not valid UTF-8, so the entry is skipped; its declared
		// size alone must push the archive over the limit.
		return append(es, testTarEntry{
			Name: "acme-payments-" + testSHA(1)[:7] + "/app/b\xffd.yaml", Type: tar.TypeReg,
			Content: []byte(strings.Repeat("x", 4096)),
		})
	}
	snap := e.mustRead(testSource("app"))
	testPublished(t, e, snap, testRenderLimit("repository over the archive limit"))
}

func TestKeptContentOverTheMessageLimitWhileStreaming(t *testing.T) {
	content := strings.Repeat("x", 43) + "\n"
	tree := func() *fakeTree { return fakeNewTree().file("a.yaml", content).file("b.yaml", content) }
	t.Run("exactly the limit", func(t *testing.T) {
		e := testNewEnv(t, tree())
		e.cfg.MessageLimit = 2 * (len("a.yaml") + len(content))
		snap := e.mustRead(testSource(""))
		testNoRenderLimit(t, snap)
		testRendered(t, e)
	})
	t.Run("one byte more", func(t *testing.T) {
		e := testNewEnv(t, tree())
		e.cfg.MessageLimit = 2*(len("a.yaml")+len(content)) - 1
		snap := e.mustRead(testSource(""))
		testPublished(t, e, snap, testRenderLimit("request over the message size limit"))
		if n := len(e.gh.requestsTo(fakeEndpointTarball)); n != 1 {
			t.Errorf("%d tarball requests, want 1 (the limit shows while streaming)", n)
		}
	})
}

func TestArchivedSymlinks(t *testing.T) {
	t.Run("a link whose target hashes to its tree ID resolves", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("base/cm.yaml", "kind: ConfigMap\n").link("app/l.yaml", "../base/cm.yaml"))
		snap := e.mustRead(testSource("app"))
		testWantProblems(t, snap.Problems)
		f, ok := testFileAt(testRendered(t, e), "app/l.yaml")
		if !ok || string(f.Content) != "kind: ConfigMap\n" {
			t.Errorf("app/l.yaml = %+v (found %v)", f, ok)
		}
	})
	t.Run("absent from the archive and under Path", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("base/cm.yaml", "c").file("app/a.yaml", "a").link("app/l.yaml", "../base/cm.yaml"))
		e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testDrop(es, "app/l.yaml") }
		snap := e.mustRead(testSource("app"))
		testPublished(t, e, snap, testPathProblem(model.ReasonSymlinkUnresolved, "symbolic link does not lead to a file in the repository", "app/l.yaml"))
	})
	t.Run("absent from the archive and outside Path is a warning", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("base/cm.yaml", "c").file("app/a.yaml", "a").link("docs/l.yaml", "../base/cm.yaml"))
		e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testDrop(es, "docs/l.yaml") }
		snap := e.mustRead(testSource("app"))
		testWantProblems(t, snap.Problems, wantSkipped("docs/l.yaml"))
		if _, ok := testFileAt(testRendered(t, e), "docs/l.yaml"); ok {
			t.Error("the unresolved link was sent")
		}
	})
	t.Run("a link that leaves the repository under Path blocks the render", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("app/a.yaml", "a").link("app/etc", "/etc/passwd"))
		snap := e.mustRead(testSource("app"))
		testPublished(t, e, snap, testPathProblem(model.ReasonSymlinkUnresolved, "symbolic link does not lead to a file in the repository", "app/etc"))
	})
	t.Run("a link to a file the archive left out is sent truncated", func(t *testing.T) {
		e := testNewEnv(t, fakeNewTree().file("base/cm.yaml", "c").file("app/a.yaml", "a").link("app/l.yaml", "../base/cm.yaml"))
		e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry { return testDrop(es, "base/cm.yaml") }
		snap := e.mustRead(testSource("app"))
		testWantProblems(t, snap.Problems)
		testSameFiles(t, testRendered(t, e).Files, []rpc.File{wantSent("app/a.yaml", "a"), wantCut("app/l.yaml"), wantCut("base/cm.yaml")})
	})
}

func TestUntouchedArchiveReproducesTheTree(t *testing.T) {
	tree := testApp().exec("run.sh", "#!/bin/sh\n")
	e := testNewEnv(t, tree)
	e.mustRead(testSource(""))
	for p, n := range tree.nodes {
		f, ok := testFileAt(testRendered(t, e), p)
		if !ok || !bytes.Equal(f.Content, n.content) || f.Truncated {
			t.Errorf("%s = %+v (found %v)", p, f, ok)
		}
	}
}

// testNoRenderLimit fails on a render-limit problem. A request of exactly
// the message limit may still give a snapshot-limit problem, since the
// limit also bounds the snapshot.
func testNoRenderLimit(t *testing.T, snap model.Snapshot) {
	t.Helper()
	for _, p := range snap.Problems {
		if p.Reason == model.ReasonRenderLimit {
			t.Errorf("unexpected render-limit problem: %s", testFmtProblems([]model.Problem{p}))
		}
	}
}

// A hard link or device entry whose name is a path in the tree cannot fail as
// "entry not in the tree"; the entry type itself must be refused.
func TestArchiveSpecialEntriesAtTreePathsAreErrors(t *testing.T) {
	prefix := "acme-payments-" + testSHA(1)[:7]
	tests := []struct {
		name  string
		entry testTarEntry
	}{
		{"hard link", testTarEntry{Path: "app/np.yaml", Type: tar.TypeLink, Linkname: prefix + "/app/svc.yaml"}},
		{"character device", testTarEntry{Path: "app/np.yaml", Type: tar.TypeChar}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := testNewEnv(t, testApp())
			e.gh.archiveEdit = func(es []testTarEntry) []testTarEntry {
				return append(testDrop(es, "app/np.yaml"), tc.entry)
			}
			snap, err := e.read(testSource("app"))
			if err == nil {
				t.Fatalf("want an error, got %+v", snap)
			}
			if snap.Digest != "" || snap.Problems != nil {
				t.Errorf("an error comes with the zero snapshot, got %+v", snap)
			}
			testNoLeak(t, err)
			testNoRenderer(t, e)
		})
	}
}
