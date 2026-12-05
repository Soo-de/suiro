package gitcollector

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1" //nolint:gosec // git object IDs are SHA-1 (Pro Git 10.2): integrity, not security
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/model"
)

// archiveSpec holds what reading one archive needs besides the tree.
type archiveSpec struct {
	source       model.SourceID
	rules        contentRules
	archiveLimit int64
	messageLimit int
}

// readArchive streams the .tar.gz of a commit once and returns the tree as
// entries with the content the archive holds for it. The tree is the
// authority: a file is used only when its content, or its CRLF inverse,
// hashes to its tree blob ID; any other file (left out of the archive,
// changed by export-subst or ident, an LFS pointer, binary, over the file
// limit) is returned truncated. When the archive or the request outgrows a
// limit it returns that problem instead, without reading on. Cost
// O(archive bytes + E) for E tree entries; memory is the kept content plus
// at most 2×FileLimit. It errors on a stream that is not a complete git
// archive of the tree, including a tar without its end-of-archive marker.
func readArchive(body io.Reader, list treeListing, spec archiveSpec) ([]Entry, []model.Problem, error) {
	gz, err := gzip.NewReader(body)
	if err != nil {
		return nil, nil, fmt.Errorf("gitcollector: archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	cr := &countingReader{r: gz}
	tr := tar.NewReader(cr)

	items := list.items
	at := make(map[string]int, len(items)) // blobs by path
	kept := 0                              // path and content bytes the request would hold
	for i, it := range items {
		if isRegular(it.mode) || it.mode == ModeSymlink {
			at[it.path] = i
		}
		if isRegular(it.mode) {
			kept += len(it.path)
		}
	}
	contents := make([][]byte, len(items)) // nil: not usable
	seen := make([]bool, len(items))
	var archived int64
	prefix := ""
	var bodyEnd int64 // stream offset where the last entry's data and padding end

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			// Next reports EOF at any block boundary; only two zero blocks
			// after the last entry make the archive complete.
			if cr.n-bodyEnd < tarEndBytes || cr.zeros < tarEndBytes {
				return nil, nil, errors.New("gitcollector: archive: missing end-of-archive marker")
			}
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("gitcollector: archive: %w", err)
		}
		bodyEnd = cr.n + paddedSize(hdr)
		// Every declared size counts, whether the entry is read, skipped or
		// rejected below.
		archived += hdr.Size
		if archived > spec.archiveLimit {
			return nil, []model.Problem{sourceProblem(spec.source, model.ReasonRenderLimit, msgArchiveTooLarge)}, nil
		}
		// A name no JSON listing can carry byte for byte is not matched; its
		// tree entry, if any, is sent truncated.
		if hdr.Typeflag == tar.TypeXGlobalHeader || !utf8.ValidString(hdr.Name) {
			continue
		}
		if prefix == "" {
			top, _, nested := strings.Cut(hdr.Name, "/")
			if top == "" || !nested && hdr.Typeflag != tar.TypeDir {
				return nil, nil, errors.New("gitcollector: archive: entry outside a top-level directory")
			}
			prefix = top
		}
		rel, ok := strings.CutPrefix(hdr.Name, prefix+"/")
		if !ok && hdr.Name != prefix {
			return nil, nil, errors.New("gitcollector: archive: entry outside the top-level directory")
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeSymlink {
			return nil, nil, fmt.Errorf("gitcollector: archive: unsupported entry type %q", string(hdr.Typeflag))
		}
		if path.Clean(rel) != rel {
			return nil, nil, errors.New("gitcollector: archive: entry path is not clean")
		}
		i, ok := at[rel]
		if !ok {
			return nil, nil, errors.New("gitcollector: archive: entry not in the tree")
		}
		it := items[i]
		if seen[i] {
			return nil, nil, errors.New("gitcollector: archive: entry appears twice")
		}
		seen[i] = true

		if hdr.Typeflag == tar.TypeSymlink {
			if it.mode != ModeSymlink {
				return nil, nil, errors.New("gitcollector: archive: link where the tree has a file")
			}
			if int64(len(hdr.Linkname)) == it.size && blobID([]byte(hdr.Linkname)) == it.id {
				contents[i] = []byte(hdr.Linkname)
			}
			continue
		}
		if !isRegular(it.mode) {
			return nil, nil, errors.New("gitcollector: archive: file where the tree has a link")
		}
		// Too big to send, or too far from the committed size to be the blob
		// even after CRLF conversion: not worth reading.
		if it.size > spec.rules.fileLimit || hdr.Size > 2*it.size {
			continue
		}
		buf := make([]byte, hdr.Size)
		if _, err := io.ReadFull(tr, buf); err != nil {
			return nil, nil, fmt.Errorf("gitcollector: archive: %w", err)
		}
		content, ok := committedContent(buf, it)
		if !ok || spec.rules.truncates(rel, it.size, content) {
			continue
		}
		kept += len(content)
		if kept > spec.messageLimit {
			return nil, []model.Problem{sourceProblem(spec.source, model.ReasonRenderLimit, msgRequestTooBig)}, nil
		}
		contents[i] = content
	}

	// The gzip trailer (CRC and length) is what tells a stream cut at a tar
	// entry boundary from a complete archive.
	if _, err := io.CopyN(io.Discard, gz, maxTrailerBytes+1); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("data after the tar end marker")
		}
		return nil, nil, fmt.Errorf("gitcollector: archive: %w", err)
	}

	entries := make([]Entry, len(items))
	for i, it := range items {
		e := Entry{Path: it.path, Mode: it.mode, Size: it.size}
		switch {
		case isRegular(it.mode):
			e.Content, e.Truncated = contents[i], contents[i] == nil
		case it.mode == ModeSymlink:
			e.Content = contents[i]
		}
		entries[i] = e
	}
	return entries, nil, nil
}

