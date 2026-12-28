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
	return yaml.YAMLToJSONStrict(doc)
}

// decodeStrictJSON is decodeJSON that also errors on a field v does not have.
func decodeStrictJSON(j []byte, v any) error {
	return decodeJSON(j, v, json.RejectUnknownMembers(true))
}

// decodeJSON decodes the one JSON value j of a platform file into v, taking a
// field only in its exact spelling. An unknown field or a value v cannot hold
// is worded for the file's author, with no Go names.
func decodeJSON(j []byte, v any, opts ...json.Options) error {
	err := json.Unmarshal(j, v, opts...)
	var se *json.SemanticError
	if !errors.As(err, &se) {
		return err
	}
	if errors.Is(se.Err, json.ErrUnknownName) {
		unknown := fmt.Errorf("unknown field %q", se.JSONPointer.LastToken())
		if in := fieldPath(se.JSONPointer.Parent()); in != "" {
			return fmt.Errorf("%w in %s", unknown, in)
		}
		return unknown
	}
	var why error
	switch {
	// A number the field cannot hold, such as a port above 65535.
	case se.JSONKind == '0' && len(se.JSONValue) > 0:
		why = fmt.Errorf("the number %s is not allowed here", se.JSONValue)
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
			return nil, err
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
