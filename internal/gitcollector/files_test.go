package gitcollector

import (
	"bytes"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Sources: path_resolution(7) for link resolution; git's xdiff-interface.c
// buffer_is_binary (first 8000 bytes); helm v4 pkg/chart/v2/loader/load.go
// for chart archives; rpc/renderer.go for what a request holds.

func wantFilesRules(path string) FileRules {
	return FileRules{Source: testSourceID, Path: path, Kind: model.RenderPlain, FileLimit: 1 << 20, MessageLimit: 1 << 20}
}

func wantReg(path, content string) Entry {
	return Entry{Path: path, Mode: ModeFile, Size: int64(len(content)), Content: []byte(content)}
}

func wantLink(path, target string) Entry {
	return Entry{Path: path, Mode: ModeSymlink, Content: []byte(target)}
}

func wantGitlink(path string) Entry { return Entry{Path: path, Mode: ModeSubmodule} }

func wantDir(path string) Entry { return Entry{Path: path, Mode: ModeDir} }

func wantSent(path, content string) rpc.File { return rpc.File{Path: path, Content: []byte(content)} }

func wantCut(path string) rpc.File { return rpc.File{Path: path, Truncated: true} }

// testFilesOK runs Files and fails the test on an error.
func testFilesOK(t *testing.T, entries []Entry, rules FileRules) FileSet {
	t.Helper()
	fs, err := Files(entries, rules)
	if err != nil {
		t.Fatalf("Files: %v", err)
	}
	return fs
}

// testSameFiles compares files by path, flag and bytes; nil and empty
// content are the same.
func testSameFiles(t *testing.T, got, want []rpc.File) {
	t.Helper()
	ok := len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		ok = got[i].Path == want[i].Path && got[i].Truncated == want[i].Truncated && bytes.Equal(got[i].Content, want[i].Content)
	}
	if !ok {
		t.Errorf("files:\n got %s\nwant %s", testFmtFiles(got), testFmtFiles(want))
	}
}

