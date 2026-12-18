package render

import (
	"encoding/base64"
	"math"
	"regexp"
	"strconv"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
)

// keyCollisionLine returns the smallest line on which a mapping under n
// receives a JSON key it already holds, written or brought in by a "<<"
// merge; 0 when there is none. Keys are compared as sigs.k8s.io/yaml turns
// them into JSON keys (YAML 1.1: `on` and "true" are one key), where it would
// otherwise keep a random one of them. A merged key is reported on the line
// of its "<<" key. Names no key. Call it only on a document sigs.k8s.io/yaml
// converted, so merge expansion stays within its alias limit; the cost is
// O(nodes + keys brought in by merges), at most what that conversion expanded.
func keyCollisionLine(n *yamlv3.Node) int { return collisionLine(n, false) }

// randomKeyLine is keyCollisionLine for the keys the library would pick from
// at random: two keys that are different values to yaml.v2 (a bool and a
// string, 1 and "1") but one JSON key. A repeated key of one value, as `on`
// beside `yes`, or one overridden by a merge, is not reported: the library
// always keeps the same one. Helm's own files are checked by this rule.
func randomKeyLine(n *yamlv3.Node) int { return collisionLine(n, true) }

func collisionLine(n *yamlv3.Node, randomOnly bool) int {
	c := &keyCheck{open: map[*yamlv3.Node]bool{}, randomOnly: randomOnly}
	c.walk(n)
	return c.first
}

// mapKey is a mapping key as its JSON text and the value yaml.v2 reads it as.
type mapKey struct {
	json  string
	value any
}

type keyCheck struct {
	first      int
	randomOnly bool
	open       map[*yamlv3.Node]bool // mappings being expanded, against merge cycles
}

// walk checks every mapping under n. An alias is not followed: the text it
// points at is checked where its anchor stands.
func (c *keyCheck) walk(n *yamlv3.Node) {
	if n.Kind == yamlv3.MappingNode {
		c.keys(n)
	}
	for _, child := range n.Content {
		c.walk(child)
	}
}

// keys returns the distinct JSON keys mapping m receives, merges applied, and
// notes the lines where one arrives a second time.
func (c *keyCheck) keys(m *yamlv3.Node) []mapKey {
	if c.open[m] {
		return nil
	}
	c.open[m] = true
	defer delete(c.open, m)
	set := map[string]any{} // JSON key to the value that first held it
	var out []mapKey
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		var ks []mapKey
		if isMergeKey(k) {
			ks = c.merged(v)
		} else if rk := resolveKey(k); rk != nil {
			if s, ok := keyString(rk); ok {
				ks = []mapKey{{s, rk}}
			}
		}
		for _, key := range ks {
			if held, dup := set[key.json]; dup {
				if !c.randomOnly || held != key.value {
					c.note(k.Line)
				}
				continue
			}
			set[key.json] = key.value
			out = append(out, key)
		}
	}
	return out
}

// merged returns the keys a merge value brings in, as yaml.v2 reads it: a
// mapping, an alias to one, or a sequence of those. Keys of the elements of a
// sequence are not de-duplicated here, so two elements holding one key collide.
func (c *keyCheck) merged(v *yamlv3.Node) []mapKey {
	if v.Kind == yamlv3.SequenceNode {
		var out []mapKey
		for _, e := range v.Content {
			out = append(out, c.mergedMapping(e)...)
		}
		return out
	}
	return c.mergedMapping(v)
}

func (c *keyCheck) mergedMapping(v *yamlv3.Node) []mapKey {
	if v.Kind == yamlv3.AliasNode {
		v = v.Alias
	}
	if v == nil || v.Kind != yamlv3.MappingNode {
		return nil
	}
	return c.keys(v)
}

func (c *keyCheck) note(line int) {
	if line > 0 && (c.first == 0 || line < c.first) {
		c.first = line
	}
}

// isMergeKey reports whether k is the merge key "<<", plain or tagged !!merge.
func isMergeKey(k *yamlv3.Node) bool {
	return k.Kind == yamlv3.ScalarNode && k.Value == "<<" && k.Tag == "!!merge"
}

// jsonKey returns the JSON key sigs.k8s.io/yaml writes for the mapping key k,
// and false when it writes none (a key it refuses, which fails the conversion
// before this runs).
func jsonKey(k *yamlv3.Node) (string, bool) { return keyString(resolveKey(k)) }

