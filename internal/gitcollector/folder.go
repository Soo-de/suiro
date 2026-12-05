package gitcollector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// gitDirName is the name git's metadata lives under, matched in any case.
const gitDirName = ".git"

// FolderConfig configures a Folder.
type FolderConfig struct {
	Renderer     rpc.Renderer     // required
	MessageLimit int              // > 0
	ObjectLimit  int              // > 0
	FileLimit    int64            // > 0; a larger file is sent truncated
	ArchiveLimit int64            // > 0; regular files summing above it are not read
	Now          func() time.Time // nil = time.Now
}

// Folder reads git sources from a local folder, taken as one repository's
// working tree. It holds the tree as OpenFolder found it, so later changes on
// disk do not show. It is immutable and safe for concurrent use.
type Folder struct {
	step         renderStep
	entries      []Entry
	blobBytes    int64 // what git's blobs of the tree would sum to
	messageLimit int
	fileLimit    int64
	archiveLimit int64
}

// OpenFolder reads the tree below dir, once. Nothing outside dir is opened
// and nothing is written; ".git" entries (any case) are skipped, and a
// directory below dir that holds one is a single gitlink entry with nothing
// below it listed or read, as git records a nested repository. Links are
// kept as links, and pipes, sockets and devices, which git cannot hold, are
// left out without being opened. It errors on a bad config, a dir that is
// missing or not a directory, a failed walk or read and a path that is not
// valid UTF-8.
func OpenFolder(dir string, cfg FolderConfig) (*Folder, error) {
	switch {
	case cfg.Renderer == nil:
		return nil, errors.New("gitcollector: Renderer is required")
	case cfg.MessageLimit <= 0 || cfg.ObjectLimit <= 0 || cfg.FileLimit <= 0 || cfg.ArchiveLimit <= 0:
		return nil, errors.New("gitcollector: every limit must be positive")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	f := &Folder{
		step: renderStep{
			renderer:     cfg.Renderer,
			objectLimit:  cfg.ObjectLimit,
			messageLimit: cfg.MessageLimit,
			now:          now,
		},
		messageLimit: cfg.MessageLimit,
		fileLimit:    cfg.FileLimit,
		archiveLimit: cfg.ArchiveLimit,
	}
	if err := f.load(dir); err != nil {
		return nil, fmt.Errorf("gitcollector: folder: %w", err)
	}
	return f, nil
}

// load lists the tree below dir and then, when it is within the archive
// limit, reads the file contents. os.Root keeps every access inside dir.
func (f *Folder) load(dir string) error {
	// Checked first: opening a named pipe given as dir would block.
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	regular, err := f.list(root)
	if err != nil || regular > f.archiveLimit {
		return err
	}
	for i := range f.entries {
		if e := &f.entries[i]; isRegular(e.Mode) && e.Size <= f.fileLimit {
			if err := f.read(root, e); err != nil {
				return err
			}
		}
	}
	return nil
}

// list fills the entries with every file and link below root, files not yet
// read, and returns the bytes of the regular files. Directories stay implied
// by what they hold, as in git.
func (f *Folder) list(root *os.Root) (regular int64, err error) {
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case p == ".":
			return nil
		case strings.EqualFold(d.Name(), gitDirName):
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case !utf8.ValidString(p):
			return fmt.Errorf("path %q is not valid UTF-8", p)
		case d.IsDir():
			// Git records a directory that holds its own repository as a
			// gitlink and never lists what is inside it.
			holds, err := holdsRepository(root.FS(), p)
			if err != nil {
				return err
			}
			if holds {
				f.entries = append(f.entries, Entry{Path: p, Mode: ModeSubmodule})
				return fs.SkipDir
			}
			return nil
		}
		info, err := root.Lstat(p)
		if err != nil {
			return err
		}
		switch mode := info.Mode(); {
		case mode.IsRegular():
			e := Entry{Path: p, Mode: ModeFile, Size: info.Size(), Truncated: true}
			if mode.Perm()&0o100 != 0 {
				e.Mode = ModeExecutable
			}
			f.entries = append(f.entries, e)
			regular += e.Size
			f.blobBytes += e.Size
		case mode&fs.ModeSymlink != 0:
			target, err := root.Readlink(p)
			if err != nil {
				return err
			}
			f.entries = append(f.entries, Entry{Path: p, Mode: ModeSymlink, Content: []byte(target)})
			f.blobBytes += int64(len(target))
		}
		return nil
	})
	return regular, err
}