func testFmtFiles(fs []rpc.File) string {
	var parts []string
	for _, f := range fs {
		s := fmt.Sprintf("%s=%q", f.Path, f.Content)
		if f.Truncated {
			s += "(truncated)"
		}
		parts = append(parts, s)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func wantUnresolved(path string) model.Problem {
	return testPathProblem(model.ReasonSymlinkUnresolved, "symbolic link does not lead to a file in the repository", path)
}

func wantSkipped(path string) model.Problem {
	return model.Problem{
		Reason:  model.ReasonSymlinkSkipped,
		Subject: path,
		Message: "symbolic link does not lead to a file in the repository in " + path,
		Origin:  &model.Origin{Source: testSourceID, File: path},
	}
}

func TestFilesModes(t *testing.T) {
	fs := testFilesOK(t, []Entry{
		wantReg("app/a.yaml", "a: 1\n"),
		{Path: "app/run.sh", Mode: ModeExecutable, Size: 3, Content: []byte("#!\n")},
		wantDir("app/sub"),
		wantGitlink("vendor/lib"),
	}, wantFilesRules("app"))
	if fs.Blocked || len(fs.Problems) != 0 {
		t.Errorf("blocked=%v problems=%s", fs.Blocked, testFmtProblems(fs.Problems))
	}
	testSameFiles(t, fs.Files, []rpc.File{wantSent("app/a.yaml", "a: 1\n"), wantSent("app/run.sh", "#!\n")})
}

func TestFilesSortedByPath(t *testing.T) {
	fs := testFilesOK(t, []Entry{wantReg("b.yaml", "b"), wantReg("a/z.yaml", "z"), wantReg("a.yaml", "a"), wantReg("B.yaml", "B")}, wantFilesRules(""))
	testSameFiles(t, fs.Files, []rpc.File{wantSent("B.yaml", "B"), wantSent("a.yaml", "a"), wantSent("a/z.yaml", "z"), wantSent("b.yaml", "b")})
}

func TestFilesEmptyTree(t *testing.T) {
	fs := testFilesOK(t, nil, wantFilesRules(""))
	if fs.Blocked || fs.Files != nil || fs.Problems != nil {
		t.Errorf("got %+v, want the zero FileSet", fs)
	}
}

func TestFilesBinaryProbe(t *testing.T) {
	probe := func(nulAt int) Entry {
		b := bytes.Repeat([]byte("x"), 9000)
		b[nulAt] = 0
		return Entry{Path: "app/f.dat", Mode: ModeFile, Size: int64(len(b)), Content: b}
	}
	tests := []struct {
		name  string
		entry Entry
		cut   bool
	}{
		{"NUL at the first byte", probe(0), true},
		{"NUL at index 7999", probe(7999), true},
		{"NUL at index 8000 only", probe(8000), false},
		{"NUL far past the probe", probe(8999), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := testFilesOK(t, []Entry{tc.entry}, wantFilesRules("app"))
			if len(fs.Files) != 1 || fs.Files[0].Truncated != tc.cut {
				t.Fatalf("files = %s, want truncated=%v", testFmtFiles(fs.Files), tc.cut)
			}
			if tc.cut && len(fs.Files[0].Content) != 0 {
				t.Errorf("a truncated file keeps %d content bytes", len(fs.Files[0].Content))
			}
			if !tc.cut && !bytes.Equal(fs.Files[0].Content, tc.entry.Content) {
				t.Error("a whole file's content changed")
			}
		})
	}
}

func TestFilesBinaryShorterThanProbe(t *testing.T) {
	fs := testFilesOK(t, []Entry{{Path: "app/f.dat", Mode: ModeFile, Size: 3, Content: []byte{'a', 0, 'b'}}}, wantFilesRules("app"))
	testSameFiles(t, fs.Files, []rpc.File{wantCut("app/f.dat")})
}

func TestFilesChartArchives(t *testing.T) {
	bin := []byte("\x1f\x8b\x08\x00binary\x00chart")
	tests := []struct {
		name string
		kind model.RenderKind
		path string // registered Path
		file string
		want bool // sent whole
	}{
		{"direct dependency", model.RenderHelm, "charts/web", "charts/web/charts/sub-0.1.0.tgz", true},
		{"nested dependency", model.RenderHelm, "charts/web", "charts/web/charts/sub/charts/x.tgz", true},
		{"kustomize source", model.RenderKustomize, "charts/web", "charts/web/charts/sub-0.1.0.tgz", false},
		{"plain source", model.RenderPlain, "charts/web", "charts/web/charts/sub-0.1.0.tgz", false},
		{"outside the chart", model.RenderHelm, "charts/web", "other/charts/x.tgz", false},
		{"not .tgz", model.RenderHelm, "charts/web", "charts/web/charts/x.tar.gz", false},
		{"in the chart but not under charts/", model.RenderHelm, "charts/web", "charts/web/files/x.tgz", false},
		{"root chart", model.RenderHelm, "", "charts/x.tgz", true},
		{"root chart dot path", model.RenderHelm, ".", "charts/x.tgz", true},
		{"root chart, other charts dir", model.RenderHelm, "", "other/charts/x.tgz", false},
		{"sibling directory of the chart", model.RenderHelm, "charts/web", "charts/web2/charts/x.tgz", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rules := wantFilesRules(tc.path)
			rules.Kind = tc.kind
			entries := []Entry{{Path: tc.file, Mode: ModeFile, Size: int64(len(bin)), Content: bin}}
			want := []rpc.File{wantCut(tc.file)}
			if tc.want {
				want = []rpc.File{{Path: tc.file, Content: bin}}
			}
			// Path must exist: add a manifest under it when the case's file is elsewhere.
			if tc.path != "" && tc.path != "." && !strings.HasPrefix(tc.file, tc.path+"/") {
				entries = append(entries, wantReg(tc.path+"/Chart.yaml", "name: web\n"))
				want = append(want, wantSent(tc.path+"/Chart.yaml", "name: web\n"))
			}
			sort.Slice(want, func(i, j int) bool { return want[i].Path < want[j].Path })
			fs := testFilesOK(t, entries, rules)
			testSameFiles(t, fs.Files, want)
		})
	}
}

func TestFilesChartArchiveThatIsAnLFSPointerIsTruncated(t *testing.T) {
	ptr := "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("ab", 32) + "\nsize 12345\n"
	rules := wantFilesRules("charts/web")
	rules.Kind = model.RenderHelm
	fs := testFilesOK(t, []Entry{wantReg("charts/web/charts/x.tgz", ptr)}, rules)
	testSameFiles(t, fs.Files, []rpc.File{wantCut("charts/web/charts/x.tgz")})
}

