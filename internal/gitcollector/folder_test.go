package gitcollector

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/testutil"
)

// Sources: the A1-8a contract (folder reading), rpc.Renderer for what a
// request holds, and model.Snapshot for what a published read looks like.
// testutil.Snapshot is the oracle for the objects of plain YAML.

// testFolderWrite puts tree on disk below a new temporary folder.
func testFolderWrite(t *testing.T, tree *fakeTree) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(root, 0o750); err != nil {
		t.Fatal(err)
	}
	for p, n := range tree.nodes {
		full := testFolderPath(t, root, p)
		var err error
		switch n.mode {
		case ModeSymlink:
			err = os.Symlink(string(n.content), full)
		case ModeExecutable:
			err = os.WriteFile(full, n.content, 0o700) //nolint:gosec // an executable fixture
		default:
			err = os.WriteFile(full, n.content, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// testFolderPath returns p below root, with its parent directories made.
func testFolderPath(t *testing.T, root, p string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	return full
}

func testFolderConfig(r rpc.Renderer) FolderConfig {
	return FolderConfig{
		Renderer:     r,
		MessageLimit: 1 << 20,
		ObjectLimit:  100,
		FileLimit:    1 << 20,
		ArchiveLimit: 1 << 30,
		Now:          fakeNewClock().Now,
	}
}

func testOpenFolder(t *testing.T, dir string, cfg FolderConfig) *Folder {
	t.Helper()
	f, err := OpenFolder(dir, cfg)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	if f == nil {
		t.Fatal("OpenFolder returned no folder and no error")
	}
	return f
}

func testFolderRead(t *testing.T, f *Folder, src model.Source) model.Snapshot {
	t.Helper()
	snap, err := f.Read(context.Background(), src)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return snap
}

// testFolderRecorded reads src from tree with a renderer that records.
func testFolderRecorded(t *testing.T, tree *fakeTree, src model.Source, edit func(*FolderConfig)) (model.Snapshot, []rpc.RenderRequest) {
	t.Helper()
	r := &fakeRenderer{}
	cfg := testFolderConfig(r)
	if edit != nil {
		edit(&cfg)
	}
	snap := testFolderRead(t, testOpenFolder(t, testFolderWrite(t, tree), cfg), src)
	return snap, r.requests()
}

func testFolderOneRequest(t *testing.T, reqs []rpc.RenderRequest) rpc.RenderRequest {
	t.Helper()
	if len(reqs) != 1 {
		t.Fatalf("the renderer got %d requests, want 1", len(reqs))
	}
	return reqs[0]
}

// testFolderBlocked checks a read that ends with problems before the render.
func testFolderBlocked(t *testing.T, snap model.Snapshot, reqs []rpc.RenderRequest, reason model.ReasonCode) {
	t.Helper()
	if len(reqs) != 0 {
		t.Errorf("the renderer got %d requests, want none", len(reqs))
	}
	if len(snap.Objects) != 0 {
		t.Errorf("objects = %d, want none", len(snap.Objects))
	}
	if len(snap.Problems) != 1 || snap.Problems[0].Reason != reason {
		t.Fatalf("problems = %s, want only %s", testFmtProblems(snap.Problems), reason)
	}
	testEnvelope(t, snap, "")
}

func TestFolderReadsPlainYAML(t *testing.T) {
	r := testRenderService(t)
	dir := testFolderWrite(t, fakeNewTree().
		file("app/np.yaml", testNetworkPolicy).
		file("app/nested/more.yaml", "# the service and its settings\n"+testService+"---\n"+testConfigMap).
		file("elsewhere/other.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: other, namespace: default}\n"))
	snap := testFolderRead(t, testOpenFolder(t, dir, testFolderConfig(r)), testSource("app"))

	key := model.ReadKey{Source: testSourceID}
	want := slices.Concat(
		testutil.Snapshot(t, key, "app/np.yaml", testNetworkPolicy).Objects,
		testutil.Snapshot(t, key, "app/nested/more.yaml", "# the service and its settings\n"+testService+"---\n"+testConfigMap).Objects,
	)
	slices.SortFunc(want, func(a, b model.Object) int { return cmp.Compare(a.Key, b.Key) })
	if !reflect.DeepEqual(snap.Objects, want) {
		t.Errorf("objects:\n got %+v\nwant %+v", snap.Objects, want)
	}
	testWantProblems(t, snap.Problems)
	testEnvelope(t, snap, "")
}

func TestFolderWithoutNowUsesTheClock(t *testing.T) {
	cfg := testFolderConfig(&fakeRenderer{})
	cfg.Now = nil
	before := time.Now().Add(-time.Second)
	snap := testFolderRead(t, testOpenFolder(t, testFolderWrite(t, testApp()), cfg), testSource("app"))
	if snap.ReadStartedAt.Before(before) || snap.ReadFinishedAt.After(time.Now().Add(time.Second)) {
		t.Errorf("read times %v – %v are not now", snap.ReadStartedAt, snap.ReadFinishedAt)
	}
	testEnvelope(t, snap, "")
}

// A folder and a GitHub read of one tree give one snapshot.
func TestFolderMatchesReader(t *testing.T) {
	cases := map[string]testCase{
		"plain":     testPlainCase(),
		"kustomize": testKustomizeCase(),
		"helm":      testHelmCase(t),
	}
	skipped := testPlainCase()
	skipped.tree.link("docs/broken", "no-such-file")
	cases["plain with a skipped link"] = skipped
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e, svc := testEnvWithService(t, tc.tree)
			fromGitHub := e.mustRead(tc.src)
			cfg := testFolderConfig(svc)
			fromDisk := testFolderRead(t, testOpenFolder(t, testFolderWrite(t, tc.tree), cfg), tc.src)

			if len(fromGitHub.Objects) == 0 {
				t.Fatalf("the Reader made no objects; problems %s", testFmtProblems(fromGitHub.Problems))
			}
			if !reflect.DeepEqual(fromDisk.Objects, fromGitHub.Objects) {
				t.Errorf("objects:\n disk   %+v\n GitHub %+v", fromDisk.Objects, fromGitHub.Objects)
			}
			testWantProblems(t, fromDisk.Problems, fromGitHub.Problems...)
			if fromDisk.Digest != fromGitHub.Digest {
				t.Errorf("digest: disk %s, GitHub %s", fromDisk.Digest, fromGitHub.Digest)
			}
			testEnvelope(t, fromDisk, "")
		})
	}
}

