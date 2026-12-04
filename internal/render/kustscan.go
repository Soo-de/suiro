package render

import (
	"path"
	"regexp"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"

	"github.com/Soo-de/suiro/internal/model"
)

var (
	// remoteScheme matches "scheme://" at the start of an entry.
	remoteScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	// remoteSCP matches the "user@host" start of an scp-like git address.
	remoteSCP = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]*@`)
)

// isRemoteEntry reports whether a resources, bases or components entry
// names something Kustomize would fetch over the network.
func isRemoteEntry(entry string) bool {
	if len(entry) >= 5 && strings.EqualFold(entry[:5], "git::") {
		entry = entry[5:]
	}
	lower := strings.ToLower(entry)
	return remoteScheme.MatchString(entry) || remoteSCP.MatchString(entry) ||
		strings.HasPrefix(lower, "github.com/") || strings.HasPrefix(lower, "github.com:")
}

// scanKustomizations refuses what a kustomization may not reach: remote
// resources, Helm inflation, plugins and functions. It runs before the build,
// depth-first from the top kustomization file over every kustomization it
// reaches, and returns the first finding in file order. O(files read).
func scanKustomizations(t *tree, top string) *failure {
	s := &kustScan{t: t, visited: map[string]bool{path.Dir(top): true}}
	return s.scan(top, false)
}

type kustScan struct {
	t       *tree
	visited map[string]bool // kustomization directories already scanned
}

// scan checks the kustomization file. With remoteOnly set (a directory used
// as a generator or transformer), only remote references count.
func (s *kustScan) scan(file string, remoteOnly bool) *failure {
	f := s.t.files[file]
	if f.Truncated {
		return fail(model.ReasonRenderLimit, msgFileTruncated, file, 0)
	}
	docs, err := yamlv3Documents(f.Content)
	if err != nil {
		return fail(model.ReasonRenderFailed, msgInvalidYAML, file, yamlv3LineOrNone(err))
	}
	if len(docs) == 0 || len(docs[0].Content) != 1 || docs[0].Content[0].Kind != yamlv3.MappingNode {
		return nil
	}
	m := docs[0].Content[0]
	dir := path.Dir(file)
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, val := m.Content[i], m.Content[i+1]
		switch key.Value {
		case "resources", "bases", "components":
			if fl := s.scanEntries(file, dir, val); fl != nil {
				return fl
			}
		case "helmCharts", "helmGlobals", "helmChartInflationGenerator":
			if !remoteOnly {
				return fail(model.ReasonRemoteResource, msgKustomizeHelm, file, key.Line)
			}
		case "generators", "transformers", "validators":
			if remoteOnly {
				continue
			}
			if fl := s.scanConfigs(file, dir, val); fl != nil {
				return fl
			}
		}
	}
	return nil
}

// scanEntries checks the entries of a resources, bases or components list
// and recurses into the local ones that name a kustomization directory.
func (s *kustScan) scanEntries(file, dir string, list *yamlv3.Node) *failure {
	if list.Kind != yamlv3.SequenceNode {
		return nil
	}
	for _, item := range list.Content {
		if item.Kind != yamlv3.ScalarNode {
			continue
		}
		if isRemoteEntry(item.Value) {
			return fail(model.ReasonRemoteResource, msgRemoteResource, file, item.Line)
		}
		if fl := s.enterDir(path.Join(dir, item.Value), false); fl != nil {
			return fl
		}
	}
	return nil
}

// enterDir scans the kustomization in d, if there is one and it is new.
func (s *kustScan) enterDir(d string, remoteOnly bool) *failure {
	if s.visited[d] {
		return nil
	}
	top, f := topKustomization(s.t, d)
	if f != nil {
		return nil
	}
	s.visited[d] = true
	return s.scan(top, remoteOnly)
}

// scanConfigs checks the entries of a generators, transformers or validators
// list: inline documents, local files and kustomization directories.
func (s *kustScan) scanConfigs(file, dir string, list *yamlv3.Node) *failure {
	if list.Kind != yamlv3.SequenceNode {
		return nil
	}
	for _, item := range list.Content {
		if item.Kind != yamlv3.ScalarNode {
			continue
		}
		if strings.Contains(item.Value, "\n") {
			if fl := scanConfigDocs(file, []byte(item.Value), item.Line, true); fl != nil {
				return fl
			}
			continue
		}
		p := path.Join(dir, item.Value)
		if cf, ok := s.t.files[p]; ok {
			// A truncated file is reported by the build when it reads it.
			if !cf.Truncated {
				if fl := scanConfigDocs(p, cf.Content, 0, false); fl != nil {
					return fl
				}
			}
			continue
		}
		if fl := s.enterDir(p, true); fl != nil {
			return fl
		}
	}
	return nil
}

// scanConfigDocs checks each YAML document of a generator, transformer or
// validator config. An inline config reports line (its entry's line), a file
// reports each document's first line. Unparsable content is left to the build.
func scanConfigDocs(file string, content []byte, line int, inline bool) *failure {
	docs, err := yamlv3Documents(content)
	if err != nil {
		return nil
	}
	for _, d := range docs {
		if isEmptyDocument(d) || d.Content[0].Kind != yamlv3.MappingNode {
			continue
		}
		m := d.Content[0]
		kind := configFinding(m)
		if kind == "" {
			continue
		}
		if !inline {
			line = m.Line
		}
		return fail(model.ReasonRemoteResource, kind, file, line)
	}
	return nil
}

// configFinding returns the refusal message for a config mapping, or "".
func configFinding(m *yamlv3.Node) string {
	if hasFunctionAnnotation(m) {
		return msgKustomizeFunc
	}
	if v := mapValue(m, "apiVersion"); v != nil && v.Value != "builtin" {
		return msgKustomizePlugin
	}
	if v := mapValue(m, "kind"); v != nil && v.Value == "HelmChartInflationGenerator" {
		return msgKustomizeHelm
	}
	return ""
}

// hasFunctionAnnotation reports whether metadata.annotations of m carries a
// config function annotation.
func hasFunctionAnnotation(m *yamlv3.Node) bool {
	meta := mapValue(m, "metadata")
	if meta == nil {
		return false
	}
	ann := mapValue(meta, "annotations")
	if ann == nil {
		return false
	}
	return mapValue(ann, "config.kubernetes.io/function") != nil || mapValue(ann, "config.k8s.io/function") != nil
}

// mapValue returns the value of key in the mapping m, or nil.
func mapValue(m *yamlv3.Node, key string) *yamlv3.Node {
	if m.Kind != yamlv3.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}