func TestFilesChartArchiveRuleFollowsTheTargetPath(t *testing.T) {
	bin := []byte("PK\x00\x01binary")
	rules := wantFilesRules("charts/web")
	rules.Kind = model.RenderHelm
	t.Run("link outside, target under charts/", func(t *testing.T) {
		fs := testFilesOK(t, []Entry{
			{Path: "charts/web/charts/sub.tgz", Mode: ModeFile, Size: int64(len(bin)), Content: bin},
			wantLink("other/l.tgz", "../charts/web/charts/sub.tgz"),
		}, rules)
		testSameFiles(t, fs.Files, []rpc.File{
			{Path: "charts/web/charts/sub.tgz", Content: bin},
			{Path: "other/l.tgz", Content: bin},
		})
	})
	t.Run("link under charts/, target outside", func(t *testing.T) {
		fs := testFilesOK(t, []Entry{
			{Path: "shared/sub.tgz", Mode: ModeFile, Size: int64(len(bin)), Content: bin},
			wantLink("charts/web/charts/l.tgz", "../../../shared/sub.tgz"),
		}, rules)
		testSameFiles(t, fs.Files, []rpc.File{wantCut("charts/web/charts/l.tgz"), wantCut("shared/sub.tgz")})
	})
}

func TestFilesSizeAndLFS(t *testing.T) {
	ptr := "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("cd", 32) + "\nsize 99\n"
	tests := []struct {
		name  string
		entry Entry
		limit int64
		cut   bool
	}{
		{"one byte over the file limit", wantReg("app/a.yaml", "0123456789A"), 10, true},
		{"exactly the file limit", wantReg("app/a.yaml", "0123456789"), 10, false},
		{"LFS pointer", wantReg("app/a.yaml", ptr), 1 << 20, true},
		{"pointer line only, with newline", wantReg("app/a.yaml", "version https://git-lfs.github.com/spec/v1\n"), 1 << 20, true},
		{"YAML key that mentions LFS", wantReg("app/a.yaml", "version: https://git-lfs.github.com/spec/v1\nk: v\n"), 1 << 20, false},
		{"pointer text not at the start", wantReg("app/a.yaml", "# x\n"+ptr), 1 << 20, false},
		{"Truncated set", Entry{Path: "app/a.yaml", Mode: ModeFile, Size: 3, Content: []byte("a: 1"), Truncated: true}, 1 << 20, true},
		{"Truncated set, content unread", Entry{Path: "app/a.yaml", Mode: ModeFile, Size: 40, Truncated: true}, 1 << 20, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rules := wantFilesRules("app")
			rules.FileLimit = tc.limit
			fs := testFilesOK(t, []Entry{tc.entry}, rules)
			want := rpc.File{Path: tc.entry.Path, Content: tc.entry.Content}
			if tc.cut {
				want = wantCut(tc.entry.Path)
			}
			testSameFiles(t, fs.Files, []rpc.File{want})
		})
	}
}

func TestFilesSymlinkResolves(t *testing.T) {
	cm := "kind: ConfigMap\n"
	tests := []struct {
		name    string
		entries []Entry
		link    string
		want    string
	}{
		{"relative to the link's directory", []Entry{wantReg("base/cm.yaml", cm), wantLink("app/link.yaml", "../base/cm.yaml")}, "app/link.yaml", cm},
		{"dot and empty components are skipped", []Entry{wantReg("base/cm.yaml", cm), wantLink("app/link.yaml", "./../base/.//cm.yaml")}, "app/link.yaml", cm},
		{"sibling", []Entry{wantReg("app/cm.yaml", cm), wantLink("app/link.yaml", "cm.yaml")}, "app/link.yaml", cm},
		{
			"through a directory link",
			[]Entry{wantReg("real/cm.yaml", cm), wantLink("dl", "real"), wantLink("app/x.yaml", "../dl/cm.yaml")},
			"app/x.yaml", cm,
		},
		{
			"dotdot after a directory link applies to where it leads",
			[]Entry{wantReg("real/cm.yaml", cm), wantReg("real/sub/y.yaml", "y"), wantLink("dl", "real/sub"), wantLink("app/x.yaml", "../dl/../cm.yaml")},
			"app/x.yaml", cm,
		},
		{
			"link to a link, each from its own directory",
			[]Entry{wantReg("b/t.yaml", cm), wantLink("b/l", "t.yaml"), wantLink("app/a.yaml", "../b/l")},
			"app/a.yaml", cm,
		},
		{"directory entries present", []Entry{wantDir("base"), wantDir("app"), wantReg("base/cm.yaml", cm), wantLink("app/link.yaml", "../base/cm.yaml")}, "app/link.yaml", cm},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := testFilesOK(t, tc.entries, wantFilesRules("app"))
			if fs.Blocked {
				t.Fatalf("blocked, problems=%s", testFmtProblems(fs.Problems))
			}
			// The directory link "dl" is outside Path and leads to no file: a warning.
			for _, p := range fs.Problems {
				if p.Reason != model.ReasonSymlinkSkipped || p.Subject != "dl" {
					t.Fatalf("unexpected problem %s", testFmtProblems(fs.Problems))
				}
			}
			var got *rpc.File
			for i := range fs.Files {
				if fs.Files[i].Path == tc.link {
					got = &fs.Files[i]
				}
			}
			if got == nil {
				t.Fatalf("no file at %s in %s", tc.link, testFmtFiles(fs.Files))
			}
			if string(got.Content) != tc.want || got.Truncated {
				t.Errorf("%s = %q (truncated %v), want %q", tc.link, got.Content, got.Truncated, tc.want)
			}
		})
	}
}

