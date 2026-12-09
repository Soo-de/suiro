package inputs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

// maxYAMLBytes is the most a file may hold: a ConfigMap's data limit.
const maxYAMLBytes = 1 << 20

// decodeYAML decodes the one document of a platform file into v, by v's JSON
// tags. Values are read as Helm reads them (YAML 1.1). It errors on a file
// over maxYAMLBytes, on anything but exactly one non-empty document, on a
// duplicate key and on a field v does not have.
func decodeYAML(data []byte, v any) error {
	converted, err := documentJSON(data)
	if err != nil {
		return err
	}
	return decodeStrictJSON(converted, v)
}

// documentJSON converts the one document of a platform file to JSON. It
// errors as decodeYAML does, except on unknown fields.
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

// decodeStrictJSON decodes the one JSON value j into v, erroring on a field
// v does not have.
func decodeStrictJSON(j []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(j))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	var rest json.RawMessage
	if err := d.Decode(&rest); !errors.Is(err, io.EOF) {
		return errors.New("data follows the document")
	}
	return nil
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
