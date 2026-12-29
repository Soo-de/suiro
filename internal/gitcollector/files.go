package gitcollector

import (
	"bytes"
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const (
	binaryProbe = 8000 // git's buffer_is_binary looks at this many bytes
	maxHops     = 40   // links followed in one resolution, MAXSYMLINKS of path_resolution(7)
	lfsPointer  = "version https://git-lfs.github.com/spec/v1\n"
)

// Mode is a git tree entry mode.
type Mode uint32

// The modes a tree entry has once canonicalized (git's canon_mode).
const (
	ModeDir        Mode = 0o040000
	ModeFile       Mode = 0o100644
	ModeExecutable Mode = 0o100755
	ModeSymlink    Mode = 0o120000
	ModeSubmodule  Mode = 0o160000
)

// Entry is one repository tree entry, from git or a local folder.
type Entry struct {
	Path      string // slash-separated, relative to the repository root
	Mode      Mode
	Size      int64  // regular file: size as committed; equals len(Content) unless Truncated
	Content   []byte // regular file: content as committed; symbolic link: its target, nil when unknown
	Truncated bool   // regular file: send it truncated (content unread, not as committed, or already dropped by Files' rules); Content is then ignored
}

// FileRules are the parameters of Files.
type FileRules struct {
	Source       model.SourceID
	Path         string // registered Path; "" or "." = root
	Kind         model.RenderKind
	FileLimit    int64
	MessageLimit int
}

// FileSet is what Files makes of a tree.
type FileSet struct {
	Files    []rpc.File      // sorted by path; nil when Blocked
	Problems []model.Problem // canonical order: warnings, or when Blocked the input-level problems of the blocking step
	Blocked  bool            // publish Problems with no objects; do not render
}

// Files applies the Files rules to a tree. Cost O(E log E + S·40·D) for E
// entries, S links, path depth D.
func Files(entries []Entry, rules FileRules) (FileSet, error) {
	ix, err := newTreeIndex(entries, rules)
	if err != nil {
		return FileSet{}, err
	}
	if ps := ix.inputStops(); len(ps) > 0 {
		return blocked(ps), nil
	}
	if ix.pathBytes() > rules.MessageLimit {
		return blocked([]model.Problem{sourceProblem(rules.Source, model.ReasonRenderLimit, msgRequestTooBig)}), nil
	}
	files, unresolved, skipped := ix.collect()
	if len(unresolved) > 0 {
		return blocked(unresolved), nil
	}
	total := 0
	for _, f := range files {
		total += len(f.Path) + len(f.Content)
	}
	if total > rules.MessageLimit {
		return blocked([]model.Problem{sourceProblem(rules.Source, model.ReasonRenderLimit, msgRequestTooBig)}), nil
	}
	slices.SortFunc(files, func(a, b rpc.File) int { return cmp.Compare(a.Path, b.Path) })
	return FileSet{Files: files, Problems: collector.SortProblems(skipped)}, nil
}

func blocked(ps []model.Problem) FileSet {
	return FileSet{Problems: collector.SortProblems(ps), Blocked: true}
}

// treeIndex is a validated tree, indexed by path once.
type treeIndex struct {
	rules   FileRules
	entries []Entry
	byPath  map[string]int  // path → index into entries
	implied map[string]bool // directories that only exist as parents of other entries
	base    string          // registered Path, clean; "" for the root
	cr      contentRules
}

// newTreeIndex validates entries (see Files) and indexes them. Cost O(E·D),
// each directory walked once.
func newTreeIndex(entries []Entry, rules FileRules) (*treeIndex, error) {
	ix := &treeIndex{
		rules:   rules,
		entries: entries,
		byPath:  make(map[string]int, len(entries)),
		implied: map[string]bool{},
		cr:      newContentRules(rules),
	}
	if b := path.Clean(rules.Path); b != "." {
		ix.base = b
	}
	for i := range entries {
		e := &entries[i]
		if err := checkEntry(e); err != nil {
			return nil, err
		}
		if _, dup := ix.byPath[e.Path]; dup {
			return nil, fmt.Errorf("gitcollector: entry %q appears twice", e.Path)
		}
		ix.byPath[e.Path] = i
	}
	for i := range entries {
		for p := path.Dir(entries[i].Path); p != "."; p = path.Dir(p) {
			if ix.implied[p] {
				break
			}
			ix.implied[p] = true
			if j, ok := ix.byPath[p]; ok && entries[j].Mode != ModeDir {
				return nil, fmt.Errorf("gitcollector: entry %q is not a directory but has entries below it", p)
			}
		}
	}
	return ix, nil
}

// checkEntry reports an entry no tree can hold.
func checkEntry(e *Entry) error {
	if err := checkPath(e.Path); err != nil {
		return err
	}
	switch e.Mode {
	case ModeDir, ModeSymlink, ModeSubmodule:
	case ModeFile, ModeExecutable:
		if !e.Truncated && e.Size != int64(len(e.Content)) {
			return fmt.Errorf("gitcollector: entry %q: size %d differs from its content", e.Path, e.Size)
		}
	default:
		return fmt.Errorf("gitcollector: entry %q: unknown mode %#o", e.Path, uint32(e.Mode))
	}
	if e.Size < 0 {
		return fmt.Errorf("gitcollector: entry %q: negative size", e.Path)
	}
	return nil
}

// checkPath accepts a clean, relative, slash-separated UTF-8 path without
// "." , ".." or ".git" (any case) segments.
func checkPath(p string) error {
	bad := func(why string) error { return fmt.Errorf("gitcollector: entry path %q: %s", p, why) }
	switch {
	case p == "":
		return bad("empty")
	case !utf8.ValidString(p):
		return bad("not valid UTF-8")
	case p[0] == '/':
		return bad("absolute")
	case path.Clean(p) != p:
		return bad("not clean")
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." || strings.EqualFold(seg, ".git") {
			return bad("has a " + seg + " segment")
		}
	}
	return nil
}