func TestFilesDirectoryLinkUnderRootPathBlocks(t *testing.T) {
	fs := testFilesOK(t, []Entry{wantReg("a.yaml", "a"), wantLink("l", "a.yaml"), wantLink("dl", "dir"), wantReg("dir/x", "x")}, wantFilesRules(""))
	// A link to a directory has nothing to send and, under Path "", is a failure.
	if !fs.Blocked {
		t.Fatalf("a directory link under Path must block, got %+v", fs)
	}
}

func TestFilesSymlinkToTruncatedFileIsTruncated(t *testing.T) {
	bin := []byte{'a', 0, 'b'}
	fs := testFilesOK(t, []Entry{
		{Path: "bin/x.dat", Mode: ModeFile, Size: 3, Content: bin},
		{Path: "bin/big.yaml", Mode: ModeFile, Size: 900, Truncated: true},
		wantLink("app/l.dat", "../bin/x.dat"),
		wantLink("app/l.yaml", "../bin/big.yaml"),
	}, wantFilesRules("app"))
	if fs.Blocked || len(fs.Problems) != 0 {
		t.Fatalf("blocked=%v problems=%s", fs.Blocked, testFmtProblems(fs.Problems))
	}
	testSameFiles(t, fs.Files, []rpc.File{wantCut("app/l.dat"), wantCut("app/l.yaml"), wantCut("bin/big.yaml"), wantCut("bin/x.dat")})
}

func TestFilesSymlinkChainLength(t *testing.T) {
	chain := func(links int) []Entry {
		es := []Entry{wantReg("app/file.yaml", "f: 1\n")}
		for i := 0; i < links; i++ {
			target := fmt.Sprintf("l%d", i+1)
			if i == links-1 {
				target = "file.yaml"
			}
			es = append(es, wantLink(fmt.Sprintf("app/l%d", i), target))
		}
		return es
	}
	t.Run("40 links followed resolve", func(t *testing.T) {
		fs := testFilesOK(t, chain(40), wantFilesRules("app"))
		if fs.Blocked || len(fs.Problems) != 0 {
			t.Fatalf("blocked=%v problems=%s", fs.Blocked, testFmtProblems(fs.Problems))
		}
		if len(fs.Files) != 41 {
			t.Fatalf("sent %d files, want 41", len(fs.Files))
		}
		for _, f := range fs.Files {
			if string(f.Content) != "f: 1\n" {
				t.Errorf("%s = %q", f.Path, f.Content)
			}
		}
	})
	t.Run("41 links followed fail, only the first", func(t *testing.T) {
		fs := testFilesOK(t, chain(41), wantFilesRules("app"))
		if !fs.Blocked || fs.Files != nil {
			t.Fatalf("want blocked with no files, got %+v", fs)
		}
		testWantProblems(t, fs.Problems, wantUnresolved("app/l0"))
	})
}

