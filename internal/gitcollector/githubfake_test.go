package gitcollector

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// The fake serves repository acme/payments the way GitHub's REST API and
// codeload do, from a file map built by the test, and records every request.

const (
	fakeEndpointCommits  = "commits"
	fakeEndpointTree     = "tree"
	fakeEndpointTarball  = "tarball"
	fakeEndpointCodeload = "codeload"

	testCodeloadToken = "test-codeload-token-1"
)

// fakeNode is one non-directory tree entry.
type fakeNode struct {
	mode    Mode   // ModeFile, ModeExecutable, ModeSymlink or ModeSubmodule
	content []byte // file content, or the symlink target
}

// fakeTree is the repository's content; directories are implied by paths.
type fakeTree struct {
	nodes map[string]fakeNode
}

func fakeNewTree() *fakeTree { return &fakeTree{nodes: map[string]fakeNode{}} }

func (t *fakeTree) file(path, content string) *fakeTree {
	t.nodes[path] = fakeNode{ModeFile, []byte(content)}
	return t
}

func (t *fakeTree) exec(path, content string) *fakeTree {
	t.nodes[path] = fakeNode{ModeExecutable, []byte(content)}
	return t
}

func (t *fakeTree) link(path, target string) *fakeTree {
	t.nodes[path] = fakeNode{ModeSymlink, []byte(target)}
	return t
}

func (t *fakeTree) gitlink(path string) *fakeTree {
	t.nodes[path] = fakeNode{ModeSubmodule, nil}
	return t
}

