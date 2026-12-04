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
// file order. O(files read).
func scanKustomizations(t *tree, top string) *failure {
	s := &kustScan{
		t:       t,
		visited: map[string]bool{repoDir(path.Dir(top)): true},
		rmf:     resmap.NewFactory(provider.NewDepProvider().GetResourceFactory()),
	}
	return s.scan(top, false)
}

type kustScan struct {
	t       *tree
	visited map[string]bool // kustomization directories already scanned
	rmf     *resmap.Factory // reads config documents as the build does
}

// field is a kustomization field the scan checks, with the line its key
// stands on, so fields are checked in file order.
type field struct {
	line  int
	check func() *failure
}

// scan checks the kustomization file. With remoteOnly set (a directory used
// as a generator, transformer or validator), only remote references count.
func (s *kustScan) scan(file string, remoteOnly bool) *failure {
	f := s.t.files[file]
	if f.Truncated {
		return fail(model.ReasonRenderLimit, msgFileTruncated, file, 0)
	}
	docs, err := yamlv3Documents(f.Content)
	if err != nil {
		return fail(model.ReasonRenderFailed, msgInvalidYAML, file, yamlv3LineOrNone(err))
	}
	// Field values come from the library's own decoding; a file it rejects
	// is left to the build.
	var k types.Kustomization
	if err := k.Unmarshal(f.Content); err != nil {
		return nil
	}
	ln := indexLines(docs)
	dir := path.Dir(file)
	entries := func(list []string) func() *failure {
		return func() *failure { return s.scanEntries(file, dir, list, ln) }
	}
	configs := func(list []string) func() *failure {
		return func() *failure { return s.scanConfigs(file, dir, list, ln, remoteOnly) }
	}
	fields := []field{
		{ln.key("resources"), entries(k.Resources)},
		{ln.key("bases"), entries(k.Bases)}, //nolint:staticcheck // the build still loads deprecated bases
		{ln.key("components"), entries(k.Components)},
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
// and recurses into the local ones that name a kustomization directory.
func (s *kustScan) scanEntries(file, dir string, list []string, ln *lineIndex) *failure {
	for _, e := range list {
		if isRemoteEntry(e) {
			return fail(model.ReasonRemoteResource, msgRemoteResource, file, ln.scalar(e))
		}
		if p, ok := repoJoin(dir, e); ok {
			if fl := s.enterDir(p, false); fl != nil {
				return fl
			}
		}
	}
	return nil
}

// repoJoin resolves a local entry against dir as a repository path; false
// when it is absolute or leaves the repository, where the tree holds nothing.
func repoJoin(dir, entry string) (string, bool) {
	if path.IsAbs(entry) {
		return "", false
	}
	p := path.Join(dir, entry)
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// repoDir writes the repository root as "", the form tree paths use.
func repoDir(d string) string {
	if d == "." {
		return ""
	}
	return d
}

// enterDir scans the kustomization in d, if there is one and it is new.
func (s *kustScan) enterDir(d string, remoteOnly bool) *failure {
	d = repoDir(d)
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
		p, ok := repoJoin(dir, e)
		if !ok {
			continue
		}
		if cf, ok := s.t.files[p]; ok {
			// A truncated file is reported by the build when it reads it.
			if remoteOnly || cf.Truncated {
				continue
			}
			if fl := s.scanConfigFile(p, cf.Content); fl != nil {
				return fl
			}
			continue
		}
		if fl := s.enterDir(p, true); fl != nil {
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
	keys    []*yamlv3.Node // mapping keys in document order
}

// indexLines walks every node once; an alias is skipped, so a value it
// brings in is found where its anchor's text stands. O(nodes).
func indexLines(docs []*yamlv3.Node) *lineIndex {
	ln := &lineIndex{scalars: map[string]int{}}
	var walk func(n *yamlv3.Node)
	walk = func(n *yamlv3.Node) {
		switch n.Kind {
		case yamlv3.ScalarNode:
			if _, ok := ln.scalars[n.Value]; !ok {
				ln.scalars[n.Value] = n.Line
			}
		case yamlv3.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				ln.keys = append(ln.keys, n.Content[i])
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	for _, d := range docs {
		walk(d)
	}
	return ln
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