// under reports whether p is the registered path or below it.
func (ix *treeIndex) under(p string) bool {
	return ix.base == "" || p == ix.base || strings.HasPrefix(p, ix.base+"/")
}

func (ix *treeIndex) isDir(p string) bool {
	if i, ok := ix.byPath[p]; ok {
		return ix.entries[i].Mode == ModeDir
	}
	return ix.implied[p]
}

// inputStops returns the problems of the first stop that finds any: a
// submodule at or under Path, then a Path that is not a directory.
func (ix *treeIndex) inputStops() []model.Problem {
	var ps []model.Problem
	for i := range ix.entries {
		if e := &ix.entries[i]; e.Mode == ModeSubmodule && ix.under(e.Path) {
			ps = append(ps, pathProblem(ix.rules.Source, model.ReasonSubmoduleUnread, msgSubmoduleUnread, e.Path))
		}
	}
	if len(ps) > 0 {
		return ps
	}
	if ix.base != "" && !ix.isDir(ix.base) {
		return []model.Problem{sourceProblem(ix.rules.Source, model.ReasonSourcePathMissing, msgPathNotFound)}
	}
	return nil
}

// pathBytes is the size the paths of the regular files alone add to a
// request.
func (ix *treeIndex) pathBytes() int {
	n := 0
	for i := range ix.entries {
		if e := &ix.entries[i]; isRegular(e.Mode) {
			n += len(e.Path)
		}
	}
	return n
}

func isRegular(m Mode) bool { return m == ModeFile || m == ModeExecutable }