// dirs returns every implied directory path, sorted.
func (t *fakeTree) dirs() []string {
	set := map[string]bool{}
	for p := range t.nodes {
		for i := 0; i < len(p); i++ {
			if p[i] == '/' {
				set[p[:i]] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

func (t *fakeTree) paths() []string {
	out := make([]string, 0, len(t.nodes))
	for p := range t.nodes {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// fakeTreeEntry is one element of the tree answer's "tree" array.
type fakeTreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size *int64 `json:"size,omitempty"`
}

// fakeTreeAnswer is the body of GET git/trees/{sha}?recursive=1.
type fakeTreeAnswer struct {
	SHA       string          `json:"sha"`
	Truncated bool            `json:"truncated"`
	Tree      []fakeTreeEntry `json:"tree"`
}

func (t *fakeTree) answer(sha string) fakeTreeAnswer {
	a := fakeTreeAnswer{SHA: sha, Tree: []fakeTreeEntry{}}
	for _, d := range t.dirs() {
		a.Tree = append(a.Tree, fakeTreeEntry{Path: d, Mode: "040000", Type: "tree", SHA: testBlobID([]byte("dir " + d))})
	}
	for _, p := range t.paths() {
		n := t.nodes[p]
		e := fakeTreeEntry{Path: p, Mode: fmt.Sprintf("%06o", uint32(n.mode))}
		switch n.mode {
		case ModeSubmodule:
			e.Type, e.SHA = "commit", testBlobID([]byte("gitlink "+p))
		default:
			size := int64(len(n.content))
			e.Type, e.SHA, e.Size = "blob", testBlobID(n.content), &size
		}
		a.Tree = append(a.Tree, e)
	}
	sort.SliceStable(a.Tree, func(i, j int) bool { return a.Tree[i].Path < a.Tree[j].Path })
	return a
}

// testTarEntry is one archive member. Name, when set, is used as written;
// otherwise the name is the archive prefix plus Path.
type testTarEntry struct {
	Path     string // repository-relative; "" for the top directory
	Name     string
	Type     byte // tar.TypeReg, TypeDir, TypeSymlink, TypeLink, TypeChar, TypeXGlobalHeader
	Mode     int64
	Content  []byte
	Linkname string
}

func (e testTarEntry) name(prefix string) string {
	if e.Name != "" {
		return e.Name
	}
	n := prefix
	if e.Path != "" {
		n += "/" + e.Path
	}
	if e.Type == tar.TypeDir {
		n += "/"
	}
	return n
}

// testTarOpts break the archive's framing.
type testTarOpts struct {
	noTarFooter bool // end after the last entry without the end-of-archive blocks
	noGzipClose bool // end the gzip stream without its trailer
}

// testTarball writes entries as a gzip-compressed tar named under prefix.
// A global header entry carries sha as its comment.
func testTarball(entries []testTarEntry, prefix, sha string, o testTarOpts) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Typeflag: e.Type, Name: e.name(prefix), Mode: e.Mode, Linkname: e.Linkname, Format: tar.FormatPAX}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		switch h.Typeflag {
		case tar.TypeXGlobalHeader:
			// archive/tar names this entry itself ("GlobalHead.0.0"); git
			// names it "pax_global_header", so the block is written by hand.
			if _, err := zw.Write(testGlobalHeader(sha)); err != nil {
				panic(err)
			}
			continue
		case tar.TypeReg:
			h.Size = int64(len(e.Content))
			if h.Mode == 0 {
				h.Mode = 0o644
			}
		case tar.TypeDir:
			if h.Mode == 0 {
				h.Mode = 0o755
			}
		case tar.TypeSymlink:
			h.Mode = 0o777
		}
		if err := tw.WriteHeader(h); err != nil {
			panic(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write(e.Content); err != nil {
				panic(err)
			}
		}
	}
	var err error
	if o.noTarFooter {
		err = tw.Flush()
	} else {
		err = tw.Close()
	}
	if err == nil {
		if o.noGzipClose {
			err = zw.Flush()
		} else {
			err = zw.Close()
		}
	}
	if err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// testGlobalHeader is the pax global header git archive writes first: an
// entry named pax_global_header whose data is the record "comment=<sha>".
// It must come before any entry the tar.Writer writes.
func testGlobalHeader(sha string) []byte {
	body := " comment=" + sha + "\n"
	n := len(body) + 1
	for len(strconv.Itoa(n))+len(body) != n {
		n = len(strconv.Itoa(n)) + len(body)
	}
	data := strconv.Itoa(n) + body
	blk := make([]byte, 512)
	copy(blk[0:], "pax_global_header")
	copy(blk[100:], "0000666\x00")
	copy(blk[108:], "0000000\x00")
	copy(blk[116:], "0000000\x00")
	copy(blk[124:], fmt.Sprintf("%011o\x00", len(data)))
	copy(blk[136:], "00000000000\x00")
	copy(blk[148:], "        ")
	blk[156] = 'g'
	copy(blk[257:], "ustar\x00")
	copy(blk[263:], "00")
	sum := 0
	for _, c := range blk {
		sum += int(c)
	}
	copy(blk[148:], fmt.Sprintf("%06o\x00 ", sum))
	out := append(blk, data...)
	return append(out, make([]byte, (512-len(data)%512)%512)...)
}

// testDrop removes the entries at the given repository paths.
func testDrop(entries []testTarEntry, paths ...string) []testTarEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(e testTarEntry) bool {
		return e.Name == "" && e.Path != "" && slices.Contains(paths, e.Path)
	})
}

// testSetContent replaces the content of the regular file at path.
func testSetContent(entries []testTarEntry, path, content string) []testTarEntry {
	out := slices.Clone(entries)
	for i := range out {
		if out[i].Path == path && out[i].Type == tar.TypeReg {
			out[i].Content = []byte(content)
			return out
		}
	}
	panic("testSetContent: no regular file " + path)
}

// fakeReply is a canned answer that replaces the normal one of an endpoint.
type fakeReply struct {
	Status int
	Header http.Header
	Body   string
	Hang   bool // never answer; wait for the client to give up
}

// fakeRequest is one recorded request.
type fakeRequest struct {
	Server   string // "api" or "codeload"
	Endpoint string
	Method   string
	Path     string // escaped, as sent
	Query    string
	Header   http.Header
}

// fakeGitHub is the API server plus the codeload server it redirects to.
// Configure it before the first request; the fields are read without locks.
type fakeGitHub struct {
	API      *httptest.Server
	Codeload *httptest.Server

	tree   *fakeTree
	sha    string            // answer to every ref not in refs; also names the archive prefix
	refs   map[string]string // ref -> commit SHA
	prefix string            // path prefix of the API, e.g. "/api/v3"

	tarballDirect bool   // answer the tarball call 200 instead of redirecting
	location      string // Location of the redirect, "" = the codeload server
	noLocation    bool   // redirect without a Location header
	archivePrefix string // "" = acme-payments-<sha7>
	archiveOpts   testTarOpts
	// codeloadCut serves only this share (0..1) of the archive bytes and
	// then ends the connection; 0 = off.
	codeloadCut float64

	treeEdit    func(*fakeTreeAnswer)
	treeBody    func() []byte                       // replaces the tree answer body
	archiveEdit func([]testTarEntry) []testTarEntry // edits the default entries
	archiveRaw  func([]byte) []byte                 // edits the finished bytes
	onFirst     func()                              // runs on the first request, before it is answered

	mu      sync.Mutex
	reqs    []fakeRequest
	scripts map[string][]fakeReply
}

func fakeNewGitHub(tree *fakeTree) *fakeGitHub {
	g := &fakeGitHub{tree: tree, sha: testSHA(1), refs: map[string]string{}, scripts: map[string][]fakeReply{}}
	g.API = httptest.NewServer(http.HandlerFunc(g.serveAPI))
	g.Codeload = httptest.NewServer(http.HandlerFunc(g.serveCodeload))
	return g
}

func (g *fakeGitHub) close() {
	g.API.Close()
	g.Codeload.Close()
}

// apiURL is the APIURL a Reader is configured with.
func (g *fakeGitHub) apiURL() string { return g.API.URL + g.prefix }

// reply queues canned answers for endpoint; each serves one request, then
// the normal answer resumes.
func (g *fakeGitHub) reply(endpoint string, rs ...fakeReply) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.scripts[endpoint] = append(g.scripts[endpoint], rs...)
}

func (g *fakeGitHub) requests() []fakeRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.reqs)
}

