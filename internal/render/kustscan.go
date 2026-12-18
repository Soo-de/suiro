package render

import (
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/kustomize/api/provider"
	"sigs.k8s.io/kustomize/api/resmap"
	"sigs.k8s.io/kustomize/api/resource"
	"sigs.k8s.io/kustomize/api/types"

	"github.com/Soo-de/suiro/internal/model"
)

var (
	// remoteScheme matches "scheme://" at the start of an entry.
	remoteScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	// remoteSCP matches the "user@host" start of an scp-like git address.
	remoteSCP = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]*@`)
)

// isRemoteEntry reports whether a path entry of a kustomization names
// something Kustomize would fetch: by the textual rule, or because the
// library's loader would clone it as a repository or fetch it as a file.
func isRemoteEntry(entry string) bool {
	rest := entry
	if len(rest) >= 5 && strings.EqualFold(rest[:5], "git::") {
		rest = rest[5:]
	}
	lower := strings.ToLower(rest)
	if remoteScheme.MatchString(rest) || remoteSCP.MatchString(rest) ||
		strings.HasPrefix(lower, "github.com/") || strings.HasPrefix(lower, "github.com:") {
		return true
	}
	// Origin.Append fills Repo exactly when the loader's repository parse
	// (git.NewRepoSpecFromURL) accepts the entry.
	if (&resource.Origin{}).Append(entry).Repo != "" {
		return true
	}
	// The loader fetches http and https URLs as files (loader.IsRemoteFile).
	u, err := url.Parse(entry)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https")
}

// scanKustomizations refuses what a kustomization may not reach: remote
// resources, Helm inflation, plugins and functions. It runs before the build,
// depth-first from the top kustomization file over every kustomization it
// reaches, reads each as the library does and returns the first finding in
// file order. Paths resolve as the build resolves them in the file system
// that holds the tree under root. O(files read).
//
// The scan reads a superset of what the build reads: it applies none of the
// library's own refusals (load restrictions, the equal-or-higher chain check,
// ambiguous segments). A path the library refuses fails the build anyway,
// while skipping it could hide a subtree the build reaches another way.
func scanKustomizations(t *tree, root, top string) *failure {
	s := &kustScan{
		t:       t,
		root:    root,
		visited: map[string]bool{},
		checked: map[string]bool{},
		rmf:     resmap.NewFactory(provider.NewDepProvider().GetResourceFactory()),
	}
	topDir := path.Join(root, path.Dir(top))
	s.visited[topDir] = true
	return s.scan(top, topDir, false)
}

type kustScan struct {
	t    *tree
	root string // the tree's directory in the build's file system
	// visited holds each kustomization directory scanned: true for a full
	// scan, false for a scan of remote references only.
	visited map[string]bool
	// checked holds each resource file already searched for content after a
	// document end.
	checked map[string]bool
	rmf     *resmap.Factory // reads config documents as the build does
}

// field is a kustomization field the scan checks, with the line its key
// stands on, so fields are checked in file order.
type field struct {
	line  int
	check func() *failure
}

// scan checks the kustomization file in directory dir. With remoteOnly set (a
// directory reached through a generator, transformer or validator entry),
// only remote references count, here and below.
func (s *kustScan) scan(file, dir string, remoteOnly bool) *failure {
	f := s.t.files[file]
	if f.Truncated {
		return fail(model.ReasonRenderLimit, msgFileTruncated, file, 0)
	}
	docs, err := yamlv3Documents(f.Content)
	if err != nil {
		return fail(model.ReasonRenderFailed, msgInvalidYAML, file, refusedLine(f.Content))
	}
	// Field values come from the library's own decoding; a file it rejects
	// is left to the build.
	var k types.Kustomization
	if err := k.Unmarshal(f.Content); err != nil {
		return nil
	}
	ln := indexLines(docs)
	entries := func(list []string, dirsOnly bool) func() *failure {
		return func() *failure { return s.scanEntries(file, dir, list, ln, remoteOnly, dirsOnly) }
	}
	configs := func(list []string) func() *failure {
		return func() *failure { return s.scanConfigs(file, dir, list, ln, remoteOnly) }
	}
	fields := []field{
		{ln.key("resources"), entries(k.Resources, false)},
		{ln.key("bases"), entries(k.Bases, false)}, //nolint:staticcheck // the build still loads deprecated bases
		{ln.key("components"), entries(k.Components, true)},
		{ln.key("generators"), configs(k.Generators)},
		{ln.key("transformers"), configs(k.Transformers)},
		{ln.key("validators"), configs(k.Validators)},
	}
	if !remoteOnly {
		helm := func(name string, set bool) field {
			line := ln.key(name)
			return field{line, func() *failure {
				if set {
					return fail(model.ReasonRemoteResource, msgKustomizeHelm, file, line)
				}
				return nil
			}}
		}
		fields = append(fields,
			helm("helmCharts", k.HelmCharts != nil),
			helm("helmGlobals", k.HelmGlobals != nil),
			helm("helmChartInflationGenerator", k.HelmChartInflationGenerator != nil))
	}
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].line < fields[j].line })
	for _, fd := range fields {
		if fl := fd.check(); fl != nil {
			return fl
		}
	}
	return nil
}

// scanEntries checks the entries of a resources, bases or components list
// and recurses into the local ones that name a kustomization directory. A
// resources or bases entry naming a request file is read as that file; a
// components entry (dirsOnly) only as a directory.
func (s *kustScan) scanEntries(file, dir string, list []string, ln *lineIndex, remoteOnly, dirsOnly bool) *failure {
	for _, e := range list {
		if isRemoteEntry(e) {
			return fail(model.ReasonRemoteResource, msgRemoteResource, file, ln.scalar(e))
		}
		if !dirsOnly {
			if p, ok := s.requestFile(dir, e); ok {
				if !remoteOnly {
					if fl := s.checkResourceFile(p); fl != nil {
						return fl
					}
				}
				continue
			}
		}
		if fl := s.enterDir(dir, e, remoteOnly); fl != nil {
			return fl
		}
	}
	return nil
}

// resolve returns where entry lies in the build's file system when read from
// directory dir: joined to dir unless absolute, then cleaned, so ".." stops
// at "/". ok is false when that lies outside the tree, where nothing is;
// else rel is its repository path.
func (s *kustScan) resolve(dir, entry string) (abs, rel string, ok bool) {
	abs = entry
	if !path.IsAbs(abs) {
		abs = path.Join(dir, abs)
	}
	abs = path.Clean(abs)
	if abs == s.root {
		return abs, "", true
	}
	rel, ok = strings.CutPrefix(abs, s.root+"/")
	return abs, rel, ok
}

// requestFile returns the repository path of the request file entry names
// from directory dir; false when there is none.
func (s *kustScan) requestFile(dir, entry string) (string, bool) {
	_, rel, ok := s.resolve(dir, entry)
	if !ok {
		return "", false
	}
	_, ok = s.t.files[rel]
	return rel, ok
}

// enterDir scans the kustomization in the directory entry names from dir,
// when that lies inside the tree and holds a kustomization file. Each
// directory is scanned once per mode, a full scan covering a remote-only one;
// no visit depends on the path that led to it, so the memo hides nothing.
func (s *kustScan) enterDir(dir, entry string, remoteOnly bool) *failure {
	d, rel, ok := s.resolve(dir, entry)
	if !ok {
		return nil
	}
	if full, seen := s.visited[d]; seen && (full || remoteOnly) {
		return nil
	}
	top, f := topKustomization(s.t, rel)
	if f != nil {
		return nil
	}
	s.visited[d] = !remoteOnly
	return s.scan(top, d, remoteOnly)
}

// scanConfigs checks the entries of a generators, transformers or validators
// list. An entry the library parses as documents is inline; any other is a
// path: remote, a local config file, or a kustomization directory scanned for
// remote references only. Inline and file configs count unless remoteOnly.
func (s *kustScan) scanConfigs(file, dir string, list []string, ln *lineIndex, remoteOnly bool) *failure {
	for _, e := range list {
		if rm, err := s.rmf.NewResMapFromBytes([]byte(e)); err == nil {
			if remoteOnly {
				continue
			}
			if kind := configFinding(rm); kind != "" {
				return fail(model.ReasonRemoteResource, kind, file, ln.scalar(e))
			}
			continue
		}
		if isRemoteEntry(e) {
			return fail(model.ReasonRemoteResource, msgRemoteResource, file, ln.scalar(e))
		}
		if p, ok := s.requestFile(dir, e); ok {
			cf := s.t.files[p]
			// A truncated file is reported by the build when it reads it.
			if remoteOnly || cf.Truncated {
				continue
			}
			if fl := s.scanConfigFile(p, cf.Content); fl != nil {
				return fl
			}
			continue
		}
		if fl := s.enterDir(dir, e, true); fl != nil {
			return fl
		}
	}
	return nil
}

// scanConfigFile checks a local config file the library loads whole; a
// finding is reported at the first line of its document. The library reader
// numbers lines per document, so each document is read again on its own.
func (s *kustScan) scanConfigFile(file string, content []byte) *failure {
	if _, err := s.rmf.NewResMapFromBytes(content); err != nil {
		return nil
	}
	docs, err := yamlv3Documents(content)
	if err != nil {
		return nil
	}
	for _, d := range docs {
		if isEmptyDocument(d) {
			continue
		}
		text, err := yamlv3.Marshal(d)
		if err != nil {
			continue
		}
		rm, err := s.rmf.NewResMapFromBytes(text)
		if err != nil {
			continue
		}
		if kind := configFinding(rm); kind != "" {
			return fail(model.ReasonRemoteResource, kind, file, d.Content[0].Line)
		}
	}
	return nil
}

// configFinding returns the refusal message for the first config the library
// would load as a function, a plugin or Helm inflation; "" when there is none.
func configFinding(rm resmap.ResMap) string {
	for _, res := range rm.Resources() {
		if kind := configKind(res); kind != "" {
			return kind
		}
	}
	return ""
}

// configKind classifies one config as the plugin loader does: builtin means
// an empty group and version "builtin".
func configKind(res *resource.Resource) string {
	ann := res.GetAnnotations()
	if _, ok := ann["config.kubernetes.io/function"]; ok {
		return msgKustomizeFunc
	}
	if _, ok := ann["config.k8s.io/function"]; ok {
		return msgKustomizeFunc
	}
	gvk := res.GetGvk()
	if gvk.Group != "" || gvk.Version != "builtin" {
		return msgKustomizePlugin
	}
	if gvk.Kind == "HelmChartInflationGenerator" {
		return msgKustomizeHelm
	}
	return ""
}

// lineIndex finds where a decoded value stands in the kustomization text.
type lineIndex struct {
	scalars map[string]int // first line of each scalar value
	// keys are the top-level keys of the kustomization, with those of
	// mappings merged into it by "<<" where the merge key stands.
	keys []*yamlv3.Node
}

// indexLines walks every node once; an alias is skipped, so a value it
// brings in is found where its anchor's text stands. O(nodes).
func indexLines(docs []*yamlv3.Node) *lineIndex {
	ln := &lineIndex{scalars: map[string]int{}}
	var walk func(n *yamlv3.Node)
	walk = func(n *yamlv3.Node) {
		if n.Kind == yamlv3.ScalarNode {
			if _, ok := ln.scalars[n.Value]; !ok {
				ln.scalars[n.Value] = n.Line
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	seen := map[*yamlv3.Node]bool{}
	for _, d := range docs {
		walk(d)
		if d.Kind == yamlv3.DocumentNode && len(d.Content) == 1 {
			ln.keys = appendKeys(ln.keys, d.Content[0], seen)
		}
	}
	return ln
}

// appendKeys appends the keys of mapping m, following merge keys into the
// mappings they bring in; seen stops a mapping from being read twice.
func appendKeys(keys []*yamlv3.Node, m *yamlv3.Node, seen map[*yamlv3.Node]bool) []*yamlv3.Node {
	if m.Kind == yamlv3.AliasNode && m.Alias != nil {
		m = m.Alias
	}
	if m.Kind != yamlv3.MappingNode || seen[m] {
		return keys
	}
	seen[m] = true
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Kind != yamlv3.ScalarNode || k.Tag != "!!merge" {
			keys = append(keys, k)
			continue
		}
		if v.Kind == yamlv3.SequenceNode {
			for _, c := range v.Content {
				keys = appendKeys(keys, c, seen)
			}
			continue
		}
		keys = appendKeys(keys, v, seen)
	}
	return keys
}

// scalar returns the line of the first scalar whose value is v, or 0.
func (ln *lineIndex) scalar(v string) int { return ln.scalars[v] }

// key returns the line of the first mapping key naming the field as
// encoding/json matches it: an exact name first, then case-insensitive; 0
// when no key names it.
func (ln *lineIndex) key(name string) int {
	for _, k := range ln.keys {
		if k.Kind == yamlv3.ScalarNode && k.Value == name {
			return k.Line
		}
	}
	for _, k := range ln.keys {
		if k.Kind == yamlv3.ScalarNode && strings.EqualFold(k.Value, name) {
			return k.Line
		}
	}
	return 0
}

// checkResourceFile fails when the resource file p holds content after a
// document end, once per file however often it is listed.
func (s *kustScan) checkResourceFile(p string) *failure {
	if s.checked[p] {
		return nil
	}
	s.checked[p] = true
	for _, m := range splitDocuments(p, string(s.t.files[p].Content)) {
		if f := m.contentAfterEnd(parseYAML([]byte(m.text))); f != nil {
			return f
		}
	}
	return nil
}
