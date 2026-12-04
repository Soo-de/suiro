package render

import (
	"path"
	"strings"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// tree is the request's file set with its directories.
type tree struct {
	files map[string]rpc.File
	dirs  map[string]struct{}
}

// newTree checks every path of files and indexes them. It fails when a path
// is empty, ".", absolute, not valid UTF-8 (proto3 strings must be, so gRPC
// mode and in-process mode give the same result), not clean, has a ".."
// segment, repeats, or is both a file and the directory of another file. The
// path is never quoted.
func newTree(files []rpc.File) (*tree, *failure) {
	t := &tree{files: make(map[string]rpc.File, len(files)), dirs: map[string]struct{}{}}
	bad := func() (*tree, *failure) {
		return nil, fail(model.ReasonRenderFailed, msgInvalidPath, "", 0)
	}
	for _, f := range files {
		p := f.Path
		if p == "" || p == "." || !utf8.ValidString(p) || strings.HasPrefix(p, "/") || path.Clean(p) != p || hasDotDot(p) {
			return bad()
		}
		if _, dup := t.files[p]; dup {
			return bad()
		}
		t.files[p] = f
	}
	for p := range t.files {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if _, isFile := t.files[d]; isFile {
				return bad()
			}
			t.dirs[d] = struct{}{}
		}
	}
	return t, nil
}

func hasDotDot(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// root returns p as a directory of the tree ("" for the repository root),
// or a source-path-missing failure.
func (t *tree) root(p string) (string, *failure) {
	if p == "" || p == "." {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") && path.Clean(p) == p && !hasDotDot(p) {
		if _, ok := t.dirs[p]; ok {
			return p, nil
		}
	}
	return "", fail(model.ReasonSourcePathMissing, msgPathNotFound, "", 0)
}