func TestFolderRequestHoldsTheWholeTree(t *testing.T) {
	tree := fakeNewTree().
		file("charts/web/values.yaml", "a: 1\n").
		file("charts/web/Chart.yaml", "name: web\n").
		file("zeta.txt", "z").
		file(".gitignore", "ignored.yaml\n").
		file("ignored.yaml", "k: v\n").
		file(".github/workflows/ci.yaml", "k: v\n").
		file("a/b/c/deep.yaml", "k: v\n").
		exec("run.sh", "#!/bin/sh\n")
	src := testSource("charts/web")
	src.Git.Render = model.RenderHelm
	src.Git.Namespace = "shop"
	src.Git.Helm = &model.HelmSource{ReleaseName: "web", ValueFiles: []string{"values.yaml"}}
	_, reqs := testFolderRecorded(t, tree, src, nil)
	req := testFolderOneRequest(t, reqs)

	if req.Source != testSourceID || req.Kind != model.RenderHelm || req.Path != "charts/web" || req.Namespace != "shop" {
		t.Errorf("request = %q %q %q %q", req.Source, req.Kind, req.Path, req.Namespace)
	}
	if !reflect.DeepEqual(req.Helm, src.Git.Helm) {
		t.Errorf("Helm = %+v, want %+v", req.Helm, src.Git.Helm)
	}
	file := func(path, content string) rpc.File { return rpc.File{Path: path, Content: []byte(content)} }
	testSameFiles(t, req.Files, []rpc.File{
		file(".github/workflows/ci.yaml", "k: v\n"),
		file(".gitignore", "ignored.yaml\n"),
		file("a/b/c/deep.yaml", "k: v\n"),
		file("charts/web/Chart.yaml", "name: web\n"),
		file("charts/web/values.yaml", "a: 1\n"),
		file("ignored.yaml", "k: v\n"),
		file("run.sh", "#!/bin/sh\n"),
		file("zeta.txt", "z"),
	})
}

func TestFolderSkipsDotGit(t *testing.T) {
	// The root's own repository costs nothing against ArchiveLimit, in any form.
	roots := map[string]func(*fakeTree) *fakeTree{
		"dir": func(tr *fakeTree) *fakeTree {
			return tr.file(".git/config", "[core]\n").
				file(".git/objects/pack/large", strings.Repeat("x", 4096)).
				link(".git/link", "/nowhere")
		},
		"upper-case dir": func(tr *fakeTree) *fakeTree {
			return tr.file(".GIT/config", "[core]\n").file(".GIT/objects/pack/large", strings.Repeat("x", 4096))
		},
		"mixed-case file": func(tr *fakeTree) *fakeTree { return tr.file(".Git", "gitdir: ../elsewhere\n") },
	}
	for name, add := range roots {
		t.Run(name, func(t *testing.T) {
			// A nested repository outside Path, in any case, is left out whole.
			tree := add(fakeNewTree().
				file("app/a.yaml", "k: v\n").
				file("lib/x/.Git/config", "[core]\n").
				file("lib/x/m.yaml", "k: m\n"))
			snap, reqs := testFolderRecorded(t, tree, testSource("app"), func(c *FolderConfig) { c.ArchiveLimit = 100 })
			testWantProblems(t, snap.Problems)
			testSameFiles(t, testFolderOneRequest(t, reqs).Files, []rpc.File{
				{Path: "app/a.yaml", Content: []byte("k: v\n")},
			})
		})
	}
}