// collect turns regular files and resolvable links into files. Links that do
// not resolve become unresolved problems under Path and skipped warnings
// elsewhere.
func (ix *treeIndex) collect() (files []rpc.File, unresolved, skipped []model.Problem) {
	src := ix.rules.Source
	for i := range ix.entries {
		e := &ix.entries[i]
		switch {
		case isRegular(e.Mode):
			files = append(files, ix.cr.file(e))
		case e.Mode == ModeSymlink:
			target, ok := ix.resolve(e.Path)
			if ok {
				f := ix.cr.file(&ix.entries[ix.byPath[target]])
				f.Path = e.Path
				files = append(files, f)
			} else if ix.under(e.Path) {
				unresolved = append(unresolved, pathProblem(src, model.ReasonSymlinkUnresolved, msgSymlinkUnresolved, e.Path))
			} else {
				p := pathProblem(src, model.ReasonSymlinkSkipped, msgSymlinkUnresolved, e.Path)
				p.Subject = e.Path
				skipped = append(skipped, p)
			}
		}
	}
	return files, unresolved, skipped
}

// resolve follows the link at p as path_resolution(7) does and returns the
// regular file it ends at. Each component is looked up once and each link
// followed expands in place, so the cost is O(maxHops·D).
func (ix *treeIndex) resolve(p string) (string, bool) {
	e := &ix.entries[ix.byPath[p]]
	if len(e.Content) == 0 || e.Content[0] == '/' {
		return "", false
	}
	var cur []string
	if d := path.Dir(p); d != "." {
		cur = strings.Split(d, "/")
	}
	queue := strings.Split(string(e.Content), "/")
	hops := 1
	file := ""
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			if file != "" || len(cur) == 0 {
				return "", false
			}
			cur = cur[:len(cur)-1]
			continue
		}
		if file != "" {
			return "", false // a component after a regular file
		}
		next := c
		if len(cur) > 0 {
			next = strings.Join(cur, "/") + "/" + c
		}
		i, ok := ix.byPath[next]
		if !ok {
			if !ix.implied[next] {
				return "", false
			}
			cur = append(cur, c)
			continue
		}
		switch t := &ix.entries[i]; {
		case t.Mode == ModeDir:
			cur = append(cur, c)
		case t.Mode == ModeSymlink:
			hops++
			if hops > maxHops || len(t.Content) == 0 || t.Content[0] == '/' {
				return "", false
			}
			queue = append(strings.Split(string(t.Content), "/"), queue...)
		case isRegular(t.Mode):
			file = next
		default:
			return "", false // a gitlink
		}
	}
	return file, file != ""
}

// contentRules decides which regular files are sent truncated for what they
// hold; archive.go applies the same rules while streaming.
type contentRules struct {
	kind      model.RenderKind
	chartsDir string // archives below it are sent whole for a helm source
	fileLimit int64
}

func newContentRules(rules FileRules) contentRules {
	dir := "charts/"
	if b := path.Clean(rules.Path); b != "." {
		dir = b + "/charts/"
	}
	return contentRules{kind: rules.Kind, chartsDir: dir, fileLimit: rules.FileLimit}
}

// truncates reports whether the regular file at p, of the given committed
// size and content, is sent with no content.
func (cr contentRules) truncates(p string, size int64, content []byte) bool {
	if size > cr.fileLimit || bytes.HasPrefix(content, []byte(lfsPointer)) {
		return true
	}
	probe := content[:min(len(content), binaryProbe)]
	if bytes.IndexByte(probe, 0) < 0 {
		return false
	}
	// helm loads only .tgz files below charts/ as archives (loader/load.go).
	chart := cr.kind == model.RenderHelm && strings.HasSuffix(p, ".tgz") && strings.HasPrefix(p, cr.chartsDir)
	return !chart
}

// file returns the file sent for the regular entry e.
func (cr contentRules) file(e *Entry) rpc.File {
	if e.Truncated || cr.truncates(e.Path, e.Size, e.Content) {
		return rpc.File{Path: e.Path, Truncated: true}
	}
	return rpc.File{Path: e.Path, Content: e.Content}
}
