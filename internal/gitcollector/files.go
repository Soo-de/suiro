package gitcollector

import (
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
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
	return FileSet{}, errNotImplemented
}
