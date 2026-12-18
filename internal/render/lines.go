package render

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
)

// yamlv3Documents returns every document of content as a node tree, which
// keeps lines and repeated keys and does not expand aliases.
func yamlv3Documents(content []byte) ([]*yamlv3.Node, error) {
	dec := yamlv3.NewDecoder(bytes.NewReader(content))
	var out []*yamlv3.Node
	for {
		n := &yamlv3.Node{}
		switch err := dec.Decode(n); {
		case errors.Is(err, io.EOF):
			return out, nil
		case err != nil:
			return nil, err
		}
		out = append(out, n)
	}
}

// isEmptyDocument reports whether nothing is written in the document d.
func isEmptyDocument(d *yamlv3.Node) bool {
	if len(d.Content) == 0 {
		return true
	}
	n := d.Content[0]
	return n.Kind == yamlv3.ScalarNode && n.Tag == "!!null" && n.Value == "" && n.Style == 0 && n.Anchor == ""
}

// badKeyLine returns the smallest line on which a mapping under n has a key
// written as an alias, or a scalar key written a second time; 0 when there is
// none. sigs.k8s.io/yaml resolves an alias key silently, so the file would
// read differently from how it looks. O(nodes).
func badKeyLine(n *yamlv3.Node) int {
	first := 0
	earliest := func(line int) {
		if line > 0 && (first == 0 || line < first) {
			first = line
		}
	}
	if n.Kind == yamlv3.MappingNode {
		seen := map[string]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			switch k := n.Content[i]; k.Kind {
			case yamlv3.AliasNode:
				earliest(k.Line)
			case yamlv3.ScalarNode:
				if seen[k.Value] {
					earliest(k.Line)
				}
				seen[k.Value] = true
			}
		}
	}
	for _, c := range n.Content {
		earliest(badKeyLine(c))
	}
	return first
}

// itemLines returns the line of each item of the sequence under key in the
// mapping m.
func itemLines(m *yamlv3.Node, key string) []int {
	var out []int
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k, ok := jsonKey(m.Content[i]); !ok || !strings.EqualFold(k, key) {
			continue
		}
		v := m.Content[i+1]
		if v.Kind == yamlv3.AliasNode {
			v = v.Alias
		}
		for _, item := range v.Content {
			out = append(out, item.Line)
		}
	}
	return out
}

// yamlErrorText matches the whole message of a YAML library error.
var yamlErrorText = regexp.MustCompile(`^yaml: line (\d+): (.*)$`)

// yamlParserProblems are the parser messages that name the line before the
// one where reading stopped; scanner messages name that line itself.
var yamlParserProblems = map[string]bool{
	"did not find expected <stream-start>":   true,
	"did not find expected <document start>": true,
	"did not find expected node content":     true,
	"did not find expected '-' indicator":    true,
	"did not find expected key":              true,
	"did not find expected ',' or ']'":       true,
	"did not find expected ',' or '}'":       true,
	"found undefined tag handle":             true,
	"found duplicate %YAML directive":        true,
	"found incompatible YAML document":       true,
	"found duplicate %TAG directive":         true,
}

// yamlErrorLine returns the line, counted from the start of lines, where
// the sigs.k8s.io/yaml parser stopped, or 0 when err names none. It is never
// past the last content line of lines.
func yamlErrorLine(err error, lines [][]byte) int {
	for e := err; e != nil; e = errors.Unwrap(e) {
		err = e
	}
	g := yamlErrorText.FindStringSubmatch(err.Error())
	if g == nil {
		return 0
	}
	n, convErr := strconv.Atoi(g[1])
	if convErr != nil {
		return 0
	}
	if yamlParserProblems[g[2]] {
		n++
	}
	if n > len(lines) {
		n = len(lines)
		for n > 0 && !isContentLine(lines[n-1]) {
			n--
		}
	}
	return n
}

// yamlLines cuts content into lines as both YAML parsers count them: "\r\n",
// a lone "\r", "\n", NEL, LS and PS each end a line. Every line keeps its
// break, so the lines joined are content again. O(len(content)).
func yamlLines(content []byte) [][]byte {
	var out [][]byte
	start := 0
	for i := 0; i < len(content); {
		if w := breakWidth(content[i:]); w > 0 {
			i += w
			out = append(out, content[start:i])
			start = i
			continue
		}
		i++
	}
	if start < len(content) {
		out = append(out, content[start:])
	}
	return out
}

// breakWidth returns the byte length of the line break b starts with, or 0.
func breakWidth(b []byte) int {
	switch {
	case len(b) == 0:
		return 0
	case b[0] == '\n':
		return 1
	case b[0] == '\r':
		if len(b) > 1 && b[1] == '\n' {
			return 2
		}
		return 1
	case bytes.HasPrefix(b, []byte("\u0085")):
		return 2
	case bytes.HasPrefix(b, []byte("\u2028")), bytes.HasPrefix(b, []byte("\u2029")):
		return 3
	}
	return 0
}

// firstContentLine returns the 1-based number of the first line that is not
// blank, a comment, a directive or a document marker ("---" or "...") with at
// most a comment after it; 0 when there is none. Empty documents hold no such
// line, so this is the first content line of the first non-empty document.
func firstContentLine(lines [][]byte) int {
	for i, l := range lines {
		if i == 0 {
			l = bytes.TrimPrefix(l, []byte("\ufeff"))
		}
		if isContentLine(l) {
			return i + 1
		}
	}
	return 0
}

// isContentLine reports whether the line l, break included, holds content.
func isContentLine(l []byte) bool {
	if bytes.HasPrefix(l, []byte("%")) {
		return false
	}
	if isMarker(l, "---") || isMarker(l, "...") {
		l = l[3:]
	}
	t := bytes.TrimLeft(l, " \t")
	return len(t) > 0 && t[0] != '#' && breakWidth(t) != len(t)
}

// blankBefore returns lines joined with each line before line n (1-based)
// replaced by a bare "\n": a parser skips them, documents they held included,
// and still counts lines from the file start.
func blankBefore(lines [][]byte, n int) []byte {
	n = min(max(n, 1), len(lines)+1)
	out := bytes.Repeat([]byte("\n"), n-1)
	for _, l := range lines[n-1:] {
		out = append(out, l...)
	}
	return out
}

// isMarker reports whether the line l starts with marker as a document
// marker: followed by the end of the line, a blank, a tab or a line break.
func isMarker(l []byte, marker string) bool {
	rest, ok := bytes.CutPrefix(l, []byte(marker))
	return ok && (len(rest) == 0 || rest[0] == ' ' || rest[0] == '\t' || breakWidth(rest) > 0)
}