func TestFolderTruncatesLargeAndBinaryFiles(t *testing.T) {
	const limit = 10000
	atLimit := strings.Repeat("a", limit)
	lateNUL := strings.Repeat("a", 8000) + "\x00"
	tree := fakeNewTree().
		file("app/at-limit", atLimit).
		file("app/over", atLimit+"a").
		file("app/nul-last-probed", strings.Repeat("a", 7999)+"\x00").
		file("app/nul-after-probe", lateNUL).
		file("app/binary.png", testPNG)
	_, reqs := testFolderRecorded(t, tree, testSource("app"), func(c *FolderConfig) { c.FileLimit = limit })
	testSameFiles(t, testFolderOneRequest(t, reqs).Files, []rpc.File{
		{Path: "app/at-limit", Content: []byte(atLimit)},
		{Path: "app/binary.png", Truncated: true},
		{Path: "app/nul-after-probe", Content: []byte(lateNUL)},
		{Path: "app/nul-last-probed", Truncated: true},
		{Path: "app/over", Truncated: true},
	})
}

func TestFolderSymlinks(t *testing.T) {
	t.Run("a link to a file in the folder is sent with its content", func(t *testing.T) {
		tree := fakeNewTree().
			link("app/svc.yaml", "../shared/svc.yaml").
			file("shared/svc.yaml", testService)
		snap, reqs := testFolderRecorded(t, tree, testSource("app"), nil)
		testWantProblems(t, snap.Problems)
		testSameFiles(t, testFolderOneRequest(t, reqs).Files, []rpc.File{
			{Path: "app/svc.yaml", Content: []byte(testService)},
			{Path: "shared/svc.yaml", Content: []byte(testService)},
		})
	})

	// A file next to the folder, which no read may reach.
	const outside = "outside-the-folder-marker\n"
	targets := map[string]func(root string) string{
		"absolute, out of the folder":   func(root string) string { return filepath.Join(filepath.Dir(root), "outside.yaml") },
		"absolute, to a file inside":    func(root string) string { return filepath.Join(root, "shared", "in.yaml") },
		"relative, out of the folder":   func(string) string { return "../../outside.yaml" },
		"relative, out and back inside": func(string) string { return "../../repo/shared/in.yaml" },
	}
	for name, target := range targets {
		for _, under := range []bool{true, false} {
			at, where := "app/link.yaml", "under Path"
			if !under {
				at, where = "other/link.yaml", "outside Path"
			}
			t.Run(name+"/"+where, func(t *testing.T) {
				root := testFolderWrite(t, fakeNewTree().file("app/a.yaml", "k: v\n").file("shared/in.yaml", "k: in\n"))
				if err := os.WriteFile(filepath.Join(filepath.Dir(root), "outside.yaml"), []byte(outside), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target(root), testFolderPath(t, root, at)); err != nil {
					t.Fatal(err)
				}
				r := &fakeRenderer{}
				snap := testFolderRead(t, testOpenFolder(t, root, testFolderConfig(r)), testSource("app"))
				if under {
					testFolderBlocked(t, snap, r.requests(), model.ReasonSymlinkUnresolved)
					if o := snap.Problems[0].Origin; o == nil || o.File != at {
						t.Errorf("origin = %+v, want file %s", o, at)
					}
					return
				}
				req := testFolderOneRequest(t, r.requests())
				testSameFiles(t, req.Files, []rpc.File{
					{Path: "app/a.yaml", Content: []byte("k: v\n")},
					{Path: "shared/in.yaml", Content: []byte("k: in\n")},
				})
				if len(snap.Problems) != 1 || snap.Problems[0].Reason != model.ReasonSymlinkSkipped || snap.Problems[0].Subject != at {
					t.Errorf("problems = %s, want one symlink-skipped of %s", testFmtProblems(snap.Problems), at)
				}
				testEnvelope(t, snap, "")
			})
		}
	}
}

func TestFolderMissingPath(t *testing.T) {
	cases := map[string]func(t *testing.T, root string){
		"missing": func(*testing.T, string) {},
		"empty directory": func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, "app"), 0o750); err != nil {
				t.Fatal(err)
			}
		},
		"only empty directories": func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, "app", "a", "b"), 0o750); err != nil {
				t.Fatal(err)
			}
		},
		"a file": func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "app"), []byte("k: v\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			root := testFolderWrite(t, fakeNewTree().file("other/a.yaml", "k: v\n"))
			build(t, root)
			r := &fakeRenderer{}
			snap := testFolderRead(t, testOpenFolder(t, root, testFolderConfig(r)), testSource("app"))
			testFolderBlocked(t, snap, r.requests(), model.ReasonSourcePathMissing)
		})
	}
}