func TestFilesSymlinkFailures(t *testing.T) {
	const link = "app/x.yaml"
	tests := []struct {
		name    string
		target  []byte
		entries []Entry
	}{
		{"absolute target", []byte("/etc/passwd"), nil},
		{"dotdot past the root", []byte("../../x"), nil},
		{"dotdot twice from one level down", []byte("../.."), nil},
		{"a directory", []byte("sub"), []Entry{wantReg("app/sub/f.yaml", "f")}},
		{"a directory by dot", []byte("."), nil},
		{"component after a regular file", []byte("file.yaml/x"), []Entry{wantReg("app/file.yaml", "f")}},
		{"a gitlink", []byte("../vendor/mod"), []Entry{wantGitlink("vendor/mod")}},
		{"through a gitlink", []byte("../vendor/mod/x.yaml"), []Entry{wantGitlink("vendor/mod")}},
		{"missing target", []byte("nope.yaml"), nil},
		{"missing directory", []byte("nodir/x.yaml"), []Entry{wantReg("app/f.yaml", "f")}},
		{"nil target", nil, nil},
		{"empty target", []byte{}, nil},
		{"a link to a missing target", []byte("l2"), []Entry{wantLink("app/l2", "gone.yaml")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entries := append([]Entry{{Path: link, Mode: ModeSymlink, Content: tc.target}}, tc.entries...)
			fs := testFilesOK(t, entries, wantFilesRules("app"))
			if !fs.Blocked || fs.Files != nil {
				t.Fatalf("want blocked with no files, got blocked=%v files=%s", fs.Blocked, testFmtFiles(fs.Files))
			}
			want := []model.Problem{wantUnresolved(link)}
			if tc.name == "a link to a missing target" {
				want = []model.Problem{wantUnresolved("app/l2"), wantUnresolved(link)}
			}
			testWantProblems(t, fs.Problems, want...)
		})
	}
}

func TestFilesSymlinkCycle(t *testing.T) {
	fs := testFilesOK(t, []Entry{wantLink("app/a", "b"), wantLink("app/b", "a"), wantLink("app/self", "self")}, wantFilesRules("app"))
	if !fs.Blocked {
		t.Fatal("a cycle must block")
	}
	testWantProblems(t, fs.Problems, wantUnresolved("app/a"), wantUnresolved("app/b"), wantUnresolved("app/self"))
}

func TestFilesFailingLinkOutsidePathIsAWarning(t *testing.T) {
	fs := testFilesOK(t, []Entry{
		wantReg("app/a.yaml", "a: 1\n"),
		wantLink("docs/l", "/etc/passwd"),
		wantReg("docs/readme.md", "# docs\n"),
	}, wantFilesRules("app"))
	if fs.Blocked {
		t.Fatal("a link outside Path must not block")
	}
	testSameFiles(t, fs.Files, []rpc.File{wantSent("app/a.yaml", "a: 1\n"), wantSent("docs/readme.md", "# docs\n")})
	testWantProblems(t, fs.Problems, wantSkipped("docs/l"))
}

func TestFilesTwoFailingLinksUnderPathAreSorted(t *testing.T) {
	fs := testFilesOK(t, []Entry{wantLink("app/z.yaml", "/x"), wantLink("app/b.yaml", "missing"), wantReg("app/ok.yaml", "ok")}, wantFilesRules("app"))
	if !fs.Blocked || fs.Files != nil {
		t.Fatalf("got %+v", fs)
	}
	testWantProblems(t, fs.Problems, wantUnresolved("app/b.yaml"), wantUnresolved("app/z.yaml"))
}

func TestFilesBlockedOmitsSkippedWarnings(t *testing.T) {
	fs := testFilesOK(t, []Entry{wantLink("app/x.yaml", "/x"), wantLink("docs/l", "/etc/passwd")}, wantFilesRules("app"))
	if !fs.Blocked {
		t.Fatal("want blocked")
	}
	testWantProblems(t, fs.Problems, wantUnresolved("app/x.yaml"))
}

func TestFilesWarningsAreInCanonicalOrder(t *testing.T) {
	fs := testFilesOK(t, []Entry{wantLink("docs/z", "/x"), wantLink("docs/a", "/x"), wantLink("docs/m", "gone"), wantReg("app/a.yaml", "a")}, wantFilesRules("app"))
	testWantProblems(t, fs.Problems, wantSkipped("docs/a"), wantSkipped("docs/m"), wantSkipped("docs/z"))
}

func TestFilesPathIsRootWhenEmptyOrDot(t *testing.T) {
	for _, path := range []string{"", "."} {
		t.Run(fmt.Sprintf("path %q", path), func(t *testing.T) {
			fs := testFilesOK(t, []Entry{wantReg("a.yaml", "a"), wantLink("docs/l", "/etc/passwd")}, wantFilesRules(path))
			if !fs.Blocked || fs.Files != nil {
				t.Fatalf("every entry is under the root: got %+v", fs)
			}
			testWantProblems(t, fs.Problems, wantUnresolved("docs/l"))
		})
	}
}

