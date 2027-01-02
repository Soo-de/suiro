package inputs

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

// maxYAMLBytes is the most a file may hold: a ConfigMap's data limit.
const maxYAMLBytes = 1 << 20

// documentJSON converts the one document of a platform file to JSON. Values
// are read as Helm reads them (YAML 1.1). It errors on a file over
// maxYAMLBytes, on anything but exactly one non-empty document and on a
// duplicate key.
func documentJSON(data []byte) ([]byte, error) {
	if len(data) > maxYAMLBytes {
		return nil, fmt.Errorf("the file is over %d bytes", maxYAMLBytes)
	}
	doc, err := onlyDocument(data)
	if err != nil {
		return nil, err
	}
	j, err := yaml.YAMLToJSONStrict(doc)
	if err != nil {
		// The converter counts lines from the start of doc, a suffix of data.
		return nil, yamlProblem(err, bytes.Count(data[:len(data)-len(doc)], []byte("\n")))
	}
	return j, nil
}

var yamlMessage = regexp.MustCompile(`^yaml: (?:unmarshal errors:\n\s*)?(?:line (\d+): )?(.*)`)

// yamlKinds words the library messages that quote the file, by their prefix.
var yamlKinds = []struct{ prefix, text string }{
	{"unknown anchor ", `a value that starts with "*" names an anchor the file does not have; quote it`},
	{"anchor ", "an anchor contains itself"},
	{"key ", "a mapping has the same key twice"},
	{"cannot decode ", "a value does not fit its YAML tag"},
	{"invalid map key", `a mapping or list stands where a key belongs; quote a value that starts with "{"`},
	{"document contains excessive aliasing", "the file uses too many aliases"},
	{"map merge requires", "a merge key (<<) does not name a mapping"},
	{"!!binary value", "a !!binary value is not base64"},
}

// yamlPhrases are the syntax messages that hold nothing of the file, and so
// are repeated as they are.
var yamlPhrases = []string{
	"mapping values are not allowed in this context",
	"mapping keys are not allowed in this context",
	"block sequence entries are not allowed in this context",
	"did not find expected key",
	"did not find expected '-' indicator",
	"did not find expected ',' or ']'",
	"did not find expected ',' or '}'",
	"could not find expected ':'",
	"did not find expected node content",
	"found character that cannot start any token",
	"found a tab character that violates indentation",
	"found a tab character where an indentation space is expected",
	"found unexpected end of stream",
	"found unknown escape character",
	"control characters are not allowed",
}

// yamlProblem words a YAML library error without passing any of its text
// through but the phrases above: a message can quote a secret. skipped is the
// number of lines of the file ahead of what the library read.
func yamlProblem(err error, skipped int) error {
	text := "the YAML is not valid"
	m := yamlMessage.FindStringSubmatch(err.Error())
	if m == nil {
		return errors.New(text)
	}
	if slices.Contains(yamlPhrases, m[2]) {
		text = m[2]
	}
	for _, k := range yamlKinds {
		if strings.HasPrefix(m[2], k.prefix) {
			text = k.text
			break
		}
	}
	if line, err := strconv.Atoi(m[1]); err == nil {
		text = fmt.Sprintf("line %d: %s", line+skipped, text)
	}
	return errors.New(text)
}

// shownName is a field name safe to repeat: a value can end up as a key.
var shownName = regexp.MustCompile(`^[A-Za-z_-]{1,40}$`)

// decodeStrictJSON is decodeJSON that also errors on a field v does not have.
func decodeStrictJSON(j []byte, v any) error {
	return decodeJSON(j, v, json.RejectUnknownMembers(true))
}

// decodeJSON decodes the one JSON value j of a platform file into v, taking a
// field only in its exact spelling. An unknown field or a value v cannot hold
// is worded for the file's author, with no Go names.
func decodeJSON(j []byte, v any, opts ...json.Options) error {
	err := json.Unmarshal(j, v, opts...)
	if err == nil {
		return nil
	}
	var se *json.SemanticError
	if !errors.As(err, &se) {
		return errors.New("the value cannot be read")
	}
	if errors.Is(se.Err, json.ErrUnknownName) {
		unknown := errors.New("unknown field (name not shown, it may be a value)")
		if name := se.JSONPointer.LastToken(); shownName.MatchString(name) {
			unknown = fmt.Errorf("unknown field %q", name)
		}
		if in := fieldPath(se.JSONPointer.Parent()); in != "" {
			return fmt.Errorf("%w in %s", unknown, in)
		}
		return unknown
	}
	var why error
	switch {
	// A number the field cannot hold, such as a port above 65535.
	case se.JSONKind == '0' && len(se.JSONValue) > 0:
		why = errors.New("this number is not allowed here")
	case se.JSONKind == '"' && se.GoType == reflect.TypeFor[netip.Prefix]():
		// The error names only where the value starts, and j parsed up to it.
		value, _ := jsontext.NewDecoder(bytes.NewReader(j[se.ByteOffset:])).ReadValue()
		why = fmt.Errorf("%s is not a CIDR, such as 10.0.0.0/16", value)
	default:
		why = fmt.Errorf("%s is not allowed here", kindName(se.JSONKind))
	}
	if field := fieldPath(se.JSONPointer); field != "" {
		return fmt.Errorf("%s: %w", field, why)
	}
	return why
}

// fieldPath writes p as the other messages name a field, such as
// helm.valueFiles[0].
func fieldPath(p jsontext.Pointer) string {
	var b strings.Builder
	for token := range p.Tokens() {
		if _, err := strconv.Atoi(token); err == nil {
			fmt.Fprintf(&b, "[%s]", token)
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(token)
	}
	return b.String()
}

// kindName names a kind of value in YAML's terms.
func kindName(k jsontext.Kind) string {
	switch k {
	case '{':
		return "a mapping"
	case '[':
		return "a list"
	case '"':
		return "a string"
	case '0':
		return "a number"
	case 't', 'f':
		return "a boolean"
	default:
		return "this value"
	}
}

// onlyDocument returns data from the start of its one non-empty document on,
// since the converter reads the first document of what it is given.
func onlyDocument(data []byte) ([]byte, error) {
	d := yamlv3.NewDecoder(bytes.NewReader(data))
	line, found := 0, 0
	for {
		var n yamlv3.Node
		if err := d.Decode(&n); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, yamlProblem(err, 0)
		}
		if len(n.Content) == 0 || n.Content[0].ShortTag() == "!!null" {
			continue
		}
		if found++; found > 1 {
			return nil, errors.New("the file holds more than one document")
		}
		line = n.Content[0].Line
	}
	if found == 0 {
		return nil, errors.New("the file holds no document")
	}
	return fromMarker(data, line), nil
}

// fromMarker cuts data before the last "---" line at or above line, dropping
// the empty documents ahead of the one that starts there.
func fromMarker(data []byte, line int) []byte {
	start, offset := 0, 0
	for i := 1; i <= line && offset < len(data); i++ {
		rest := data[offset:]
		if bytes.HasPrefix(rest, []byte("---")) && (len(rest) == 3 || bytes.IndexByte([]byte(" \t\r\n"), rest[3]) >= 0) {
			start = offset
		}
		next := bytes.IndexByte(rest, '\n')
		if next < 0 {
			break
		}
		offset += next + 1
	}
	return data[start:]
}
