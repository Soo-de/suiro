package cloudcollector

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// roleARN is the ARN of an IAM role: any partition, an optional path of
// printable ASCII and a name of IAM's characters.
var roleARN = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role(/[\x21-\x7e]+)*/[A-Za-z0-9_+=,.@-]{1,64}$`)

// errRolesShape carries no YAML error, which can quote an ARN.
var errRolesShape = errors.New("cloudcollector: the roles file is not one YAML map from environment to role ARN")

// ParseRoles reads the roles file, a flat YAML map from environment to the ARN
// of the role that reads it; an empty file is no roles. It errors on any other
// shape, a repeated environment or a value that is not a role ARN, naming the
// environment or the file and never a value.
func ParseRoles(data []byte) (map[string]string, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, rest yaml.Node
	switch err := dec.Decode(&doc); {
	case errors.Is(err, io.EOF):
		return map[string]string{}, nil
	case err != nil:
		return nil, errRolesShape
	}
	if err := dec.Decode(&rest); !errors.Is(err, io.EOF) {
		return nil, errRolesShape
	}
	root := doc.Content[0]
	if root.ShortTag() == "!!null" {
		return map[string]string{}, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, errRolesShape
	}
	roles := make(map[string]string, len(root.Content)/2)
	for i := 0; i < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		// An ARN written as a key is a value too, so it is not quoted back.
		if key.Kind != yaml.ScalarNode || key.Value == "" || strings.Contains(key.Value, ":") {
			return nil, errRolesShape
		}
		if _, dup := roles[key.Value]; dup {
			return nil, fmt.Errorf("cloudcollector: roles file: environment %q is listed twice", key.Value)
		}
		if value.ShortTag() != "!!str" || !roleARN.MatchString(value.Value) {
			return nil, fmt.Errorf("cloudcollector: roles file: environment %q: not an IAM role ARN", key.Value)
		}
		roles[key.Value] = value.Value
	}
	return roles, nil
}
