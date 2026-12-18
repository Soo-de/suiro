package render

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// expectationsDoc is a parsed expectations file: its top-level mapping as a
// node tree, for lines, and its values as YAML 1.1 reads them.
type expectationsDoc struct {
	root    *yamlv3.Node
	values  map[string]json.RawMessage
	entries []json.RawMessage
}

// entry is one entry of a valid file with its name and line.
type entry struct {
	name string
	line int
	raw  json.RawMessage
}

// expectations reads the expectations file at the top of dir and returns one
// object per entry, in file order. An invalid file gives no objects and one
// warning; an absent one gives neither. A non-nil failure ends the job.
func expectations(req rpc.RenderRequest, t *tree, dir string, limit int) ([]model.Object, []model.Problem, *failure) {
	path := model.ExpectationsFileName
	if dir != "" {
		path = dir + "/" + path
	}
	file, ok := t.files[path]
	if !ok {
		return nil, nil, nil
	}
	if file.Truncated {
		return nil, nil, fail(model.ReasonRenderLimit, msgFileTruncated, path, 0)
	}
	entries, invalid := validExpectations(path, file.Content, limit)
	if invalid != nil {
		warning := invalid.problem(req.Source)
		warning.Subject = path
		return nil, []model.Problem{warning}, nil
	}
	objects, f := expectationObjects(req.Source, path, entries)
	return objects, nil, f
}

// validExpectations checks content as a whole: parse, header, count, then
// entry names. The first failure is returned.
func validExpectations(path string, content []byte, limit int) ([]entry, *failure) {
	invalid := func(kind string, line int) *failure {
		return fail(model.ReasonExpectationsInvalid, kind, path, line)
	}
	doc, line, ok := parseExpectations(content)
	if !ok {
		return nil, invalid(msgExpectationsParse, line)
	}
	if !isString(doc.values["apiVersion"], model.FileAPIVersion) || !isString(doc.values["kind"], model.ExpectationsFileKind) {
		return nil, invalid(msgExpectationsHeader, 0)
	}
	lines := itemLines(doc.root, "expectations")
	if len(lines) != len(doc.entries) {
		return nil, invalid(msgExpectationsParse, 0)
	}
	if len(doc.entries) > limit {
		return nil, invalid(msgExpectationsLimit, lines[limit])
	}
	out := make([]entry, 0, len(doc.entries))
	seen := map[string]bool{}
	for i, raw := range doc.entries {
		// A map, unlike a struct, matches "name" by its exact spelling.
		var fields map[string]json.RawMessage
		var name string
		if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields["name"], &name) != nil || name == "" {
			return nil, invalid(msgExpectationsNoName, lines[i])
		}
		if seen[name] {
			return nil, invalid(msgExpectationsDuplicate, lines[i])
		}
		seen[name] = true
		out = append(out, entry{name: name, line: lines[i], raw: raw})
	}
	return out, nil
}

// parseExpectations reads content as exactly one non-empty document holding a
// mapping of the known keys. When it is not, ok is false and line is where,
// or 0. Lines count from the file start.
func parseExpectations(content []byte) (doc expectationsDoc, line int, ok bool) {
	lines := yamlLines(content)
	// This converts the first document only, and bounds alias expansion.
	raw, err := yaml.YAMLToJSON(content)
	// Null with content further down: empty documents came first, so convert
	// the real one, letting sigs.k8s.io/yaml report its syntax errors too.
	if first := firstContentLine(lines); err == nil && string(raw) == "null" && first > 1 {
		raw, err = yaml.YAMLToJSON(blankBefore(lines, first))
	}
	if err != nil {
		return doc, cmp.Or(yamlErrorLine(err, lines), firstContentLine(lines)), false
	}
	all, err := yamlv3Documents(content)
	if err != nil {
		return doc, refusedLine(content), false
	}
	index := slices.IndexFunc(all, func(d *yamlv3.Node) bool { return !isEmptyDocument(d) })
	bad := 0
	for _, d := range all {
		if l := badKeyLine(d); l > 0 && (bad == 0 || l < bad) {
			bad = l
		}
	}
	// Only the converted document: that conversion bounded its merges.
	if index >= 0 {
		if l := keyCollisionLine(all[index]); l > 0 && (bad == 0 || l < bad) {
			bad = l
		}
	}
	if bad > 0 {
		return doc, bad, false
	}
	if index < 0 {
		return doc, 0, false
	}
	for _, d := range all[index+1:] {
		if !isEmptyDocument(d) {
			return doc, d.Content[0].Line, false
		}
	}
	if all[index].Content[0].Kind != yamlv3.MappingNode {
		return doc, 0, false
	}
	doc.root = all[index].Content[0]
	for i := 0; i < len(doc.root.Content); i += 2 {
		k := doc.root.Content[i]
		if k.Kind != yamlv3.ScalarNode || (k.Value != "apiVersion" && k.Value != "kind" && k.Value != "expectations") {
			return doc, k.Line, false
		}
	}
	if json.Unmarshal(raw, &doc.values) != nil {
		return doc, 0, false
	}
	if list, present := doc.values["expectations"]; present && json.Unmarshal(list, &doc.entries) != nil {
		return doc, 0, false
	}
	return doc, 0, true
}

// isString reports whether raw is the JSON string want.
func isString(raw json.RawMessage, want string) bool {
	var s string
	return json.Unmarshal(raw, &s) == nil && s == want
}

// expectationObjects reduces the entries of a valid file into objects.
func expectationObjects(source model.SourceID, path string, entries []entry) ([]model.Object, *failure) {
	objects := make([]model.Object, 0, len(entries))
	for _, e := range entries {
		body, err := model.ReduceBody(model.KindExpectation, e.raw)
		if errors.Is(err, model.ErrNumberTooLarge) {
			return nil, fail(model.ReasonNumberTooLarge, msgNumberTooLarge, path, e.line)
		}
		if err != nil {
			return nil, fail(model.ReasonRenderFailed, msgRendererFailed, path, e.line)
		}
		objects = append(objects, model.Object{
			Kind:   model.KindExpectation,
			Key:    model.NewObjectKey(model.KindExpectation, "", string(source)+"#"+e.name),
			Origin: model.Origin{Source: source, File: path, Line: e.line},
			Body:   body,
		})
	}
	return objects, nil
}
