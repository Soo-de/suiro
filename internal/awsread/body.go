package awsread

import (
	"bytes"
	jsonv1 "encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// Reduce returns the Body a Reader publishes for v, one item of an SDK answer
// (an ec2 types.Vpc, not the output that lists it), for a source that keeps no
// extra tags: unset fields are absent, only what model.ReduceBody keeps
// remains, and every list outside ConfigurationValues is sorted. It errors
// with model.ErrNumberTooLarge, or without the underlying cause.
func Reduce(kind model.ObjectKind, v any) (jsonv1.RawMessage, error) {
	return reduce(kind, v, nil)
}

// reduce is Reduce for a source that also keeps the tags tagKeys holds.
func reduce(kind model.ObjectKind, v any, tagKeys []string) (jsonv1.RawMessage, error) {
	body, err := encodeBody(kind, v, tagKeys)
	switch {
	case errors.Is(err, model.ErrNumberTooLarge):
		return nil, model.ErrNumberTooLarge
	case err != nil:
		return nil, fmt.Errorf("awsread: a %s could not be reduced", kind)
	}
	return body, nil
}

func encodeBody(kind model.ObjectKind, v any, tagKeys []string) (jsonv1.RawMessage, error) {
	// An unset SDK field is a zero value: omitting it keeps "not answered"
	// apart from false, 0, "" and the empty list.
	raw, err := jsonv2.Marshal(v, jsonv1.DefaultOptionsV1(), jsonv2.OmitZeroStructFields(true))
	if err != nil {
		return nil, err
	}
	reduced, err := model.ReduceBody(kind, raw, tagKeys...)
	if err != nil {
		return nil, err
	}
	dec := jsonv1.NewDecoder(bytes.NewReader(reduced))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, err
	}
	if err := sortLists(tree); err != nil {
		return nil, err
	}
	return encodeJSON(tree)
}

// sortLists sorts every list under v by the JSON text of its elements: AWS
// answers sets in no fixed order. ConfigurationValues is left as written,
// since it is a user's document and not an AWS set.
func sortLists(v any) error {
	switch v := v.(type) {
	case map[string]any:
		for name, field := range v {
			if name == "ConfigurationValues" {
				continue
			}
			if err := sortLists(field); err != nil {
				return err
			}
		}
	case []any:
		type element struct {
			text  string
			value any
		}
		elements := make([]element, len(v))
		for i, value := range v {
			// Inner lists first, so the text does not depend on their order.
			if err := sortLists(value); err != nil {
				return err
			}
			text, err := encodeJSON(value)
			if err != nil {
				return err
			}
			elements[i] = element{string(text), value}
		}
		slices.SortFunc(elements, func(a, b element) int { return strings.Compare(a.text, b.text) })
		for i, e := range elements {
			v[i] = e.value
		}
	}
	return nil
}

func encodeJSON(v any) (jsonv1.RawMessage, error) {
	var buf bytes.Buffer
	enc := jsonv1.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