func TestFolderArchiveLimit(t *testing.T) {
	// 60 bytes under Path and 40 elsewhere.
	tree := func() *fakeTree {
		return fakeNewTree().file("app/a", strings.Repeat("a", 60)).exec("other/b", strings.Repeat("b", 40))
	}
	over := func(c *FolderConfig) { c.ArchiveLimit = 99 }
	t.Run("over", func(t *testing.T) {
		snap, reqs := testFolderRecorded(t, tree(), testSource("app"), over)
		testFolderBlocked(t, snap, reqs, model.ReasonRenderLimit)
		testWantProblems(t, snap.Problems, testRenderLimit("repository over the archive limit"))
	})
	t.Run("exactly the limit", func(t *testing.T) {
		snap, reqs := testFolderRecorded(t, tree(), testSource("app"), func(c *FolderConfig) { c.ArchiveLimit = 100 })
		testFolderOneRequest(t, reqs)
		testWantProblems(t, snap.Problems)
	})
	t.Run("truncated files count with their size", func(t *testing.T) {
		snap, reqs := testFolderRecorded(t, tree(), testSource("app"), func(c *FolderConfig) {
			c.ArchiveLimit, c.FileLimit = 99, 10
		})
		testFolderBlocked(t, snap, reqs, model.ReasonRenderLimit)
		testWantProblems(t, snap.Problems, testRenderLimit("repository over the archive limit"))
	})
	t.Run("a missing path wins", func(t *testing.T) {
		snap, reqs := testFolderRecorded(t, tree(), testSource("missing"), over)
		testFolderBlocked(t, snap, reqs, model.ReasonSourcePathMissing)
	})
}

func TestFolderMessageLimit(t *testing.T) {
	cases := map[string]*fakeTree{
		"path bytes": fakeNewTree().
			file("app/"+strings.Repeat("a", 120), "").
			file("app/"+strings.Repeat("b", 120), ""),
		"request bytes": fakeNewTree().file("app/a", strings.Repeat("a", 300)),
		"bytes a link adds": fakeNewTree().
			file("big", strings.Repeat("a", 150)).
			link("app/again", "../big"),
	}
	for name, tree := range cases {
		t.Run(name, func(t *testing.T) {
			snap, reqs := testFolderRecorded(t, tree, testSource("app"), func(c *FolderConfig) { c.MessageLimit = 200 })
			testFolderBlocked(t, snap, reqs, model.ReasonRenderLimit)
			testWantProblems(t, snap.Problems, testRenderLimit("request over the message size limit"))
		})
	}
}

func TestFolderObjectLimit(t *testing.T) {
	objects := []model.Object{testObject("a"), testObject("b"), testObject("c")}
	for _, limit := range []int{2, 3} {
		r := &fakeRenderer{result: rpc.RenderResult{Objects: objects}}
		cfg := testFolderConfig(r)
		cfg.ObjectLimit = limit
		snap := testFolderRead(t, testOpenFolder(t, testFolderWrite(t, testApp()), cfg), testSource("app"))
		testFolderOneRequest(t, r.requests())
		if limit == 3 {
			if len(snap.Objects) != 3 || len(snap.Problems) != 0 {
				t.Errorf("at the limit: %d objects, problems %s", len(snap.Objects), testFmtProblems(snap.Problems))
			}
		} else {
			if len(snap.Objects) != 0 {
				t.Errorf("over the limit: %d objects, want none", len(snap.Objects))
			}
			if len(snap.Problems) != 1 || snap.Problems[0].Reason != model.ReasonSnapshotLimit {
				t.Errorf("over the limit: problems %s", testFmtProblems(snap.Problems))
			}
		}
		testEnvelope(t, snap, "")
	}
}