func (g *fakeGitHub) requestsTo(endpoint string) []fakeRequest {
	var out []fakeRequest
	for _, r := range g.requests() {
		if r.Endpoint == endpoint {
			out = append(out, r)
		}
	}
	return out
}

// record stores the request and returns the canned reply to give, if any.
func (g *fakeGitHub) record(server, endpoint string, r *http.Request) (fakeReply, bool) {
	g.mu.Lock()
	first := len(g.reqs) == 0
	g.reqs = append(g.reqs, fakeRequest{server, endpoint, r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Clone()})
	var rep fakeReply
	var ok bool
	if q := g.scripts[endpoint]; len(q) > 0 {
		rep, ok = q[0], true
		g.scripts[endpoint] = q[1:]
	}
	g.mu.Unlock()
	if first && g.onFirst != nil {
		g.onFirst()
	}
	return rep, ok
}

func serveFakeReply(w http.ResponseWriter, r *http.Request, rep fakeReply) {
	if rep.Hang {
		<-r.Context().Done()
		return
	}
	for k, v := range rep.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(rep.Status)
	_, _ = w.Write([]byte(rep.Body))
}

func (g *fakeGitHub) serveAPI(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if !strings.HasPrefix(p, g.prefix+"/repos/") {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(p, g.prefix+"/repos/")
	owner, rest, _ := strings.Cut(rest, "/")
	name, rest, _ := strings.Cut(rest, "/")
	if !strings.EqualFold(owner+"/"+name, "acme/payments") {
		http.NotFound(w, r)
		return
	}
	var endpoint, arg string
	switch {
	case strings.HasPrefix(rest, "commits/"):
		endpoint, arg = fakeEndpointCommits, strings.TrimPrefix(rest, "commits/")
	case strings.HasPrefix(rest, "git/trees/"):
		endpoint, arg = fakeEndpointTree, strings.TrimPrefix(rest, "git/trees/")
	case strings.HasPrefix(rest, "tarball/"):
		endpoint, arg = fakeEndpointTarball, strings.TrimPrefix(rest, "tarball/")
	default:
		http.NotFound(w, r)
		return
	}
	if rep, ok := g.record("api", endpoint, r); ok {
		serveFakeReply(w, r, rep)
		return
	}
	switch endpoint {
	case fakeEndpointCommits:
		sha := g.sha
		if s, ok := g.refs[arg]; ok {
			sha = s
		}
		_, _ = w.Write([]byte(sha))
	case fakeEndpointTree:
		g.serveTree(w, arg)
	case fakeEndpointTarball:
		if g.tarballDirect {
			g.serveArchive(w, arg)
			return
		}
		if g.noLocation {
			w.WriteHeader(http.StatusFound)
			return
		}
		loc := g.location
		if loc == "" {
			loc = g.Codeload.URL + "/acme/payments/legacy.tar.gz/" + arg + "?token=" + testCodeloadToken
		}
		w.Header().Set("Location", loc)
		w.WriteHeader(http.StatusFound)
	}
}

func (g *fakeGitHub) serveTree(w http.ResponseWriter, sha string) {
	w.Header().Set("Content-Type", "application/json")
	if g.treeBody != nil {
		_, _ = w.Write(g.treeBody())
		return
	}
	a := g.tree.answer(sha)
	if g.treeEdit != nil {
		g.treeEdit(&a)
	}
	_ = json.NewEncoder(w).Encode(a)
}

func (g *fakeGitHub) serveCodeload(w http.ResponseWriter, r *http.Request) {
	rep, ok := g.record("codeload", fakeEndpointCodeload, r)
	if ok {
		serveFakeReply(w, r, rep)
		return
	}
	g.serveArchive(w, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
}

func (g *fakeGitHub) serveArchive(w http.ResponseWriter, sha string) {
	b := g.archive(sha)
	w.Header().Set("Content-Type", "application/x-gzip")
	if g.codeloadCut > 0 {
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		_, _ = w.Write(b[:int(float64(len(b))*g.codeloadCut)]) //nolint:gosec // test fake serving bytes it built
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write(b) //nolint:gosec // test fake serving bytes it built
}

// defaultEntries lays the tree out as git archive does: a global header, a
// top directory, directories, files, symlinks, and submodules as empty
// directories.
func (g *fakeGitHub) defaultEntries() []testTarEntry {
	es := []testTarEntry{
		{Type: tar.TypeXGlobalHeader},
		{Type: tar.TypeDir},
	}
	body := map[string]testTarEntry{}
	var order []string
	for _, d := range g.tree.dirs() {
		body[d+"/"] = testTarEntry{Path: d, Type: tar.TypeDir}
		order = append(order, d+"/")
	}
	for p, n := range g.tree.nodes {
		var e testTarEntry
		switch n.mode {
		case ModeFile:
			e = testTarEntry{Path: p, Type: tar.TypeReg, Mode: 0o644, Content: n.content}
		case ModeExecutable:
			e = testTarEntry{Path: p, Type: tar.TypeReg, Mode: 0o755, Content: n.content}
		case ModeSymlink:
			e = testTarEntry{Path: p, Type: tar.TypeSymlink, Linkname: string(n.content)}
		case ModeSubmodule:
			e = testTarEntry{Path: p, Type: tar.TypeDir}
		}
		body[p+"/"] = e
		order = append(order, p+"/")
	}
	sort.Strings(order)
	for _, k := range order {
		es = append(es, body[k])
	}
	return es
}

func (g *fakeGitHub) archive(sha string) []byte {
	prefix := g.archivePrefix
	if prefix == "" {
		prefix = "acme-payments-" + sha[:7]
	}
	es := g.defaultEntries()
	if g.archiveEdit != nil {
		es = g.archiveEdit(es)
	}
	b := testTarball(es, prefix, sha, g.archiveOpts)
	if g.archiveRaw != nil {
		b = g.archiveRaw(b)
	}
	return b
}
