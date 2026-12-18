package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// manifest is one YAML document with where it came from: start is its
// first line in file, line its first line that is neither blank nor a
// comment (the object's line).
type manifest struct {
	file  string
	start int
	line  int
	text  string
}

var kindPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)

// head is the part of a manifest every object needs.
type head struct {
	APIVersion, Kind, Name, Namespace string
}

// readHead reads the head by its exact field names, as Kubernetes does; a
// field that is missing, null or differently cased is empty. It fails when
// one of the four holds a value that is not a string, as Kubernetes rejects
// such an object whatever its scope.
func readHead(raw []byte) (head, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return head{}, false
	}
	valid := true
	str := func(m map[string]any, k string) string {
		switch v := m[k].(type) {
		case nil:
			return ""
		case string:
			return v
		default:
			valid = false
			return ""
		}
	}
	md, _ := obj["metadata"].(map[string]any)
	h := head{
		APIVersion: str(obj, "apiVersion"),
		Kind:       str(obj, "kind"),
		Name:       str(md, "name"),
		Namespace:  str(md, "namespace"),
	}
	return h, valid
}

// destination is the namespace of objects that name none.
func destination(req rpc.RenderRequest) string {
	if req.Namespace == "" {
		return "default"
	}
	return req.Namespace
}

// assemble turns ms into reduced objects in order, with namespace defaulting
// and mismatch warnings. The first content problem ends it.
func assemble(req rpc.RenderRequest, ms []manifest) ([]model.Object, []model.Problem, *failure) {
	destination := destination(req)
	objects := []model.Object{}
	var warnings []model.Problem
	seen := map[model.ObjectKey]struct{}{}
	for _, m := range ms {
		raw, f := m.toJSON()
		if f != nil {
			return nil, nil, f
		}
		if string(raw) == "null" {
			continue
		}
		if f := m.keyCollision(keyCollisionLine); f != nil {
			return nil, nil, f
		}
		if len(raw) == 0 || raw[0] != '{' {
			return nil, nil, fail(model.ReasonRenderFailed, msgNotObject, m.file, m.line)
		}
		h, ok := readHead(raw)
		if !ok || !validHead(h) {
			return nil, nil, fail(model.ReasonRenderFailed, msgInvalidHead, m.file, m.line)
		}
		kind := kindOf(h.APIVersion, h.Kind)
		ns := h.Namespace
		switch {
		case isClusterScoped(kind):
			ns = ""
		case ns == "":
			ns = destination
			var err error
			if raw, err = withNamespace(raw, ns); err != nil {
				return nil, nil, fail(model.ReasonRenderFailed, msgInvalidHead, m.file, m.line)
			}
		}
		key := model.NewObjectKey(kind, ns, h.Name)
		origin := model.Origin{Source: req.Source, File: m.file, Line: m.line}
		if ns != "" && ns != destination {
			warnings = append(warnings, model.Problem{
				Reason:  model.ReasonNamespaceMismatch,
				Subject: string(key),
				Message: message(msgNamespaceOther, m.file, m.line),
				Origin:  &origin,
			})
		}
		body, err := model.ReduceBody(kind, raw)
		if errors.Is(err, model.ErrNumberTooLarge) {
			return nil, nil, fail(model.ReasonNumberTooLarge, msgNumberTooLarge, m.file, m.line)
		}
		if err != nil {
			return nil, nil, fail(model.ReasonRenderFailed, msgRendererFailed, m.file, m.line)
		}
		if _, dup := seen[key]; dup {
			return nil, nil, fail(model.ReasonRenderFailed, msgDuplicateKey, m.file, m.line)
		}
		seen[key] = struct{}{}
		objects = append(objects, model.Object{Kind: kind, Key: key, Origin: origin, Body: body})
	}
	return objects, warnings, nil
}