func TestFilesPathPrefixIsADirectoryBoundary(t *testing.T) {
	// "app2/l" is not under Path "app".
	fs := testFilesOK(t, []Entry{wantReg("app/a.yaml", "a"), wantLink("app2/l", "/x")}, wantFilesRules("app"))
	if fs.Blocked {
		t.Fatal("app2/l is outside app")
	}
	testWantProblems(t, fs.Problems, wantSkipped("app2/l"))
}

func TestFilesMessageLimit(t *testing.T) {
	// "a.yaml" (6) + 10 bytes, its link copy "l.yaml" (6) + 10, and a
	// truncated file counted by path alone ("big", 3).
	entries := func() []Entry {
		return []Entry{
			wantReg("a.yaml", "0123456789"),
			wantLink("l.yaml", "a.yaml"),
			{Path: "big", Mode: ModeFile, Size: 100, Truncated: true},
			wantLink("docs/skipped", "/x"),
		}
	}
	const total = 16 + 16 + 3
	t.Run("exactly the limit", func(t *testing.T) {
		rules := wantFilesRules("")
		rules.MessageLimit = total
		fs := testFilesOK(t, entries()[:3], rules)
		if fs.Blocked || len(fs.Files) != 3 {
			t.Fatalf("got %+v", fs)
		}
	})
	t.Run("one byte more", func(t *testing.T) {
		rules := wantFilesRules("")
		rules.MessageLimit = total - 1
		fs := testFilesOK(t, entries()[:3], rules)
		if !fs.Blocked || fs.Files != nil {
			t.Fatalf("got %+v", fs)
		}
		testWantProblems(t, fs.Problems, testSourceProblem(model.ReasonRenderLimit, "request over the message size limit"))
	})
	t.Run("a failing link is reported before the size", func(t *testing.T) {
		rules := wantFilesRules("")
		rules.MessageLimit = 8 // above the path bytes of a.yaml, below the total with the link copy
		fs := testFilesOK(t, []Entry{wantReg("a.yaml", "0123456789"), wantLink("x", "/x"), wantLink("y", "a.yaml")}, rules)
		if !fs.Blocked {
			t.Fatal("want blocked")
		}
		testWantProblems(t, fs.Problems, wantUnresolved("x"))
	})
}

func TestFilesAcceptsNamesThatMerelyStartWithGit(t *testing.T) {
	fs := testFilesOK(t, []Entry{wantReg(".gitignore", "x"), wantReg(".github/workflows/ci.yml", "y"), wantReg("a/.gitattributes", "z"), wantReg("a/b.git/x", "w")}, wantFilesRules(""))
	if len(fs.Files) != 4 {
		t.Errorf("sent %d files, want 4", len(fs.Files))
	}
}

func TestFilesRejectsInvalidEntries(t *testing.T) {
	tests := []struct {
		name    string
		entries []Entry
	}{
		{"empty path", []Entry{wantReg("", "x")}},
		{"absolute path", []Entry{wantReg("/x", "x")}},
		{"empty segment", []Entry{wantReg("a//b", "x")}},
		{"dot segment", []Entry{wantReg("a/./b", "x")}},
		{"leading dot segment", []Entry{wantReg("./a", "x")}},
		{"trailing slash", []Entry{wantReg("a/", "x")}},
		{"dotdot segment", []Entry{wantReg("a/../b", "x")}},
		{"leading dotdot", []Entry{wantReg("../x", "x")}},
		{"lone dotdot", []Entry{wantDir("..")}},
		{".git directory", []Entry{wantReg(".git/config", "x")}},
		{".git file", []Entry{wantReg("a/.git", "x")}},
		{".GIT in the middle", []Entry{wantReg("a/.GIT/x", "x")}},
		{".Git mixed case", []Entry{wantReg(".Git/x", "x")}},
		{"invalid UTF-8", []Entry{wantReg("a/\xff.yaml", "x")}},
		{"duplicate path", []Entry{wantReg("a.yaml", "x"), wantReg("a.yaml", "y")}},
		{"duplicate across kinds", []Entry{wantReg("a", "x"), wantDir("a")}},
		{"file as parent", []Entry{wantReg("a", "x"), wantReg("a/b", "y")}},
		{"symlink as parent", []Entry{wantLink("a", "b"), wantReg("a/c", "y")}},
		{"gitlink as parent", []Entry{wantGitlink("a"), wantReg("a/c", "y")}},
		{"unknown mode 100600", []Entry{{Path: "a", Mode: 0o100600, Content: nil}}},
		{"unknown mode 777777", []Entry{{Path: "a", Mode: 0o777777}}},
		{"zero mode", []Entry{{Path: "a"}}},
		{"negative size", []Entry{{Path: "a", Mode: ModeFile, Size: -1}}},
		{"size larger than content", []Entry{{Path: "a", Mode: ModeFile, Size: 5, Content: []byte("abc")}}},
		{"size smaller than content", []Entry{{Path: "a", Mode: ModeFile, Size: 1, Content: []byte("abc")}}},
		{"executable with wrong size", []Entry{{Path: "a", Mode: ModeExecutable, Size: 9, Content: []byte("abc")}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if fs, err := Files(tc.entries, wantFilesRules("")); err == nil {
				t.Errorf("want an error, got %+v", fs)
			}
		})
	}
}