// committedContent returns the blob the archived bytes stand for: the bytes
// themselves, or those with CRLF turned back to LF when git's eol conversion
// wrote them. git leaves a file that already holds a CR alone, so the
// inverse is exact; any other difference (export-subst, ident) is not
// recoverable. It may rewrite archived in place; a converted result is a
// copy of exactly its length, so the larger archived buffer is not kept.
func committedContent(archived []byte, it treeItem) ([]byte, bool) {
	if int64(len(archived)) == it.size && blobID(archived) == it.id {
		return archived, true
	}
	if !bytes.Contains(archived, []byte("\r\n")) {
		return nil, false
	}
	lf := undoCRLF(archived)
	if int64(len(lf)) == it.size && blobID(lf) == it.id {
		return bytes.Clone(lf), true
	}
	return nil, false
}

// undoCRLF turns every CRLF in b into LF in place and returns the shortened
// slice; the result equals bytes.ReplaceAll(b, "\r\n", "\n").
func undoCRLF(b []byte) []byte {
	w := 0
	for r := 0; r < len(b); r++ {
		if b[r] == '\r' && r+1 < len(b) && b[r+1] == '\n' {
			continue
		}
		b[w] = b[r]
		w++
	}
	return b[:w]
}

// A tar ends with two zero blocks.
const (
	tarBlock    = 512
	tarEndBytes = 2 * tarBlock
)

// paddedSize is the data of an entry as the tar stream holds it: its size
// rounded up to whole blocks, none for a type that has no data.
func paddedSize(hdr *tar.Header) int64 {
	switch hdr.Typeflag {
	case tar.TypeLink, tar.TypeSymlink, tar.TypeChar, tar.TypeBlock, tar.TypeDir, tar.TypeFifo:
		return 0
	}
	return (hdr.Size + tarBlock - 1) / tarBlock * tarBlock
}

// countingReader counts the bytes read through it and the zero bytes that
// end them, which is how readArchive sees the tar end marker.
type countingReader struct {
	r     io.Reader
	n     int64 // bytes read so far
	zeros int64 // length of the run of zero bytes ending at n
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	for _, b := range p[:n] {
		if b == 0 {
			c.zeros++
		} else {
			c.zeros = 0
		}
	}
	c.n += int64(n)
	return n, err
}

// blobID is the git object ID of a blob: SHA-1 of "blob <size>\0<content>".
func blobID(content []byte) [20]byte {
	h := sha1.New() //nolint:gosec // git object IDs are SHA-1 (Pro Git 10.2): integrity, not security
	h.Write([]byte("blob " + strconv.Itoa(len(content)) + "\x00"))
	h.Write(content)
	var id [20]byte
	h.Sum(id[:0])
	return id
}
