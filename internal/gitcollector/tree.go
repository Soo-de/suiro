package gitcollector

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

// treeItem is one entry of the commit's tree listing, the authority on what
// the repository holds.
type treeItem struct {
	path string
	mode Mode
	size int64    // blobs only
	id   [20]byte // blobs only: the git object ID
}

// treeListing is the parsed answer of GitHub's recursive tree call.
type treeListing struct {
	items []treeItem
	// unlisted: GitHub cut the listing (100,000 entries, 7 MB) or it is over
	// maxTreeBytes; items is then empty.
	unlisted bool
}

// treeAnswer holds the fields read from the tree answer; the rest of each
// node (its url) is skipped by the decoder.
type treeAnswer struct {
	Truncated bool       `json:"truncated"`
	Tree      []treeNode `json:"tree"`
}

type treeNode struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size *int64 `json:"size"`
}

// listTree reads the recursive tree of commit sha.
func (r *Reader) listTree(ctx context.Context, t target, sha string) (treeListing, error) {
	const op = "list tree"
	resp, err := r.do(ctx, t, call{op: op, path: "/git/trees/" + sha, query: "recursive=1", accept: "application/vnd.github+json"})
	if err != nil {
		return treeListing{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	lr := &io.LimitedReader{R: resp.Body, N: maxTreeBytes + 1}
	var ans treeAnswer
	err = json.NewDecoder(lr).Decode(&ans)
	if lr.N <= 0 {
		return treeListing{unlisted: true}, nil
	}
	if err != nil {
		return treeListing{}, transportError(op, err)
	}
	if ans.Truncated {
		return treeListing{unlisted: true}, nil
	}
	items := make([]treeItem, 0, len(ans.Tree))
	for i := range ans.Tree {
		it, err := ans.Tree[i].item()
		if err != nil {
			return treeListing{}, fmt.Errorf("gitcollector: %s: entry %q: %w", op, ans.Tree[i].Path, err)
		}
		items = append(items, it)
	}
	return treeListing{items: items}, nil
}

// item canonicalizes a node as git's canon_mode does: any 100xxx blob is a
// regular file, executable when its owner execute bit is set, since old
// repositories hold modes such as 100664.
func (n treeNode) item() (treeItem, error) {
	raw, err := strconv.ParseUint(n.Mode, 8, 32)
	if err != nil {
		return treeItem{}, fmt.Errorf("mode %q is not octal", n.Mode)
	}
	it := treeItem{path: n.Path}
	switch n.Type {
	case "tree":
		if raw != uint64(ModeDir) {
			return treeItem{}, fmt.Errorf("mode %q does not fit type tree", n.Mode)
		}
		it.mode = ModeDir
	case "commit":
		if raw != uint64(ModeSubmodule) {
			return treeItem{}, fmt.Errorf("mode %q does not fit type commit", n.Mode)
		}
		it.mode = ModeSubmodule
	case "blob":
		switch {
		case raw&0o170000 == 0o100000 && raw&0o100 != 0:
			it.mode = ModeExecutable
		case raw&0o170000 == 0o100000:
			it.mode = ModeFile
		case raw == uint64(ModeSymlink):
			it.mode = ModeSymlink
		default:
			return treeItem{}, fmt.Errorf("mode %q does not fit type blob", n.Mode)
		}
		if n.Size == nil || *n.Size < 0 {
			return treeItem{}, fmt.Errorf("blob without a valid size")
		}
		it.size = *n.Size
		if len(n.SHA) != 40 {
			return treeItem{}, fmt.Errorf("blob without a 40-digit ID")
		}
		if _, err := hex.Decode(it.id[:], []byte(n.SHA)); err != nil {
			return treeItem{}, fmt.Errorf("blob ID is not hex")
		}
	default:
		return treeItem{}, fmt.Errorf("unknown type %q", n.Type)
	}
	return it, nil
}

// entries lists the tree as Files takes it with no content read yet: every
// regular file truncated, every link's target unknown.
func (l treeListing) entries() []Entry {
	es := make([]Entry, len(l.items))
	for i, it := range l.items {
		es[i] = Entry{Path: it.path, Mode: it.mode, Size: it.size, Truncated: isRegular(it.mode)}
	}
	return es
}

// blobBytes is the sum of the blob sizes: what an archive holds if nothing
// is converted.
func (l treeListing) blobBytes() int64 {
	var n int64
	for _, it := range l.items {
		n += it.size
	}
	return n
}