func TestFilesAcceptsWhatTruncationExcuses(t *testing.T) {
	// Size and Content may disagree only when the file is sent truncated.
	if _, err := Files([]Entry{{Path: "a", Mode: ModeFile, Size: 5, Content: []byte("abc"), Truncated: true}, {Path: "b", Mode: ModeFile, Size: 5, Truncated: true}}, wantFilesRules("")); err != nil {
		t.Errorf("Files: %v", err)
	}
}

func TestFilesRulesErrorsDoNotLeakPartialResults(t *testing.T) {
	fs, err := Files([]Entry{wantReg("ok.yaml", "x"), wantReg("../bad", "y")}, wantFilesRules(""))
	if err == nil {
		t.Fatal("want an error")
	}
	if fs.Files != nil || fs.Problems != nil || fs.Blocked {
		t.Errorf("an error comes with the zero FileSet, got %+v", fs)
	}
}

func TestFilesIgnoresInputOrder(t *testing.T) {
	entries := []Entry{
		wantReg("app/a.yaml", "a: 1\n"),
		wantReg("base/cm.yaml", "cm\n"),
		wantLink("app/link.yaml", "../base/cm.yaml"),
		wantLink("app/chain", "link.yaml"),
		wantLink("dl", "base"),
		wantLink("app/via-dir.yaml", "../dl/cm.yaml"),
		wantLink("docs/bad1", "/x"),
		wantLink("docs/bad2", "gone"),
		wantGitlink("vendor/lib"),
		wantDir("app"),
		{Path: "bin/x.dat", Mode: ModeFile, Size: 3, Content: []byte{1, 0, 2}},
		{Path: "app/big.yaml", Mode: ModeFile, Size: 50, Truncated: true},
	}
	base := testFilesOK(t, entries, wantFilesRules("app"))
	if base.Blocked || len(base.Files) == 0 || len(base.Problems) != 3 { // docs/bad1, docs/bad2 and the directory link dl
		t.Fatalf("unexpected base result %+v", base)
	}
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // a fixed seed keeps the permutations reproducible
	for i := 0; i < 25; i++ {
		perm := append([]Entry(nil), entries...)
		rng.Shuffle(len(perm), func(a, b int) { perm[a], perm[b] = perm[b], perm[a] })
		got := testFilesOK(t, perm, wantFilesRules("app"))
		if !reflect.DeepEqual(got, base) {
			t.Fatalf("permutation %d differs:\n got %+v\nwant %+v", i, got, base)
		}
	}
}

func TestFilesBlockedIsOrderIndependentToo(t *testing.T) {
	entries := []Entry{wantLink("app/z", "/x"), wantLink("app/a", "/x"), wantLink("app/m", "gone"), wantReg("app/f", "f")}
	base := testFilesOK(t, entries, wantFilesRules("app"))
	rng := rand.New(rand.NewSource(2)) //nolint:gosec // a fixed seed keeps the permutations reproducible
	for i := 0; i < 10; i++ {
		perm := append([]Entry(nil), entries...)
		rng.Shuffle(len(perm), func(a, b int) { perm[a], perm[b] = perm[b], perm[a] })
		if got := testFilesOK(t, perm, wantFilesRules("app")); !reflect.DeepEqual(got, base) {
			t.Fatalf("permutation %d differs: %+v vs %+v", i, got, base)
		}
	}
}

func TestFilesDoesNotChangeItsInput(t *testing.T) {
	entries := []Entry{wantReg("b", "bb"), wantReg("a", "aa"), wantLink("l", "a")}
	before := fmt.Sprintf("%+v", entries)
	testFilesOK(t, entries, wantFilesRules(""))
	if after := fmt.Sprintf("%+v", entries); after != before {
		t.Errorf("entries changed:\n%s\n%s", before, after)
	}
}