// holdsRepository reports whether the directory dir has an entry named
// like git's metadata directory, of any case and kind, which makes it a
// submodule or a nested repository.
func holdsRepository(fsys fs.FS, dir string) (bool, error) {
	children, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(children, func(c fs.DirEntry) bool { return strings.EqualFold(c.Name(), gitDirName) }), nil
}

// read fills in the content of e. A file that has grown over the file limit
// since it was listed stays truncated.
func (f *Folder) read(root *os.Root, e *Entry) error {
	file, err := root.Open(e.Path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(io.LimitReader(file, min(f.fileLimit, math.MaxInt64-1)+1))
	if err != nil {
		return err
	}
	if int64(len(content)) <= f.fileLimit {
		e.Content, e.Size, e.Truncated = content, int64(len(content)), false
	}
	return nil
}

// requestBytes is the path and content bytes of every regular file whose
// content would be sent, counted as readArchive counts them for a GitHub read,
// so both reads stop on the same trees.
func (f *Folder) requestBytes(ix *treeIndex) int {
	n := 0
	for i := range f.entries {
		e := &f.entries[i]
		if !isRegular(e.Mode) {
			continue
		}
		n += len(e.Path)
		if !e.Truncated && !ix.cr.truncates(e.Path, e.Size, e.Content) {
			n += len(e.Content)
		}
	}
	return n
}

// Read renders src from the folder, applying git-collector's stops in its
// order: a submodule under Path or Path not a directory, blob total over the
// archive limit, request over the message limit, then those of Files. It
// returns a complete snapshot with an empty Revision, since a working tree
// has no commit, or an error. It errors on a source that is not a git source
// and on a done ctx.
func (f *Folder) Read(ctx context.Context, src model.Source) (model.Snapshot, error) {
	if src.Kind != model.SourceGit || src.Git == nil {
		return model.Snapshot{}, fmt.Errorf("gitcollector: source %q is not a git source", src.ID)
	}
	if err := ctx.Err(); err != nil {
		return model.Snapshot{}, fmt.Errorf("gitcollector: read stopped: %w", err)
	}
	started := f.step.now().UTC()
	stop := func(ps []model.Problem) (model.Snapshot, error) {
		return f.step.snapshot(src, "", started, nil, ps)
	}
	rules := FileRules{
		Source:       src.ID,
		Path:         src.Git.Path,
		Kind:         src.Git.Render,
		FileLimit:    f.fileLimit,
		MessageLimit: f.messageLimit,
	}
	ix, err := newTreeIndex(f.entries, rules)
	if err != nil {
		return model.Snapshot{}, err
	}
	if ps := ix.inputStops(); len(ps) > 0 {
		return stop(ps)
	}
	if f.blobBytes > f.archiveLimit {
		return stop([]model.Problem{sourceProblem(src.ID, model.ReasonRenderLimit, msgArchiveTooLarge)})
	}
	if f.requestBytes(ix) > f.messageLimit {
		return stop([]model.Problem{sourceProblem(src.ID, model.ReasonRenderLimit, msgRequestTooBig)})
	}
	files, err := Files(f.entries, rules)
	if err != nil {
		return model.Snapshot{}, err
	}
	if files.Blocked {
		return stop(files.Problems)
	}
	return f.step.finish(ctx, src, "", started, files)
}
