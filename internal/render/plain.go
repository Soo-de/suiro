package render

import (
	"slices"
	"strings"
	"unicode"

	"github.com/Soo-de/suiro/internal/model"
)

// plainManifests returns the documents of every .yaml, .yml and .json file
// under dir, recursively, in bytewise path order, documents in file order.
// The expectations file at the top of dir is not a manifest. A truncated
// manifest fails the job; a truncated file of another kind is ignored.
func plainManifests(t *tree, dir string) ([]manifest, *failure) {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	skip := prefix + model.ExpectationsFileName
	var paths []string
	for p := range t.files {
		if !strings.HasPrefix(p, prefix) || p == skip {
			continue
		}
		if strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".json") {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	for _, p := range paths {
		if t.files[p].Truncated {
			return nil, fail(model.ReasonRenderLimit, msgFileTruncated, p, 0)
		}
	}
	var out []manifest
	for _, p := range paths {
		out = append(out, splitDocuments(p, string(t.files[p].Content))...)
	}
	return out, nil
}

// splitDocuments cuts text at lines starting with "---" (a comment may
// follow). Documents without content are dropped. Lines are counted from
// the start of the file, leading white space included.
func splitDocuments(file, text string) []manifest {
	trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
	number := 1 + strings.Count(text[:len(text)-len(trimmed)], "\n")
	var out []manifest
	var lines []string
	start := number
	flush := func() {
		if m, ok := newManifest(file, start, lines); ok {
			out = append(out, m)
		}
	}
	for _, line := range strings.Split(trimmed, "\n") {
		if rest, ok := strings.CutPrefix(line, "---"); ok {
			flush()
			start, lines = number, []string{strings.TrimLeft(rest, " \t")}
		} else {
			lines = append(lines, line)
		}
		number++
	}
	flush()
	return out
}

// newManifest returns the document of lines starting at line start, or false
// when it holds only blank lines and comments.
func newManifest(file string, start int, lines []string) (manifest, bool) {
	for i, l := range lines {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			return manifest{file: file, start: start, line: start + i, text: strings.Join(lines, "\n")}, true
		}
	}
	return manifest{}, false
}