// path_resolution(7): an absolute target starts at the root of the
// filesystem, not at the repository; it never reads as a relative path.
func TestFilesAbsoluteTargetWhoseRelativeReadingExists(t *testing.T) {
	tree := []Entry{wantReg("app/base/cm.yaml", "a: 1\n"), wantReg("base/cm.yaml", "b: 2\n")}
	t.Run("as the first link", func(t *testing.T) {
		entries := append([]Entry{wantLink("app/x.yaml", "/base/cm.yaml")}, tree...)
		fs := testFilesOK(t, entries, wantFilesRules("app"))
		if !fs.Blocked || fs.Files != nil {
			t.Fatalf("want blocked with no files, got %+v", fs)
		}
		testWantProblems(t, fs.Problems, wantUnresolved("app/x.yaml"))
	})
	t.Run("as a later link in a chain", func(t *testing.T) {
		entries := append([]Entry{wantLink("app/x.yaml", "y.yaml"), wantLink("app/y.yaml", "/base/cm.yaml")}, tree...)
		fs := testFilesOK(t, entries, wantFilesRules("app"))
		if !fs.Blocked || fs.Files != nil {
			t.Fatalf("want blocked with no files, got %+v", fs)
		}
		testWantProblems(t, fs.Problems, wantUnresolved("app/x.yaml"), wantUnresolved("app/y.yaml"))
	})
}

// testWithDirs adds an explicit ModeDir entry for every parent path.
func testWithDirs(entries []Entry) []Entry {
	seen := map[string]bool{}
	out := append([]Entry(nil), entries...)
	for _, e := range entries {
		for i := 0; i < len(e.Path); i++ {
			if e.Path[i] == '/' && !seen[e.Path[:i]] {
				seen[e.Path[:i]] = true
				out = append(out, wantDir(e.Path[:i]))
			}
		}
	}
	return out
}

// An entry list from a local folder may omit directory entries; links resolve
// through implied directories as with explicit ones.
func TestFilesImpliedDirectoriesResolveLikeExplicitOnes(t *testing.T) {
	cm := "kind: ConfigMap\n"
	tests := []struct {
		name    string
		entries []Entry
	}{
		{"link through a directory link", []Entry{wantReg("real/cm.yaml", cm), wantLink("dl", "real"), wantLink("app/x.yaml", "../dl/cm.yaml")}},
		{"dotdot out of an implied directory", []Entry{wantReg("base/sub/cm.yaml", cm), wantLink("app/x.yaml", "../base/sub/../sub/cm.yaml")}},
		{"link to an implied directory fails", []Entry{wantReg("app/sub/f.yaml", "f"), wantLink("app/x.yaml", "sub")}},
		{"component after a missing implied directory fails", []Entry{wantReg("app/f.yaml", "f"), wantLink("app/x.yaml", "nodir/f.yaml")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			without := testFilesOK(t, tc.entries, wantFilesRules("app"))
			with := testFilesOK(t, testWithDirs(tc.entries), wantFilesRules("app"))
			if !reflect.DeepEqual(without, with) {
				t.Errorf("implied directories differ from explicit ones:\n without %+v\n with    %+v", without, with)
			}
			if strings.Contains(tc.name, "fails") {
				if !without.Blocked {
					t.Errorf("want blocked, got %+v", without)
				}
				return
			}
			if without.Blocked {
				t.Fatalf("blocked: %s", testFmtProblems(without.Problems))
			}
			f, ok := testFindFile(without.Files, "app/x.yaml")
			if !ok || string(f.Content) != cm {
				t.Errorf("app/x.yaml = %+v (found %v), want the content of the target", f, ok)
			}
		})
	}
}

func testFindFile(files []rpc.File, path string) (rpc.File, bool) {
	for _, f := range files {
		if f.Path == path {
			return f, true
		}
	}
	return rpc.File{}, false
}

func TestFilesRejectsNegativeSizeOnAnyKind(t *testing.T) {
	tests := []struct {
		name  string
		entry Entry
	}{
		{"directory", Entry{Path: "d", Mode: ModeDir, Size: -1}},
		{"symlink", Entry{Path: "l", Mode: ModeSymlink, Size: -1, Content: []byte("x")}},
		{"submodule", Entry{Path: "s", Mode: ModeSubmodule, Size: -1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if fs, err := Files([]Entry{tc.entry}, wantFilesRules("")); err == nil {
				t.Errorf("want an error, got %+v", fs)
			}
		})
	}
}
