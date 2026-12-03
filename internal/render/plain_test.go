package render

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// testCM is a five-line ConfigMap document; its object line is its first.
func testCM(name string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n  namespace: default\n"
}

func testBodyNamespace(t *testing.T, o model.Object) string {
	t.Helper()
	var b struct {
		Metadata struct {
			Namespace string `json:"namespace"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(o.Body, &b); err != nil {
		t.Fatalf("body of %s: %v", o.Key, err)
	}
	return b.Metadata.Namespace
}

func TestPlainReadsFixtureTreeInPathOrder(t *testing.T) {
	files := testLoadTree(t, "basic")
	// Every manifest of the tree in bytewise path order. The ConfigMap in
	// k8s/sub/suiro-expectations.yaml is a manifest because only the file
	// at the top of Path is skipped.
	all := []string{
		"k8s/cluster.yaml", "k8s/deployment.yaml", "k8s/ingress.json",
		"k8s/sub/suiro-expectations.yaml", "k8s/web.yml", "other/outside.yaml",
	}
	t.Run("root", func(t *testing.T) {
		res := testRender(t, nil, testRequest("", files...))
		wantInvalidExpectations(t, res.Problems, "suiro-expectations.yaml", "expectations file does not parse", 2)
		wantObjectsEqual(t, res.Objects, wantSnapshotObjects(t, files, all...))
	})
	t.Run("root with dot", func(t *testing.T) {
		res := testRender(t, nil, testRequest(".", files...))
		wantObjectsEqual(t, res.Objects, wantSnapshotObjects(t, files, all...))
	})
	t.Run("files in reverse order", func(t *testing.T) {
		rev := slices.Clone(files)
		slices.Reverse(rev)
		res := testRender(t, nil, testRequest("", rev...))
		wantObjectsEqual(t, res.Objects, wantSnapshotObjects(t, files, all...))
	})
	t.Run("directory", func(t *testing.T) {
		res := testRender(t, nil, testRequest("k8s", files...))
		wantObjectsEqual(t, res.Objects, wantSnapshotObjects(t, files, all[:5]...))
	})
	t.Run("expectations file at the top of Path is not a manifest", func(t *testing.T) {
		res := testRender(t, nil, testRequest("k8s/sub", files...))
		if len(res.Objects) != 0 {
			t.Errorf("objects = %v, want none", testKeys(res.Objects))
		}
		wantInvalidExpectations(t, res.Problems, "k8s/sub/suiro-expectations.yaml",
			"expectations file does not parse", 3)
	})
}

func TestPlainByteOrderOfFiles(t *testing.T) {
	// Worked out from byte values: 'B' (0x42) < 'a' (0x61); '-' (0x2d) <
	// '.' (0x2e) < '/' (0x2f), so a-b.yaml < a.yaml < a/z.yaml < b.yaml.
	names := []string{"B.yaml", "a-b.yaml", "a.yaml", "a/z.yaml", "b.yaml"}
	var files []rpc.File
	for i, n := range []string{"b.yaml", "a/z.yaml", "a.yaml", "B.yaml", "a-b.yaml"} {
		files = append(files, rpc.File{Path: n, Content: []byte(testCM(fmt.Sprintf("cm%d", i)))})
	}
	res := testRender(t, nil, testRequest("", files...))
	var got []string
	for _, o := range res.Objects {
		got = append(got, o.Origin.File)
	}
	if !reflect.DeepEqual(got, names) {
		t.Errorf("file order = %v, want %v", got, names)
	}
}

func TestPlainSkipsOtherFiles(t *testing.T) {
	files := testFiles(
		"a.yaml", testCM("kept"),
		"b.txt", "not: [valid",
		"c.yaml.bak", "not: [valid",
		"d.yamlx", "not: [valid",
		"yaml", "not: [valid",
		"e.YAML", "not: [valid",
		"dir.yaml/inner.txt", "not: [valid",
		"suiro-expectations.yaml", "not: [valid",
		"suiro-expectations.yml", testCM("yml-is-a-manifest"),
	)
	res := testRender(t, nil, testRequest("", files...))
	wantInvalidExpectations(t, res.Problems, "suiro-expectations.yaml", "expectations file does not parse", 1)
	var names []string
	for _, o := range res.Objects {
		names = append(names, string(o.Key))
	}
	want := []string{
		string(model.NewObjectKey("k8s:core/ConfigMap", "default", "kept")),
		string(model.NewObjectKey("k8s:core/ConfigMap", "default", "yml-is-a-manifest")),
	}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("objects = %v, want %v", names, want)
	}
}

func TestPlainDocuments(t *testing.T) {
	type obj struct {
		name string
		line int
	}
	cases := []struct {
		name    string
		content string
		want    []obj
	}{
		{"empty file", "", nil},
		{"white space only", " \t\n\n   \n", nil},
		{"comment only", "# nothing here\n# at all\n", nil},
		{"only separators", "---\n---\n---\n", nil},
		{"separators with comments", "---\n# c\n---\n\n---\n", nil},
		{"null documents", "null\n---\n~\n---\n", nil},
		{"leading separator", "---\n" + testCM("a"), []obj{{"a", 2}}},
		{"leading comment and blank line", "# header\n\n" + testCM("a"), []obj{{"a", 3}}},
		{"separator with note", testCM("a") + "--- # note\n" + testCM("b"), []obj{{"a", 1}, {"b", 7}}},
		{"separator with trailing blanks", testCM("a") + "---\t \n" + testCM("b"), []obj{{"a", 1}, {"b", 7}}},
		{"empty documents between", testCM("a") + "---\n\n---\n# c\n---\n   \n---\n" + testCM("b"), []obj{{"a", 1}, {"b", 13}}},
		{"null document before an object", "null\n---\n" + testCM("a"), []obj{{"a", 3}}},
		{"comment inside a document", "# first\n" + testCM("a") + "---\n# second\n" + testCM("b"), []obj{{"a", 2}, {"b", 9}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", testFiles("f.yaml", tc.content)...))
			if len(res.Problems) != 0 {
				t.Fatalf("problems = %+v", res.Problems)
			}
			var got []obj
			for _, o := range res.Objects {
				_, _, name, err := o.Key.Parse()
				if err != nil {
					t.Fatal(err)
				}
				if o.Origin != (model.Origin{Source: testSource, File: "f.yaml", Line: o.Origin.Line}) {
					t.Errorf("origin = %+v", o.Origin)
				}
				got = append(got, obj{name, o.Origin.Line})
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("objects = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlainNamespaceDefaulting(t *testing.T) {
	// The expected result is the snapshot of the same document with the
	// namespace written on the same line, so lines match.
	cases := []struct {
		name, reqNS, wantNS string
		bare, written       string
	}{
		{"configmap", "prod", "prod",
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm}\ndata: {a: b}\n",
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: prod}\ndata: {a: b}\n"},
		{"empty request namespace means default", "", "default",
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm}\n",
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: default}\n"},
		{"deployment", "prod", "prod",
			"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web}\nspec:\n  replicas: 2\n  selector: {matchLabels: {app: web}}\n  template:\n    metadata: {labels: {app: web}}\n    spec:\n      containers:\n      - {name: c, image: i, ports: [{containerPort: 80}]}\n",
			"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: prod}\nspec:\n  replicas: 2\n  selector: {matchLabels: {app: web}}\n  template:\n    metadata: {labels: {app: web}}\n    spec:\n      containers:\n      - {name: c, image: i, ports: [{containerPort: 80}]}\n"},
		{"custom kind is namespaced", "prod", "prod",
			"apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w}\nspec: {size: 3}\n",
			"apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: prod}\nspec: {size: 3}\n"},
		{"ingress is namespaced although IngressClass is not", "prod", "prod",
			"apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata: {name: i}\n",
			"apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata: {name: i, namespace: prod}\n"},
		{"namespace already written", "prod", "prod",
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: prod}\n",
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: prod}\n"},
		{"cluster-scoped kind of another group is namespaced", "prod", "prod",
			"apiVersion: example.com/v1\nkind: Node\nmetadata: {name: nn}\n",
			"apiVersion: example.com/v1\nkind: Node\nmetadata: {name: nn, namespace: prod}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := testRequest("", testFiles("f.yaml", tc.bare)...)
			req.Namespace = tc.reqNS
			res := testRender(t, nil, req)
			if len(res.Problems) != 0 {
				t.Fatalf("problems = %+v", res.Problems)
			}
			wantFiles := testFiles("f.yaml", tc.written)
			want := wantSnapshotObjects(t, wantFiles, "f.yaml")
			wantObjectsEqual(t, res.Objects, want)
			if len(res.Objects) == 1 {
				if got := testBodyNamespace(t, res.Objects[0]); got != tc.wantNS {
					t.Errorf("body namespace = %q, want %q", got, tc.wantNS)
				}
			}
		})
	}
}

func TestPlainClusterScopedKinds(t *testing.T) {
	// The built-in cluster-scoped set of the contract
	// (kubectl api-resources --namespaced=false, Kubernetes 1.37).
	set := []struct{ group, kind string }{
		{"", "Namespace"}, {"", "Node"}, {"", "PersistentVolume"}, {"", "ComponentStatus"},
		{"admissionregistration.k8s.io", "MutatingWebhookConfiguration"},
		{"admissionregistration.k8s.io", "ValidatingWebhookConfiguration"},
		{"admissionregistration.k8s.io", "ValidatingAdmissionPolicy"},
		{"admissionregistration.k8s.io", "ValidatingAdmissionPolicyBinding"},
		{"admissionregistration.k8s.io", "MutatingAdmissionPolicy"},
		{"admissionregistration.k8s.io", "MutatingAdmissionPolicyBinding"},
		{"apiextensions.k8s.io", "CustomResourceDefinition"},
		{"apiregistration.k8s.io", "APIService"},
		{"authentication.k8s.io", "TokenReview"},
		{"authentication.k8s.io", "SelfSubjectReview"},
		{"authorization.k8s.io", "SubjectAccessReview"},
		{"authorization.k8s.io", "SelfSubjectAccessReview"},
		{"authorization.k8s.io", "SelfSubjectRulesReview"},
		{"certificates.k8s.io", "CertificateSigningRequest"},
		{"certificates.k8s.io", "ClusterTrustBundle"},
		{"flowcontrol.apiserver.k8s.io", "FlowSchema"},
		{"flowcontrol.apiserver.k8s.io", "PriorityLevelConfiguration"},
		{"networking.k8s.io", "IngressClass"},
		{"networking.k8s.io", "IPAddress"},
		{"networking.k8s.io", "ServiceCIDR"},
		{"node.k8s.io", "RuntimeClass"},
		{"rbac.authorization.k8s.io", "ClusterRole"},
		{"rbac.authorization.k8s.io", "ClusterRoleBinding"},
		{"scheduling.k8s.io", "PriorityClass"},
		{"storage.k8s.io", "CSIDriver"},
		{"storage.k8s.io", "CSINode"},
		{"storage.k8s.io", "StorageClass"},
		{"storage.k8s.io", "VolumeAttachment"},
		{"storage.k8s.io", "VolumeAttributesClass"},
		{"resource.k8s.io", "DeviceClass"},
		{"resource.k8s.io", "ResourceSlice"},
		{"resource.k8s.io", "DeviceTaintRule"},
		{"storagemigration.k8s.io", "StorageVersionMigration"},
		{"internal.apiserver.k8s.io", "StorageVersion"},
	}
	namespaced := []struct{ group, kind string }{
		{"", "Pod"}, {"", "Service"}, {"rbac.authorization.k8s.io", "Role"},
		{"rbac.authorization.k8s.io", "RoleBinding"}, {"networking.k8s.io", "Ingress"},
		{"networking.k8s.io", "NetworkPolicy"}, {"coordination.k8s.io", "Lease"},
		{"resource.k8s.io", "ResourceClaim"}, {"example.com", "Namespace"},
		{"example.com", "ClusterRole"}, {"example.com", "Widget"},
	}
	gen := func(group, kind string, i int) string {
		api := "v1"
		if group != "" {
			api = group + "/v1"
		}
		return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata:\n  name: n%d\n", api, kind, i)
	}
	kindOf := func(group, kind string) model.ObjectKind {
		if group == "" {
			group = "core"
		}
		return model.ObjectKind("k8s:" + group + "/" + kind)
	}
	var docs []string
	var want []model.ObjectKey
	for i, c := range set {
		docs = append(docs, gen(c.group, c.kind, i))
		want = append(want, model.NewObjectKey(kindOf(c.group, c.kind), "", fmt.Sprintf("n%d", i)))
	}
	for j, c := range namespaced {
		i := len(set) + j
		docs = append(docs, gen(c.group, c.kind, i))
		want = append(want, model.NewObjectKey(kindOf(c.group, c.kind), "prod", fmt.Sprintf("n%d", i)))
	}
	req := testRequest("", testFiles("f.yaml", strings.Join(docs, "---\n"))...)
	req.Namespace = "prod"
	res := testRender(t, nil, req)
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v", res.Problems)
	}
	if got := testKeys(res.Objects); !reflect.DeepEqual(got, want) {
		t.Fatalf("keys differ:\n got %v\nwant %v", got, want)
	}
	for i, o := range res.Objects {
		wantNS := "prod"
		if i < len(set) {
			wantNS = ""
		}
		if got := testBodyNamespace(t, o); got != wantNS {
			t.Errorf("%s: body namespace = %q, want %q", o.Key, got, wantNS)
		}
	}
}

func TestPlainNamespaceMismatch(t *testing.T) {
	files := testFiles(
		"a.yaml", testCM("same")+"---\n"+strings.ReplaceAll(testCM("other"), "namespace: default", "namespace: elsewhere"),
		"b.yaml", strings.ReplaceAll(testCM("third"), "namespace: default", "namespace: another"),
	)
	res := testRender(t, nil, testRequest("", files...))
	if len(res.Objects) != 3 {
		t.Fatalf("objects = %v, want 3", testKeys(res.Objects))
	}
	// A different namespace is kept, never rewritten.
	wantKeys := []model.ObjectKey{
		model.NewObjectKey("k8s:core/ConfigMap", "default", "same"),
		model.NewObjectKey("k8s:core/ConfigMap", "elsewhere", "other"),
		model.NewObjectKey("k8s:core/ConfigMap", "another", "third"),
	}
	if got := testKeys(res.Objects); !reflect.DeepEqual(got, wantKeys) {
		t.Fatalf("keys = %v, want %v", got, wantKeys)
	}
	if len(res.Problems) != 2 {
		t.Fatalf("warnings = %+v, want exactly two (the matching namespace raises none)", res.Problems)
	}
	for i, p := range res.Problems {
		obj := res.Objects[i+1]
		if p.Reason != model.ReasonNamespaceMismatch {
			t.Errorf("warning %d reason = %q", i, p.Reason)
		}
		if p.Subject != string(obj.Key) {
			t.Errorf("warning %d subject = %q, want %q", i, p.Subject, obj.Key)
		}
		if p.Origin == nil || *p.Origin != obj.Origin {
			t.Errorf("warning %d origin = %+v, want %+v", i, p.Origin, obj.Origin)
		}
		if lv := model.LevelOf(p.Reason); lv != model.LevelWarning {
			t.Errorf("level = %q, want warning", lv)
		}
	}
}

func TestPlainNamespaceMatchRaisesNoWarning(t *testing.T) {
	req := testRequest("", testFiles("a.yaml", testCM("a"), "b.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: b}\n")...)
	res := testRender(t, nil, req)
	if len(res.Objects) != 2 || len(res.Problems) != 0 {
		t.Errorf("result = %d objects, problems %+v; want 2 and none", len(res.Objects), res.Problems)
	}
}

func TestPlainTruncatedFiles(t *testing.T) {
	trunc := func(p string) rpc.File { return rpc.File{Path: p, Truncated: true} }
	ok := rpc.File{Path: "dir/ok.yaml", Content: []byte(testCM("ok"))}
	t.Run("manifest under Path", func(t *testing.T) {
		for _, p := range []string{"dir/big.yaml", "dir/sub/big.yml", "dir/big.json", "dir/sub/suiro-expectations.yaml"} {
			res := testRender(t, nil, testRequest("dir", ok, trunc(p)))
			wantProblem(t, res, model.ReasonRenderLimit, "file sent truncated in "+p, &model.Origin{Source: testSource, File: p})
		}
	})
	t.Run("ignored", func(t *testing.T) {
		for _, p := range []string{"dir/image.png", "dir/data.bin", "outside/big.yaml", "top.yaml"} {
			res := testRender(t, nil, testRequest("dir", ok, trunc(p)))
			if len(res.Problems) != 0 || len(res.Objects) != 1 {
				t.Errorf("%s: result = %d objects, problems %+v; want one object and none", p, len(res.Objects), res.Problems)
			}
		}
	})
	t.Run("expectations file at the top of Path", func(t *testing.T) {
		const p = "dir/suiro-expectations.yaml"
		res := testRender(t, nil, testRequest("dir", ok, trunc(p)))
		wantProblem(t, res, model.ReasonRenderLimit, "file sent truncated in "+p, &model.Origin{Source: testSource, File: p})
	})
	t.Run("at the root every manifest counts", func(t *testing.T) {
		res := testRender(t, nil, testRequest("", ok, trunc("top.yaml")))
		wantProblem(t, res, model.ReasonRenderLimit, "file sent truncated in top.yaml", &model.Origin{Source: testSource, File: "top.yaml"})
	})
}

func TestPlainYAMLProblems(t *testing.T) {
	cases := []struct {
		name    string
		files   []rpc.File
		reason  model.ReasonCode
		message string
		line    int
		file    string
	}{
		{"syntax error on the first line", testFiles("f.yaml", "a: b: c\n"),
			model.ReasonRenderFailed, "invalid YAML in f.yaml:1", 1, "f.yaml"},
		{"syntax error after a good first line", testFiles("d/f.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  bad: y: z\n"),
			model.ReasonRenderFailed, "invalid YAML in d/f.yaml:5", 5, "d/f.yaml"},
		{"syntax error in a later document", testFiles("f.yaml", testCM("a")+"---\nkey: fine\nbad: x: y\n"),
			model.ReasonRenderFailed, "invalid YAML in f.yaml:8", 8, "f.yaml"},
		{"syntax error in a later file", testFiles("a.yaml", testCM("a"), "b.yaml", "# c\n# d\nx: y: z\n"),
			model.ReasonRenderFailed, "invalid YAML in b.yaml:3", 3, "b.yaml"},
		{"leading blank lines count", testFiles("f.yaml", "\n\n\na: b: c\n"),
			model.ReasonRenderFailed, "invalid YAML in f.yaml:4", 4, "f.yaml"},
		{"list document", testFiles("f.yaml", "- a\n- b\n"),
			model.ReasonRenderFailed, "document is not an object in f.yaml:1", 1, "f.yaml"},
		{"scalar document", testFiles("f.yaml", "# note\njust text\n"),
			model.ReasonRenderFailed, "document is not an object in f.yaml:2", 2, "f.yaml"},
		{"number document", testFiles("f.yaml", testCM("a")+"---\n42\n"),
			model.ReasonRenderFailed, "document is not an object in f.yaml:7", 7, "f.yaml"},
		{"json list", testFiles("f.json", "[1, 2]\n"),
			model.ReasonRenderFailed, "document is not an object in f.json:1", 1, "f.json"},
	}
	head := "object without a valid apiVersion, kind or name in f.yaml:"
	bad := map[string]string{
		"no apiVersion":             "kind: ConfigMap\nmetadata: {name: x}\n",
		"no kind":                   "apiVersion: v1\nmetadata: {name: x}\n",
		"no name":                   "apiVersion: v1\nkind: ConfigMap\nmetadata: {namespace: x}\n",
		"no metadata":               "apiVersion: v1\nkind: ConfigMap\n",
		"empty name":                "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: \"\"}\n",
		"generateName only":         "apiVersion: v1\nkind: Pod\nmetadata: {generateName: web-}\n",
		"kind with slash":           "apiVersion: v1\nkind: a/b\nmetadata: {name: x}\n",
		"kind starting with digit":  "apiVersion: v1\nkind: 1Kind\nmetadata: {name: x}\n",
		"kind with dash":            "apiVersion: v1\nkind: Config-Map\nmetadata: {name: x}\n",
		"two slashes in apiVersion": "apiVersion: a/b/c\nkind: ConfigMap\nmetadata: {name: x}\n",
		"slash in name":             "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a/b}\n",
		"slash in namespace":        "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: a/b}\n",
	}
	for name, doc := range bad {
		// Second document, after a comment: the object line is not the
		// start line of the document.
		content := testCM("fine") + "---\n# why\n" + doc
		cases = append(cases, struct {
			name    string
			files   []rpc.File
			reason  model.ReasonCode
			message string
			line    int
			file    string
		}{name, testFiles("f.yaml", content), model.ReasonRenderFailed, head + "8", 8, "f.yaml"})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", tc.files...))
			wantProblem(t, res, tc.reason, tc.message, testOrigin(tc.file, tc.line))
		})
	}
}

func TestPlainFirstErrorInPathOrder(t *testing.T) {
	files := testFiles("b.yaml", "x: y: z\n", "a.yaml", "p: q: r\n", "c.yaml", testCM("fine"))
	rev := slices.Clone(files)
	slices.Reverse(rev)
	for _, fs := range [][]rpc.File{files, rev} {
		wantProblem(t, testRender(t, nil, testRequest("", fs...)), model.ReasonRenderFailed, "invalid YAML in a.yaml:1", testOrigin("a.yaml", 1))
	}
}

func TestPlainValidHeads(t *testing.T) {
	docs := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n---\n" +
		"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: b}\n---\n" +
		"apiVersion: example.com/v1alpha1\nkind: Kind2\nmetadata: {name: c.d-e}\n"
	res := testRender(t, nil, testRequest("", testFiles("f.yaml", docs)...))
	want := []model.ObjectKey{
		model.NewObjectKey("k8s:core/ConfigMap", "default", "a"),
		model.NewObjectKey("k8s:apps/Deployment", "default", "b"),
		model.NewObjectKey("k8s:example.com/Kind2", "default", "c.d-e"),
	}
	if len(res.Problems) != 0 || !reflect.DeepEqual(testKeys(res.Objects), want) {
		t.Errorf("keys = %v, problems %+v; want %v", testKeys(res.Objects), res.Problems, want)
	}
	for i, k := range []model.ObjectKind{"k8s:core/ConfigMap", "k8s:apps/Deployment", "k8s:example.com/Kind2"} {
		if res.Objects[i].Kind != k {
			t.Errorf("kind %d = %q, want %q", i, res.Objects[i].Kind, k)
		}
	}
}

func TestPlainDuplicateKeys(t *testing.T) {
	const msg = "two objects with the same key in "
	cases := []struct {
		name  string
		files []rpc.File
		file  string
		line  int
	}{
		{"same file", testFiles("f.yaml", testCM("a")+"---\n"+testCM("a")), "f.yaml", 7},
		{"two files, the second in path order is reported", testFiles("b.yaml", testCM("a"), "a.yaml", testCM("a")), "b.yaml", 1},
		{"after defaulting", testFiles("f.yaml", testCM("a")+"---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n"), "f.yaml", 7},
		{"cluster-scoped objects", testFiles("f.yaml", "apiVersion: v1\nkind: Namespace\nmetadata: {name: nn}\n---\napiVersion: v1\nkind: Namespace\nmetadata: {name: nn}\n"), "f.yaml", 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", tc.files...))
			wantProblem(t, res, model.ReasonRenderFailed, msg+tc.file+":"+fmt.Sprint(tc.line), testOrigin(tc.file, tc.line))
		})
	}
	t.Run("different kind, namespace or group is no duplicate", func(t *testing.T) {
		docs := testCM("a") +
			"---\napiVersion: v1\nkind: Service\nmetadata: {name: a, namespace: default}\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: a, namespace: other}\n" +
			"---\napiVersion: example.com/v1\nkind: ConfigMap\nmetadata: {name: a, namespace: default}\n"
		res := testRender(t, nil, testRequest("", testFiles("f.yaml", docs)...))
		if len(res.Objects) != 4 {
			t.Errorf("objects = %v, problems %+v; want 4", testKeys(res.Objects), res.Problems)
		}
	})
}

func TestPlainNumberTooLarge(t *testing.T) {
	deploy := func(port, annotation string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: default\n" + annotation +
			"spec:\n  selector: {matchLabels: {app: web}}\n  template:\n    metadata: {labels: {app: web}}\n    spec:\n      containers:\n" +
			"      - name: c\n        ports:\n        - containerPort: " + port + "\n"
	}
	t.Run("kept field beyond 2^53", func(t *testing.T) {
		files := testFiles("f.yaml", testCM("a")+"---\n"+deploy("9007199254740993", ""))
		res := testRender(t, nil, testRequest("", files...))
		if res.Objects != nil || len(res.Problems) != 1 {
			t.Fatalf("result = %+v, want one problem and no objects", res)
		}
		p := res.Problems[0]
		if p.Reason != model.ReasonNumberTooLarge || model.LevelOf(p.Reason) != model.LevelInput {
			t.Errorf("reason = %q, want input-level number-too-large", p.Reason)
		}
		if p.Subject != string(testSource) {
			t.Errorf("subject = %q", p.Subject)
		}
		if want := testOrigin("f.yaml", 7); !reflect.DeepEqual(p.Origin, want) {
			t.Errorf("origin = %+v, want the object's own %+v", p.Origin, want)
		}
		if want := "number beyond 2^53 in a kept field in f.yaml:7"; p.Message != want {
			t.Errorf("message = %q, want %q", p.Message, want)
		}
	})
	t.Run("negative", func(t *testing.T) {
		res := testRender(t, nil, testRequest("", testFiles("f.yaml", deploy("-9007199254740993", ""))...))
		if len(res.Problems) != 1 || res.Problems[0].Reason != model.ReasonNumberTooLarge {
			t.Errorf("result = %+v, want number-too-large", res)
		}
	})
	t.Run("2^53 itself is fine", func(t *testing.T) {
		res := testRender(t, nil, testRequest("", testFiles("f.yaml", deploy("9007199254740992", ""))...))
		if len(res.Problems) != 0 || len(res.Objects) != 1 {
			t.Errorf("result = %+v, want one object", res)
		}
	})
	t.Run("field that is not kept", func(t *testing.T) {
		ann := "  annotations:\n    big: 9007199254740993\n"
		res := testRender(t, nil, testRequest("", testFiles("f.yaml", deploy("80", ann))...))
		if len(res.Problems) != 0 || len(res.Objects) != 1 {
			t.Errorf("result = %+v, want one object (annotations are removed)", res)
		}
	})
}

func TestPlainObjectLimit(t *testing.T) {
	docs := func(n int) []rpc.File {
		var parts []string
		for i := range n {
			parts = append(parts, testCM(fmt.Sprintf("cm%d", i)))
		}
		return testFiles("f.yaml", strings.Join(parts, "---\n"))
	}
	limit := func(o *Options) { o.ObjectLimit = 3 }
	if res := testRender(t, limit, testRequest("", docs(3)...)); len(res.Problems) != 0 || len(res.Objects) != 3 {
		t.Errorf("at the limit: result = %d objects, problems %+v", len(res.Objects), res.Problems)
	}
	res := testRender(t, limit, testRequest("", docs(4)...))
	wantProblem(t, res, model.ReasonRenderLimit, "more objects than the snapshot object limit", nil)
}

func TestPlainResultOverMessageLimit(t *testing.T) {
	var parts []string
	for i := range 50 {
		parts = append(parts, fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: n%02d\n", i))
	}
	files := testFiles("f.yaml", strings.Join(parts, "---\n"))
	size := len("f.yaml") + len(files[0].Content)
	// Each result object repeats kind, key, source, file and line around
	// the body, so the result exceeds the request that just fits.
	res := testRender(t, func(o *Options) { o.MessageLimit = size }, testRequest("", files...))
	wantProblem(t, res, model.ReasonRenderLimit, "result over the message size limit", nil)

	res = testRender(t, nil, testRequest("", files...))
	if len(res.Problems) != 0 || len(res.Objects) != 50 {
		t.Errorf("with the default limit: %d objects, problems %+v", len(res.Objects), res.Problems)
	}
}

// The Secret (mysecret) and the Pod follow kubernetes.io/docs/concepts/configuration/secret/
// and kubernetes.io/docs/tasks/inject-data-application/distribute-credentials-secure/, values
// replaced with markers. They are built here, data base64-encoded at run time, so no committed
// file holds a Secret with data.
func TestPlainSecretValuesNeverLeave(t *testing.T) {
	const marker = "SECRET-"
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	secretDoc := strings.Join([]string{
		"apiVersion: v1",
		"kind: " + "Secret", // split so no source line reads as a Secret manifest
		"metadata:",
		"  name: mysecret",
		"  namespace: default",
		"type: Opaque",
		"data:",
		"  username: " + enc(marker+"USERNAME-PLANTED"),
		"  password: " + enc(marker+"PASSWORD-PLANTED"),
		"stringData:",
		"  token: " + marker + "STRING-DATA-PLANTED",
	}, "\n")
	podDoc := strings.Join([]string{
		"apiVersion: v1",
		"kind: Pod",
		"metadata:",
		"  name: secret-env-pod",
		"  namespace: default",
		"spec:",
		"  containers:",
		"  - name: mycontainer",
		"    image: redis",
		"    env:",
		"      - name: SECRET_USERNAME",
		"        value: " + marker + "ENV-VALUE-PLANTED",
		"      - name: SECRET_PASSWORD",
		"        valueFrom:",
		"          secretKeyRef:",
		"            name: mysecret",
		"            key: password",
		"    ports:",
		"    - containerPort: 6379",
	}, "\n")
	files := testFiles("secret-pod.yaml", secretDoc+"\n---\n"+podDoc+"\n")
	// Every marker starts with "SECRET", so its base64 form starts with enc("SECRET").
	encodedPrefix := enc("SECRET")

	res := testRender(t, nil, testRequest("", files...))
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v", res.Problems)
	}
	if len(res.Objects) != 2 {
		t.Fatalf("objects = %v, want the Secret and the Pod", testKeys(res.Objects))
	}
	for _, o := range res.Objects {
		for _, banned := range []string{marker, encodedPrefix, "stringData", "SECRET_USERNAME"} {
			if strings.Contains(string(o.Body), banned) {
				t.Errorf("%s body holds %q: %s", o.Key, banned, o.Body)
			}
		}
	}
	for _, p := range res.Problems {
		if strings.Contains(p.Message, marker) {
			t.Errorf("message %q holds a secret", p.Message)
		}
	}
}

// testClosedMessage is the closed list of Message templates of the
// contract, each optionally followed by " in <file>" or " in <file>:<line>".
var testClosedMessage = regexp.MustCompile(`^(invalid file path in the request|source path not found|unsupported render kind|` +
	`request over the message size limit|file sent truncated|invalid YAML|document is not an object|` +
	`object without a valid apiVersion, kind or name|two objects with the same key|` +
	`number beyond 2\^53 in a kept field|more objects than the snapshot object limit|` +
	`result over the message size limit)( in [A-Za-z0-9_./-]+(:[0-9]+)?)?$`)

func TestPlainMessagesCarryNoContent(t *testing.T) {
	const plant = "SECRET-PLANTED"
	leak := func(extra string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  labels: {l: " + plant + "}\n" + extra
	}
	cases := []struct {
		name  string
		files []rpc.File
	}{
		{"invalid yaml", testFiles("f.yaml", leak("bad: "+plant+": y\n"))},
		{"not an object", testFiles("f.yaml", "- "+plant+"\n")},
		{"scalar", testFiles("f.yaml", plant+"\n")},
		{"bad head", testFiles("f.yaml", "apiVersion: v1\nkind: bad/"+plant+"\nmetadata: {name: x}\n")},
		{"bad name", testFiles("f.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a/"+plant+"}\n")},
		{"duplicate", testFiles("f.yaml", leak("")+"---\n"+leak(""))},
		{"number", testFiles("f.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: x, labels: {l: "+plant+"}}\n"+
			"spec: {template: {spec: {containers: [{name: c, ports: [{containerPort: 9007199254740993}]}]}}}\n")},
		{"path", testFiles("/"+plant+".yaml", leak(""))},
		{"truncated", []rpc.File{{Path: plant + ".yaml", Truncated: true}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", tc.files...))
			if res.Objects != nil || len(res.Problems) != 1 {
				t.Fatalf("result = %+v, want exactly one problem", res)
			}
			p := res.Problems[0]
			if model.LevelOf(p.Reason) != model.LevelInput {
				t.Errorf("level of %q is not input", p.Reason)
			}
			if tc.name == "path" && strings.Contains(p.Message, plant) {
				t.Errorf("message quotes the bad path: %q", p.Message)
			}
			if tc.name != "truncated" && strings.Contains(p.Message, plant) {
				t.Errorf("message %q holds file content", p.Message)
			}
			if !testClosedMessage.MatchString(p.Message) {
				t.Errorf("message %q is not one of the fixed templates", p.Message)
			}
		})
	}
}

func TestPlainDeterministic(t *testing.T) {
	files := testLoadTree(t, "basic")
	first := testRender(t, nil, testRequest("", files...))
	again := testRender(t, nil, testRequest("", files...))
	rev := slices.Clone(files)
	slices.Reverse(rev)
	reversed := testRender(t, nil, testRequest("", rev...))
	if !reflect.DeepEqual(first, again) {
		t.Error("the same request gave two different results")
	}
	if !reflect.DeepEqual(first, reversed) {
		t.Error("reversing Files changed the result")
	}
	if len(first.Objects) == 0 {
		t.Error("no objects")
	}
}

func TestPlainClusterScopedWithWrittenNamespace(t *testing.T) {
	files := testFiles("f.yaml",
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: reader, namespace: foo}\n"+
			"rules:\n- {apiGroups: [\"\"], resources: [secrets], verbs: [get]}\n"+
			"---\napiVersion: v1\nkind: Namespace\nmetadata: {name: dev, namespace: foo, labels: {name: dev}}\n")
	res := testRender(t, nil, testRequest("", files...))
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v, want none (no namespace-mismatch warning)", res.Problems)
	}
	// The body is reduced as written, which is what Snapshot does; only the
	// key drops the namespace.
	want := wantSnapshotObjects(t, files, "f.yaml")
	want[0].Key = model.NewObjectKey("k8s:rbac.authorization.k8s.io/ClusterRole", "", "reader")
	want[1].Key = model.NewObjectKey("k8s:core/Namespace", "", "dev")
	wantObjectsEqual(t, res.Objects, want)
}

func TestPlainNamespaceMismatchMessage(t *testing.T) {
	elsewhere := strings.ReplaceAll(testCM("other"), "namespace: default", "namespace: elsewhere")
	files := testFiles("dir/m.yaml", testCM("same")+"---\n# why\n"+elsewhere)
	res := testRender(t, nil, testRequest("dir", files...))
	if len(res.Objects) != 2 || len(res.Problems) != 1 {
		t.Fatalf("result = %d objects, problems %+v; want 2 and one warning", len(res.Objects), res.Problems)
	}
	want := model.Problem{
		Reason:  model.ReasonNamespaceMismatch,
		Subject: string(model.NewObjectKey("k8s:core/ConfigMap", "elsewhere", "other")),
		Message: "object uses a namespace other than the destination in dir/m.yaml:8",
		Origin:  testOrigin("dir/m.yaml", 8),
	}
	if got := res.Problems[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("warning = %+v (origin %+v), want %+v (origin %+v)", got, got.Origin, want, want.Origin)
	}
}

func TestPlainFieldNamesAreExact(t *testing.T) {
	cases := map[string]string{
		"Kind":          "apiVersion: v1\nKind: ConfigMap\nmetadata: {name: x}\n",
		"KIND":          "apiVersion: v1\nKIND: ConfigMap\nmetadata: {name: x}\n",
		"ApiVersion":    "ApiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n",
		"APIVersion":    "APIVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n",
		"metadata.Name": "apiVersion: v1\nkind: ConfigMap\nmetadata: {Name: x}\n",
		"Metadata":      "apiVersion: v1\nkind: ConfigMap\nMetadata: {name: x}\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			res := testRender(t, nil, testRequest("", testFiles("f.yaml", doc)...))
			wantProblem(t, res, model.ReasonRenderFailed,
				"object without a valid apiVersion, kind or name in f.yaml:1", testOrigin("f.yaml", 1))
		})
	}
}

func TestPlainCapitalizedNamespaceIsNotANamespace(t *testing.T) {
	req := testRequest("", testFiles("f.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, Namespace: prod}\n")...)
	req.Namespace = "staging"
	res := testRender(t, nil, req)
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v, want none", res.Problems)
	}
	written := testFiles("f.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: staging}\n")
	wantObjectsEqual(t, res.Objects, wantSnapshotObjects(t, written, "f.yaml"))
}

func TestPlainOtherCaseFieldDoesNotOverride(t *testing.T) {
	// The exact lowercase key decides; its capitalized twin is ignored.
	doc := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: default, Name: other, Namespace: prod}\n" +
		"ApiVersion: example.com/v1\nKind: Widget\n"
	res := testRender(t, nil, testRequest("", testFiles("f.yaml", doc)...))
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %+v, want none", res.Problems)
	}
	want := []model.ObjectKey{model.NewObjectKey("k8s:core/ConfigMap", "default", "x")}
	if got := testKeys(res.Objects); !reflect.DeepEqual(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

func TestPlainUniformlyIndentedManifest(t *testing.T) {
	// Deployment from kubernetes.io/docs/concepts/workloads/controllers/deployment/,
	// namespace added, every line indented by two spaces.
	manifest := "  apiVersion: apps/v1\n  kind: Deployment\n  metadata:\n    name: nginx-deployment\n    namespace: default\n" +
		"    labels:\n      app: nginx\n  spec:\n    replicas: 3\n    selector:\n      matchLabels:\n        app: nginx\n" +
		"    template:\n      metadata:\n        labels:\n          app: nginx\n      spec:\n        containers:\n" +
		"        - name: nginx\n          image: nginx:1.14.2\n          ports:\n          - containerPort: 80\n"
	for name, content := range map[string]string{
		"from the first line":        manifest,
		"after blank lines":          "\n\n" + manifest,
		"after white-space lines":    "    \n\t\n" + manifest,
		"after a separator and note": "--- # note\n" + manifest,
	} {
		t.Run(name, func(t *testing.T) {
			files := testFiles("f.yaml", content)
			res := testRender(t, nil, testRequest("", files...))
			if len(res.Problems) != 0 {
				t.Fatalf("problems = %+v", res.Problems)
			}
			// Snapshot keeps leading blank lines and YAML rejects a tab in
			// one, so the oracle gets them empty: same lines, same meaning.
			oracle := testFiles("f.yaml", strings.Replace(content, "\n\t\n", "\n\n", 1))
			wantObjectsEqual(t, res.Objects, wantSnapshotObjects(t, oracle, "f.yaml"))
		})
	}
}

func TestPlainAPIVersionWithEmptyPart(t *testing.T) {
	for _, api := range []string{"apps/", "/v1", "/"} {
		t.Run(api, func(t *testing.T) {
			doc := "apiVersion: " + api + "\nkind: ConfigMap\nmetadata: {name: x}\n"
			res := testRender(t, nil, testRequest("", testFiles("f.yaml", doc)...))
			wantProblem(t, res, model.ReasonRenderFailed,
				"object without a valid apiVersion, kind or name in f.yaml:1", testOrigin("f.yaml", 1))
		})
	}
}

func TestPlainResultExactlyAtMessageLimit(t *testing.T) {
	var parts []string
	for i := range 20 {
		parts = append(parts, fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: n%02d\n", i))
	}
	files := testFiles("f.yaml", strings.Join(parts, "---\n"))
	want := wantSnapshotObjects(t, files, "f.yaml")
	// A successful result without warnings: the objects and no Problems.
	enc, err := json.Marshal(rpc.RenderResult{Objects: want})
	if err != nil {
		t.Fatal(err)
	}
	size := len(enc)
	if request := len("f.yaml") + len(files[0].Content); request >= size-1 {
		t.Fatalf("request of %d bytes does not fit under the result limit %d", request, size-1)
	}
	limit := func(n int) func(*Options) { return func(o *Options) { o.MessageLimit = n } }

	t.Run("at the limit", func(t *testing.T) {
		res := testRender(t, limit(size), testRequest("", files...))
		if len(res.Problems) != 0 {
			t.Fatalf("problems = %+v, want a result of %d bytes accepted", res.Problems, size)
		}
		wantObjectsEqual(t, res.Objects, want)
	})
	t.Run("one byte over", func(t *testing.T) {
		res := testRender(t, limit(size-1), testRequest("", files...))
		wantProblem(t, res, model.ReasonRenderLimit, "result over the message size limit", nil)
	})
}

func TestPlainNamespaceNotAString(t *testing.T) {
	const (
		configMap   = "apiVersion: v1\nkind: ConfigMap\n"
		clusterRole = "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\n"
	)
	cases := []struct{ name, head, namespace string }{
		{"number", configMap, "1234"},
		{"YAML 1.1 boolean true written as on", configMap, "on"},
		{"list", configMap, "[prod]"},
		{"map", configMap, "{a: prod}"},
		{"number on a cluster-scoped kind", clusterRole, "1234"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// After a good document and a comment, so the object line is
			// neither the first of the file nor of the document.
			content := testCM("fine") + "---\n# why\n" + tc.head + "metadata: {name: x, namespace: " + tc.namespace + "}\n"
			res := testRender(t, nil, testRequest("", testFiles("d/f.yaml", content)...))
			wantProblem(t, res, model.ReasonRenderFailed,
				"object without a valid apiVersion, kind or name in d/f.yaml:8", testOrigin("d/f.yaml", 8))
		})
	}
}

func TestPlainNullNamespaceIsNoNamespace(t *testing.T) {
	req := testRequest("", testFiles("f.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: null}\n")...)
	req.Namespace = "staging"
	res := testRender(t, nil, req)
	if res.Problems != nil {
		t.Fatalf("problems = %+v, want nil", res.Problems)
	}
	written := testFiles("f.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: staging}\n")
	wantObjectsEqual(t, res.Objects, wantSnapshotObjects(t, written, "f.yaml"))
}
