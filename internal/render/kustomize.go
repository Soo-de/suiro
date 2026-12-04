package render

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path"
	"strings"
	"sync"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/kustomize/api/krusty"
	"sigs.k8s.io/kustomize/api/types"
	"sigs.k8s.io/kustomize/kyaml/filesys"

	"github.com/Soo-de/suiro/internal/model"
)

// kustomizationNames are the file names Kustomize accepts, in the order the
// renderer looks for them.
var kustomizationNames = []string{"kustomization.yaml", "kustomization.yml", "Kustomization"}

var errTruncatedRead = errors.New("render: file sent truncated")

// newTreeRoot returns a fresh directory name for the request's files, 128
// random bits in hex, so no path in a kustomization can name it: one that
// leaves the repository, by ".." or as an absolute path, finds nothing, as on
// a checkout. The name never reaches any output.
func newTreeRoot() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "/" + hex.EncodeToString(b[:]), nil
}

// treeFS is an in-memory file system holding exactly the request's files
// under root, so a build reads nothing else. A truncated file is empty;
// reading it fails and records its path.
type treeFS struct {
	filesys.FileSystem
	root      string
	truncated map[string]struct{}
	mu        sync.Mutex
	hit       []string // truncated files read, in order
}

// newTreeFS copies every file of t into a file system under root, as sent: a
// directory with two kustomization files fails the build, as it does in
// kustomize.
func newTreeFS(t *tree, root string) (*treeFS, error) {
	fs := &treeFS{FileSystem: filesys.MakeFsInMemory(), root: root, truncated: map[string]struct{}{}}
	for p, f := range t.files {
		abs := path.Join(root, p)
		if err := fs.MkdirAll(path.Dir(abs)); err != nil {
			return nil, err
		}
		if err := fs.WriteFile(abs, f.Content); err != nil {
			return nil, err
		}
		if f.Truncated {
			fs.truncated[p] = struct{}{}
		}
	}
	return fs, nil
}

// refuse records p when it is a truncated file and reports whether it is.
func (fs *treeFS) refuse(p string) bool {
	rel, ok := strings.CutPrefix(path.Clean("/"+p), fs.root+"/")
	if !ok {
		return false
	}
	if _, ok := fs.truncated[rel]; !ok {
		return false
	}
	fs.mu.Lock()
	fs.hit = append(fs.hit, rel)
	fs.mu.Unlock()
	return true
}

func (fs *treeFS) ReadFile(p string) ([]byte, error) {
	if fs.refuse(p) {
		return nil, errTruncatedRead
	}
	return fs.FileSystem.ReadFile(p)
}

func (fs *treeFS) Open(p string) (filesys.File, error) {
	if fs.refuse(p) {
		return nil, errTruncatedRead
	}
	return fs.FileSystem.Open(p)
}

// firstTruncatedRead returns the first truncated file the build read.
func (fs *treeFS) firstTruncatedRead() (string, bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(fs.hit) == 0 {
		return "", false
	}
	return fs.hit[0], true
}

// dirName is dir as a path in failures: "." for the repository root.
func dirName(dir string) string {
	if dir == "" {
		return "."
	}
	return dir
}

// topKustomization returns the repository path of the kustomization file in
// dir, or a failure when there is none.
func topKustomization(t *tree, dir string) (string, *failure) {
	for _, name := range kustomizationNames {
		p := path.Join(dir, name)
		if _, ok := t.files[p]; ok {
			return p, nil
		}
	}
	return "", fail(model.ReasonRenderFailed, msgNoKustomization, dirName(dir), 0)
}