// resolveKey returns the value go.yaml.in/yaml/v2 reads the mapping key k as,
// by its type rules; nil for a key that is not a scalar or a bad !!binary.
func resolveKey(k *yamlv3.Node) any {
	if k.Kind == yamlv3.AliasNode && k.Alias != nil {
		k = k.Alias
	}
	if k.Kind != yamlv3.ScalarNode {
		return nil
	}
	if k.Style&yamlv3.TaggedStyle != 0 {
		switch k.Tag {
		case "!!binary":
			b, err := base64.StdEncoding.DecodeString(k.Value)
			if err != nil {
				return nil
			}
			return string(b)
		case "!!bool", "!!int", "!!null":
			return resolvePlain(k.Value)
		case "!!float":
			v := resolvePlain(k.Value)
			if i, ok := v.(int64); ok {
				v = float64(i)
			}
			return v
		}
		return k.Value
	}
	if k.Style != 0 {
		return k.Value // quoted, literal or folded: always a string
	}
	return resolvePlain(k.Value)
}

// yaml11Words are the plain scalars yaml.v2 reads as a bool, null or float.
var yaml11Words = func() map[string]any {
	m := map[string]any{}
	set := func(v any, words ...string) {
		for _, w := range words {
			m[w] = v
		}
	}
	set(true, "y", "Y", "yes", "Yes", "YES", "true", "True", "TRUE", "on", "On", "ON")
	set(false, "n", "N", "no", "No", "NO", "false", "False", "FALSE", "off", "Off", "OFF")
	set(nil, "~", "null", "Null", "NULL")
	set(math.NaN(), ".nan", ".NaN", ".NAN")
	set(math.Inf(1), ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF")
	set(math.Inf(-1), "-.inf", "-.Inf", "-.INF")
	return m
}()

var yaml11Float = regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$`)

// resolvePlain returns the value yaml.v2 gives the untagged plain scalar s:
// nil, bool, int64, uint64, float64 or string. A timestamp keeps its text, as
// it does in a key.
func resolvePlain(s string) any {
	if s == "" {
		return nil
	}
	switch c := s[0]; {
	case strings.IndexByte("yYnNtTfFoO~", c) >= 0:
		if v, ok := yaml11Words[s]; ok {
			return v
		}
	case c == '.':
		if v, ok := yaml11Words[s]; ok {
			return v
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	case c == '+' || c == '-' || (c >= '0' && c <= '9'):
		if v, ok := yaml11Words[s]; ok {
			return v
		}
		if v, ok := resolveNumber(s); ok {
			return v
		}
	}
	return s
}

// resolveNumber follows the sign-or-digit branch of yaml.v2's resolve, after
// its timestamp step, which only ever returns the text.
func resolveNumber(s string) (any, bool) {
	p := strings.ReplaceAll(s, "_", "")
	if i, err := strconv.ParseInt(p, 0, 64); err == nil {
		return i, true
	}
	if u, err := strconv.ParseUint(p, 0, 64); err == nil {
		return u, true
	}
	if yaml11Float.MatchString(p) {
		if f, err := strconv.ParseFloat(p, 64); err == nil {
			return f, true
		}
	}
	if strings.HasPrefix(p, "0b") {
		if i, err := strconv.ParseInt(p[2:], 2, 64); err == nil {
			return i, true
		}
		if u, err := strconv.ParseUint(p[2:], 2, 64); err == nil {
			return u, true
		}
	} else if strings.HasPrefix(p, "-0b") {
		if i, err := strconv.ParseInt("-"+p[3:], 2, 64); err == nil {
			return i, true
		}
	}
	return nil, false
}

// keyString returns the JSON key sigs.k8s.io/yaml writes for a resolved key;
// false for the types it refuses.
func keyString(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case int64:
		return strconv.FormatInt(v, 10), true
	case bool:
		return strconv.FormatBool(v), true
	case float64:
		switch s := strconv.FormatFloat(v, 'g', -1, 32); s {
		case "+Inf":
			return ".inf", true
		case "-Inf":
			return "-.inf", true
		case "NaN":
			return ".nan", true
		default:
			return s, true
		}
	}
	return "", false
}