// toJSON is convert, and also fails on content after a "..." line.
func (m manifest) toJSON() ([]byte, *failure) {
	raw, f := m.convert()
	if f == nil {
		f = m.contentAfterEnd()
	}
	if f != nil {
		return nil, f
	}
	return raw, nil
}

// convert converts the first document of m as kubectl and Helm read it. A
// failure names the line where the YAML parser stopped, or the object line
// when it names none.
func (m manifest) convert() ([]byte, *failure) {
	raw, err := yaml.YAMLToJSON([]byte(m.text))
	if err != nil {
		return nil, fail(model.ReasonRenderFailed, msgInvalidYAML, m.file, m.fileLine(yamlErrorLine(err, yamlLines([]byte(m.text)))))
	}
	return raw, nil
}

// contentAfterEnd fails when m holds content after a "..." line: the YAML
// readers stop there and would drop it silently.
func (m manifest) contentAfterEnd() *failure {
	lines := yamlLines([]byte(m.text))
	end := slices.IndexFunc(lines, func(l []byte) bool { return isMarker(l, "...") })
	if end < 0 {
		return nil
	}
	if n := firstContentLine(lines[end:]); n > 0 {
		return fail(model.ReasonRenderFailed, msgAfterDocumentEnd, m.file, m.fileLine(end+n))
	}
	return nil
}

// refusedLine returns the file line of the first document of content that
// toJSON refuses, or 0 when there is none. It places an error that only
// go.yaml.in/yaml/v3 reports, which names where a construct began.
func refusedLine(content []byte) int {
	for _, m := range splitDocuments("", string(content)) {
		if _, f := m.toJSON(); f != nil {
			return f.line
		}
	}
	return 0
}

// fileLine maps line n of the document text to a file line; without one
// (n <= 0) it is the object line.
func (m manifest) fileLine(n int) int {
	if n > 0 {
		return m.start + n - 1
	}
	return m.line
}

// keyCollision fails, by the rule line applies, when two keys of one mapping in the first document read
// as the same JSON key. It runs after sigs.k8s.io/yaml converted that
// document, which bounded its merge expansion.
func (m manifest) keyCollision(line func(*yamlv3.Node) int) *failure {
	var node yamlv3.Node
	switch err := yamlv3.NewDecoder(strings.NewReader(m.text)).Decode(&node); {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return fail(model.ReasonRenderFailed, msgInvalidYAML, m.file, m.line)
	}
	if l := line(&node); l > 0 {
		return fail(model.ReasonRenderFailed, msgDuplicateMappingKey, m.file, m.fileLine(l))
	}
	return nil
}

func validHead(h head) bool {
	group, version, hasGroup := strings.Cut(h.APIVersion, "/")
	switch {
	case h.APIVersion == "", strings.Contains(version, "/"):
		return false
	case hasGroup && (group == "" || version == ""):
		return false
	}
	return kindPattern.MatchString(h.Kind) && h.Name != "" &&
		isKeyPart(group) && isKeyPart(h.Name) && isKeyPart(h.Namespace)
}

// isKeyPart reports whether s can be part of an object key: no "/", no
// control or space character, and no U+FFFD, which is what the JSON
// conversion leaves of invalid UTF-8.
func isKeyPart(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool {
		return r == '/' || r == utf8.RuneError || unicode.IsControl(r) || unicode.IsSpace(r)
	})
}

// kindOf returns "k8s:<group or core>/<Kind>".
func kindOf(apiVersion, kind string) model.ObjectKind {
	group := "core"
	if g, _, ok := strings.Cut(apiVersion, "/"); ok {
		group = g
	}
	return model.ObjectKind("k8s:" + group + "/" + kind)
}

// withNamespace sets metadata.namespace in raw, keeping numbers as written.
func withNamespace(raw []byte, ns string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	md, ok := obj["metadata"].(map[string]any)
	if !ok {
		md = map[string]any{}
		obj["metadata"] = md
	}
	md["namespace"] = ns
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