// kustomizeManifests builds the kustomization in dir and returns one manifest
// per resource, in Kustomize's output order, with the file each came from.
// Kustomize reads only the request's files; its error text is never kept.
func kustomizeManifests(t *tree, dir string) ([]manifest, *failure) {
	top, f := topKustomization(t, dir)
	if f != nil {
		return nil, f
	}
	if t.files[top].Truncated {
		return nil, fail(model.ReasonRenderLimit, msgFileTruncated, top, 0)
	}
	root, err := newTreeRoot()
	if err != nil {
		return nil, fail(model.ReasonRenderFailed, msgRendererFailed, "", 0)
	}
	if f := scanKustomizations(t, root, top); f != nil {
		return nil, f
	}
	content, f := withOriginAnnotations(top, t.files[top].Content)
	if f != nil {
		return nil, f
	}
	fs, err := newTreeFS(t, root)
	if err != nil {
		return nil, fail(model.ReasonRenderFailed, msgRendererFailed, "", 0)
	}
	if err := fs.WriteFile(path.Join(root, top), content); err != nil {
		return nil, fail(model.ReasonRenderFailed, msgRendererFailed, "", 0)
	}

	opts := krusty.MakeDefaultOptions()
	opts.Reorder = krusty.ReorderOptionUnspecified
	opts.LoadRestrictions = types.LoadRestrictionsRootOnly
	opts.PluginConfig = types.DisabledPluginConfig()
	resMap, err := krusty.MakeKustomizer(opts).Run(fs, path.Join(root, dir))
	if p, ok := fs.firstTruncatedRead(); ok {
		return nil, fail(model.ReasonRenderLimit, msgFileTruncated, p, 0)
	}
	switch {
	case remoteAttempted.Load():
		return nil, fail(model.ReasonRemoteResource, msgRemoteResource, top, 0)
	case err != nil && types.IsErrOnlyBuiltinPluginsAllowed(err):
		return nil, fail(model.ReasonRemoteResource, msgKustomizePlugin, top, 0)
	case err != nil:
		return nil, fail(model.ReasonRenderFailed, msgKustomizeBuild, top, 0)
	}

	var out []manifest
	for _, res := range resMap.Resources() {
		raw, err := res.MarshalJSON()
		if err != nil {
			return nil, fail(model.ReasonRenderFailed, msgKustomizeBuild, top, 0)
		}
		file := dirName(dir)
		if o, err := res.GetOrigin(); err == nil && o != nil {
			switch {
			case o.Path != "":
				file = path.Join(dir, o.Path)
			case o.ConfiguredIn != "":
				file = path.Join(dir, o.ConfiguredIn)
			}
		}
		// Every file the build reads lies in the tree, so an origin outside
		// the repository is a build the renderer cannot place.
		if path.IsAbs(file) || file == ".." || strings.HasPrefix(file, "../") {
			return nil, fail(model.ReasonRenderFailed, msgKustomizeBuild, top, 0)
		}
		out = append(out, manifest{file: file, text: string(raw)})
	}
	return out, nil
}

// withOriginAnnotations returns the kustomization content with
// originAnnotations in its buildMetadata, editing the YAML tree so every
// other scalar keeps its text and quoting. Content that is not a single
// mapping is returned unchanged for the build to judge.
func withOriginAnnotations(file string, content []byte) ([]byte, *failure) {
	docs, err := yamlv3Documents(content)
	if err != nil {
		return nil, fail(model.ReasonRenderFailed, msgInvalidYAML, file, yamlv3LineOrNone(err))
	}
	if len(docs) != 1 || docs[0].Kind != yamlv3.DocumentNode || len(docs[0].Content) != 1 ||
		docs[0].Content[0].Kind != yamlv3.MappingNode {
		return content, nil
	}
	m := docs[0].Content[0]
	origin := &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!str", Value: string(types.OriginAnnotations)}
	var list *yamlv3.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "buildMetadata" {
			list = m.Content[i+1]
		}
	}
	switch {
	case list == nil:
		m.Content = append(m.Content,
			&yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!str", Value: "buildMetadata"},
			&yamlv3.Node{Kind: yamlv3.SequenceNode, Tag: "!!seq", Content: []*yamlv3.Node{origin}})
	case list.Kind == yamlv3.SequenceNode:
		for _, n := range list.Content {
			if n.Kind == yamlv3.ScalarNode && n.Value == origin.Value {
				return content, nil
			}
		}
		list.Content = append(list.Content, origin)
	case list.Kind == yamlv3.ScalarNode && list.Tag == "!!null":
		*list = yamlv3.Node{Kind: yamlv3.SequenceNode, Tag: "!!seq", Content: []*yamlv3.Node{origin}}
	default:
		return content, nil
	}
	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(docs[0]); err != nil {
		return nil, fail(model.ReasonRenderFailed, msgRendererFailed, file, 0)
	}
	return buf.Bytes(), nil
}