func TestFolderLeavesOutNamedPipes(t *testing.T) {
	root := testFolderWrite(t, fakeNewTree().file("app/a.yaml", "k: v\n"))
	for _, p := range []string{"app/pipe.yaml", "top-pipe"} {
		if err := syscall.Mkfifo(filepath.Join(root, p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &fakeRenderer{}
	type result struct {
		snap model.Snapshot
		err  error
	}
	done := make(chan result, 1)
	go func() {
		f, err := OpenFolder(root, testFolderConfig(r))
		if err != nil {
			done <- result{err: err}
			return
		}
		snap, err := f.Read(context.Background(), testSource("app"))
		done <- result{snap, err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("read: %v", got.err)
		}
		testWantProblems(t, got.snap.Problems)
		testSameFiles(t, testFolderOneRequest(t, r.requests()).Files, []rpc.File{{Path: "app/a.yaml", Content: []byte("k: v\n")}})
	case <-time.After(20 * time.Second):
		t.Fatal("the read blocks on a named pipe")
	}
}

// testFolderState describes every entry below root: mode, time and content.
func testFolderState(t *testing.T, root string) map[string]string {
	t.Helper()
	state := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		content := ""
		switch {
		case info.Mode().IsRegular():
			b, err := os.ReadFile(p) //nolint:gosec // below the test's folder
			if err != nil {
				return err
			}
			content = string(b)
		case info.Mode()&fs.ModeSymlink != 0:
			if content, err = os.Readlink(p); err != nil {
				return err
			}
		}
		state[p] = info.Mode().String() + " " + info.ModTime().UTC().Format(time.RFC3339Nano) + " " + content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestFolderIsNotChangedByReads(t *testing.T) {
	root := testFolderWrite(t, testPlainCase().tree.file(".git/HEAD", "ref: refs/heads/main\n"))
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	var paths []string
	for p := range testFolderState(t, root) {
		paths = append(paths, p)
	}
	// Children first, so setting one time does not touch another.
	slices.Sort(paths)
	slices.Reverse(paths)
	for _, p := range paths {
		if info, err := os.Lstat(p); err != nil {
			t.Fatal(err)
		} else if info.Mode()&fs.ModeSymlink == 0 {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := testFolderState(t, root)
	f := testOpenFolder(t, root, testFolderConfig(testRenderService(t)))
	testFolderRead(t, f, testSource("app"))
	testFolderRead(t, f, testSource("shared"))
	if after := testFolderState(t, root); !reflect.DeepEqual(after, before) {
		t.Errorf("the folder changed:\n got %q\nwant %q", after, before)
	}
}

func TestFolderServesSeveralSources(t *testing.T) {
	dir := testFolderWrite(t, fakeNewTree().file("one/np.yaml", testNetworkPolicy).file("two/svc.yaml", testService))
	f := testOpenFolder(t, dir, testFolderConfig(testRenderService(t)))
	other := testSource("two")
	other.ID = "acme/other"

	first := testFolderRead(t, f, testSource("one"))
	second := testFolderRead(t, f, other)
	again := testFolderRead(t, f, testSource("one"))

	want := testutil.Snapshot(t, model.ReadKey{Source: testSourceID}, "one/np.yaml", testNetworkPolicy)
	if !reflect.DeepEqual(first.Objects, want.Objects) {
		t.Errorf("first source: %+v, want %+v", first.Objects, want.Objects)
	}
	wantOther := testutil.Snapshot(t, model.ReadKey{Source: other.ID}, "two/svc.yaml", testService)
	if second.Key != wantOther.Key || !reflect.DeepEqual(second.Objects, wantOther.Objects) {
		t.Errorf("second source: %+v %+v, want %+v", second.Key, second.Objects, wantOther.Objects)
	}
	if first.Digest == "" || again.Digest != first.Digest || !reflect.DeepEqual(again.Objects, first.Objects) {
		t.Errorf("two reads of one source differ: %s and %s", first.Digest, again.Digest)
	}
}

func TestOpenFolderErrors(t *testing.T) {
	dir := testFolderWrite(t, testApp())
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The good configuration opens, so each case fails for its own change.
	testOpenFolder(t, dir, testFolderConfig(&fakeRenderer{}))
	cases := map[string]struct {
		dir  string
		edit func(c *FolderConfig)
	}{
		"missing dir":           {dir: filepath.Join(t.TempDir(), "absent")},
		"a file as dir":         {dir: file},
		"nil Renderer":          {edit: func(c *FolderConfig) { c.Renderer = nil }},
		"zero MessageLimit":     {edit: func(c *FolderConfig) { c.MessageLimit = 0 }},
		"negative MessageLimit": {edit: func(c *FolderConfig) { c.MessageLimit = -1 }},
		"zero ObjectLimit":      {edit: func(c *FolderConfig) { c.ObjectLimit = 0 }},
		"negative ObjectLimit":  {edit: func(c *FolderConfig) { c.ObjectLimit = -1 }},
		"zero FileLimit":        {edit: func(c *FolderConfig) { c.FileLimit = 0 }},
		"negative FileLimit":    {edit: func(c *FolderConfig) { c.FileLimit = -1 }},
		"zero ArchiveLimit":     {edit: func(c *FolderConfig) { c.ArchiveLimit = 0 }},
		"negative ArchiveLimit": {edit: func(c *FolderConfig) { c.ArchiveLimit = -1 }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := testFolderConfig(&fakeRenderer{})
			if tc.edit != nil {
				tc.edit(&cfg)
			}
			if _, err := OpenFolder(cmp.Or(tc.dir, dir), cfg); err == nil {
				t.Error("want an error")
			}
		})
	}
}

// A path git could not name in a snapshot fails the open. Some file systems
// (APFS) refuse such a name themselves; the case cannot be built there.
func TestOpenFolderRefusesANonUTF8Path(t *testing.T) {
	root := testFolderWrite(t, testApp())
	if err := os.WriteFile(filepath.Join(root, "b\xffd.yaml"), []byte("k: v\n"), 0o600); err != nil {
		t.Logf("this file system refuses the name: %v", err)
		return
	}
	if _, err := OpenFolder(root, testFolderConfig(&fakeRenderer{})); err == nil {
		t.Error("want an error")
	}
}

func TestFolderReadErrors(t *testing.T) {
	dir := testFolderWrite(t, testApp())
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	aws := model.Source{ID: "aws/prod", Kind: model.SourceAWS, AWS: &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-0abc"}}
	cases := map[string]struct {
		ctx context.Context
		src model.Source
		r   *fakeRenderer
	}{
		"aws source":       {context.Background(), aws, &fakeRenderer{}},
		"cancelled ctx":    {cancelled, testSource("app"), &fakeRenderer{}},
		"renderer failure": {context.Background(), testSource("app"), &fakeRenderer{err: os.ErrDeadlineExceeded}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			snap, err := testOpenFolder(t, dir, testFolderConfig(tc.r)).Read(tc.ctx, tc.src)
			if err == nil {
				t.Error("want an error")
			}
			if !reflect.DeepEqual(snap, model.Snapshot{}) {
				t.Errorf("snapshot = %+v, want none", snap)
			}
		})
	}
}

// testFolderParity reads src once through the Reader (from github, as a
// tarball) and once from disk, and compares what they publish. A limit > 0
// sets the message limit of both.
func testFolderParity(t *testing.T, disk, github *fakeTree, src model.Source, limit int) model.Snapshot {
	t.Helper()
	e, svc := testEnvWithService(t, github)
	cfg := testFolderConfig(svc)
	if limit > 0 {
		e.cfg.MessageLimit = limit
		cfg.MessageLimit = limit
	}
	fromGitHub := e.mustRead(src)
	fromDisk := testFolderRead(t, testOpenFolder(t, testFolderWrite(t, disk), cfg), src)
	if !reflect.DeepEqual(fromDisk.Objects, fromGitHub.Objects) {
		t.Errorf("objects:\n disk   %+v\n GitHub %+v", fromDisk.Objects, fromGitHub.Objects)
	}
	testWantProblems(t, fromDisk.Problems, fromGitHub.Problems...)
	if fromDisk.Digest != fromGitHub.Digest {
		t.Errorf("digest: disk %s, GitHub %s", fromDisk.Digest, fromGitHub.Digest)
	}
	testEnvelope(t, fromDisk, "")
	return fromDisk
}

func testHasReason(ps []model.Problem, reason model.ReasonCode) bool {
	return slices.ContainsFunc(ps, func(p model.Problem) bool { return p.Reason == reason })
}

// A directory that holds its own repository is one gitlink, as in git.
func TestFolderNestedRepositoryIsASubmodule(t *testing.T) {
	// marks name the nested repository's own entry, relative to its directory.
	marks := map[string][2]string{
		"git file":      {".git", "gitdir: ../.git/modules/sub\n"},
		"git directory": {".git/HEAD", "ref: refs/heads/main\n"},
		"GIT file":      {".GIT", "gitdir: ../.git/modules/sub\n"},
		"GIT directory": {".GIT/HEAD", "ref: refs/heads/main\n"},
	}
	for name, mark := range marks {
		t.Run("under Path, "+name, func(t *testing.T) {
			disk := fakeNewTree().
				file("api/deploy.yaml", testService).
				file("api/sub/"+mark[0], mark[1]).
				file("api/sub/svc.yaml", testConfigMap)
			github := fakeNewTree().file("api/deploy.yaml", testService).gitlink("api/sub")
			snap := testFolderParity(t, disk, github, testSource("api"), 0)
			if !testHasReason(snap.Problems, model.ReasonSubmoduleUnread) {
				t.Errorf("problems = %s, want submodule-unread", testFmtProblems(snap.Problems))
			}
			if len(snap.Objects) != 0 {
				t.Errorf("objects = %d, want none: nothing renders next to a submodule", len(snap.Objects))
			}
		})
		t.Run("outside Path, "+name, func(t *testing.T) {
			disk := fakeNewTree().
				file("app/svc.yaml", testService).
				file("vendor/lib/"+mark[0], mark[1]).
				file("vendor/lib/manifest.yaml", testConfigMap)
			github := fakeNewTree().file("app/svc.yaml", testService).gitlink("vendor/lib")
			snap := testFolderParity(t, disk, github, testSource("app"), 0)
			testWantProblems(t, snap.Problems)
			if len(snap.Objects) == 0 {
				t.Error("the read made no objects")
			}
		})
	}
}

// The request-size stop comes before the link check, in both reads.
func TestFolderRequestSizeStopComesBeforeLinks(t *testing.T) {
	tree := func() *fakeTree {
		return fakeNewTree().
			file("app/a.yaml", strings.Repeat("a", 300)).
			link("app/bad", "/etc/hosts")
	}
	snap := testFolderParity(t, tree(), tree(), testSource("app"), 200)
	testWantProblems(t, snap.Problems, testRenderLimit("request over the message size limit"))
}

func TestFolderArchiveLimitIsInclusive(t *testing.T) {
	tree := func() *fakeTree {
		return fakeNewTree().file("app/a.yaml", "0123456789").exec("other/b.sh", "0123456789")
	}
	t.Run("exactly", func(t *testing.T) {
		snap, reqs := testFolderRecorded(t, tree(), testSource("app"), func(c *FolderConfig) { c.ArchiveLimit = 20 })
		testWantProblems(t, snap.Problems)
		for _, f := range testFolderOneRequest(t, reqs).Files {
			if f.Truncated || len(f.Content) != 10 {
				t.Errorf("file %s truncated=%v content=%d bytes, want its content", f.Path, f.Truncated, len(f.Content))
			}
		}
	})
	t.Run("one byte over", func(t *testing.T) {
		snap, reqs := testFolderRecorded(t, tree(), testSource("app"), func(c *FolderConfig) { c.ArchiveLimit = 19 })
		testFolderBlocked(t, snap, reqs, model.ReasonRenderLimit)
		testWantProblems(t, snap.Problems, testRenderLimit("repository over the archive limit"))
	})
}

func TestFolderUsesTheInjectedClock(t *testing.T) {
	at := time.Date(2031, 7, 8, 9, 10, 11, 0, time.FixedZone("UTC+5", 5*3600))
	snap, _ := testFolderRecorded(t, testApp(), testSource("app"), func(c *FolderConfig) {
		c.Now = func() time.Time { return at }
	})
	if !snap.ReadStartedAt.Equal(at) || !snap.ReadFinishedAt.Equal(at) {
		t.Errorf("read times %v – %v, want %v", snap.ReadStartedAt, snap.ReadFinishedAt, at)
	}
	testEnvelope(t, snap, "")
}

func TestFolderSnapshotSizeStop(t *testing.T) {
	var objects []model.Object
	for i := range 20 {
		objects = append(objects, testObject(string(rune('a'+i))))
	}
	r := &fakeRenderer{result: rpc.RenderResult{Objects: objects}}
	cfg := testFolderConfig(r)
	cfg.MessageLimit = 400
	tree := fakeNewTree().file("app/a.yaml", "k: v\n")
	snap := testFolderRead(t, testOpenFolder(t, testFolderWrite(t, tree), cfg), testSource("app"))
	testFolderOneRequest(t, r.requests())
	if len(snap.Objects) != 0 {
		t.Errorf("objects = %d, want none", len(snap.Objects))
	}
	testWantProblems(t, snap.Problems, model.Problem{
		Reason: model.ReasonSnapshotLimit, Subject: string(testSourceID), Message: "snapshot over the message size limit",
	})
	testEnvelope(t, snap, "")
}

// testFolderParityLimits is testFolderParity with both limits set on both reads.
func testFolderParityLimits(t *testing.T, disk, github *fakeTree, src model.Source, message int, archive int64) model.Snapshot {
	t.Helper()
	e, svc := testEnvWithService(t, github)
	cfg := testFolderConfig(svc)
	e.cfg.MessageLimit, cfg.MessageLimit = message, message
	if archive > 0 {
		e.cfg.ArchiveLimit, cfg.ArchiveLimit = archive, archive
	}
	fromGitHub := e.mustRead(src)
	fromDisk := testFolderRead(t, testOpenFolder(t, testFolderWrite(t, disk), cfg), src)
	if !reflect.DeepEqual(fromDisk.Objects, fromGitHub.Objects) {
		t.Errorf("objects:\n disk   %+v\n GitHub %+v", fromDisk.Objects, fromGitHub.Objects)
	}
	testWantProblems(t, fromDisk.Problems, fromGitHub.Problems...)
	if fromDisk.Digest != fromGitHub.Digest {
		t.Errorf("digest: disk %s, GitHub %s", fromDisk.Digest, fromGitHub.Digest)
	}
	return fromDisk
}

// The request counts path and content bytes of every file sent, and stops only
// above the limit; truncated files add no content.
func TestFolderRequestSizeCountParity(t *testing.T) {
	const path = "app/svc.yaml"
	content := testService + "# padding\n"
	total := len(path) + len(content)
	tree := func() *fakeTree { return fakeNewTree().file(path, content) }
	stopped := func(snap model.Snapshot) bool {
		return testHasReason(snap.Problems, model.ReasonRenderLimit)
	}

	t.Run("exactly the limit reads", func(t *testing.T) {
		// The tiny limit may still stop the rendered snapshot, never the request.
		snap := testFolderParity(t, tree(), tree(), testSource("app"), total)
		if stopped(snap) {
			t.Errorf("problems = %s, want the exact total to reach the renderer", testFmtProblems(snap.Problems))
		}
	})
	t.Run("one byte over stops, path bytes counted", func(t *testing.T) {
		// The content alone is under the limit; only its path tips the request over.
		if len(content) > total-1 {
			t.Fatal("fixture: content alone must fit")
		}
		snap := testFolderParity(t, tree(), tree(), testSource("app"), total-1)
		testWantProblems(t, snap.Problems, testRenderLimit("request over the message size limit"))
		if len(snap.Objects) != 0 {
			t.Errorf("objects = %d, want none", len(snap.Objects))
		}
	})
	t.Run("path bytes outside Path decide, before Files sees a bad link", func(t *testing.T) {
		// The outside file's path tips the count over; without the early stop the
		// unresolved link under Path would give symlink-unresolved instead.
		const outside = "other/some/long/path/name.yaml"
		build := func() *fakeTree {
			return tree().file(outside, "# o\n").link("app/bad.yaml", "/etc/passwd")
		}
		full := total + len(outside) + len("# o\n")
		snap := testFolderParity(t, build(), build(), testSource("app"), full-1)
		testWantProblems(t, snap.Problems, testRenderLimit("request over the message size limit"))
	})
	t.Run("a truncated file adds no content", func(t *testing.T) {
		// 4000 bytes of binary content outside Path would push the count over the
		// limit if it were counted.
		bin := func() *fakeTree {
			return tree().file("other/blob.bin", "\x00"+strings.Repeat("x", 4000))
		}
		limit := total + len("other/blob.bin")
		snap := testFolderParity(t, bin(), bin(), testSource("app"), limit)
		if stopped(snap) {
			t.Errorf("problems = %s, want the truncated file not counted", testFmtProblems(snap.Problems))
		}
		over := testFolderParity(t, bin(), bin(), testSource("app"), limit-1)
		if !stopped(over) {
			t.Errorf("problems = %s, want the request-size stop one byte below", testFmtProblems(over.Problems))
		}
	})
}

// The archive-limit stop comes first, and its total counts link targets as git
// counts a symlink's blob.
func TestFolderArchiveStopParity(t *testing.T) {
	archive := "repository over the archive limit"
	t.Run("before the request-size stop", func(t *testing.T) {
		tree := func() *fakeTree { return fakeNewTree().file("app/a.yaml", strings.Repeat("a", 300)) }
		snap := testFolderParityLimits(t, tree(), tree(), testSource("app"), 200, 250)
		testWantProblems(t, snap.Problems, testRenderLimit(archive))
	})
	t.Run("before the request-size stop, path bytes alone over the message limit", func(t *testing.T) {
		// Over the archive limit the folder holds no content, so only the path
		// bytes (12) exceed the message limit of 5; the archive stop must still win.
		tree := func() *fakeTree { return fakeNewTree().file("app/a.yaml", strings.Repeat("a", 300)) }
		snap := testFolderParityLimits(t, tree(), tree(), testSource("app"), 5, 250)
		testWantProblems(t, snap.Problems, testRenderLimit(archive))
	})
	t.Run("link targets count", func(t *testing.T) {
		target := "../shared/target.yaml"
		tree := func() *fakeTree {
			return fakeNewTree().
				file("app/a.yaml", testService).
				file("shared/target.yaml", "# t\n").
				link("app/b.yaml", target)
		}
		regular := int64(len(testService) + len("# t\n"))
		fits := testFolderParityLimits(t, tree(), tree(), testSource("app"), 1<<20, regular+int64(len(target)))
		if testHasReason(fits.Problems, model.ReasonRenderLimit) {
			t.Errorf("problems = %s, want the exact total to read", testFmtProblems(fits.Problems))
		}
		// Regular files alone fit under this limit; with the link's target they do not.
		snap := testFolderParityLimits(t, tree(), tree(), testSource("app"), 1<<20, regular+int64(len(target))-1)
		testWantProblems(t, snap.Problems, testRenderLimit(archive))
	})
}
