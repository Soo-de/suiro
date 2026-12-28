package helm

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
	"sigs.k8s.io/yaml"

	"helm.sh/helm/v4/pkg/chart/common"
	commonutil "helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/engine"
	"helm.sh/helm/v4/pkg/strvals"

	"github.com/Soo-de/suiro/internal/model"
)

const (
	testChartDir       = "suiro"
	testChartKeyHolder = "suiro-github-app" //nolint:gosec // a Secret name, not a credential
)

// testChartBase are the required values the contract allows in every render.
var testChartBase = []string{"set:githubApp.appId=1", "set:githubApp.existingSecret=" + testChartKeyHolder}

// testChartObjs is one render, parsed into typed objects by name.
type testChartObjs struct {
	deployments     map[string]*appsv1.Deployment
	statefulSets    map[string]*appsv1.StatefulSet
	services        map[string]*corev1.Service
	configMaps      map[string]*corev1.ConfigMap
	secrets         map[string]*corev1.Secret
	serviceAccounts map[string]*corev1.ServiceAccount
	policies        map[string]*networkingv1.NetworkPolicy
	ingresses       map[string]*networkingv1.Ingress
	all             []string // "Kind/name" of every object
	raw             string
}

// testChartPod is the pod template of a Deployment or the StatefulSet.
type testChartPod struct {
	name string
	meta metav1.ObjectMeta
	spec corev1.PodSpec
}

func (o *testChartObjs) pods() []testChartPod {
	var pods []testChartPod
	for _, name := range slices.Sorted(maps.Keys(o.deployments)) {
		d := o.deployments[name]
		pods = append(pods, testChartPod{name, d.Spec.Template.ObjectMeta, d.Spec.Template.Spec})
	}
	for _, name := range slices.Sorted(maps.Keys(o.statefulSets)) {
		s := o.statefulSets[name]
		pods = append(pods, testChartPod{name, s.Spec.Template.ObjectMeta, s.Spec.Template.Spec})
	}
	return pods
}

func (o *testChartObjs) pod(t *testing.T, name string) testChartPod {
	t.Helper()
	for _, p := range o.pods() {
		if p.name == name {
			return p
		}
	}
	t.Fatalf("no pod %q in %v", name, o.all)
	return testChartPod{}
}

func (p testChartPod) containers() []corev1.Container {
	return slices.Concat(p.spec.InitContainers, p.spec.Containers)
}

func (p testChartPod) main(t *testing.T) corev1.Container {
	t.Helper()
	if len(p.spec.Containers) == 0 {
		t.Fatalf("pod %s has no container", p.name)
	}
	return p.spec.Containers[0]
}

func testChartEnv(c corev1.Container) map[string]corev1.EnvVar {
	env := map[string]corev1.EnvVar{}
	for _, e := range c.Env {
		env[e.Name] = e
	}
	return env
}

func testChartEnvValue(t *testing.T, c corev1.Container, name string) string {
	t.Helper()
	e, ok := testChartEnv(c)[name]
	if !ok {
		t.Fatalf("container %s has no env %s", c.Name, name)
	}
	if e.ValueFrom != nil {
		t.Fatalf("env %s of %s is not a plain value", name, c.Name)
	}
	return e.Value
}

// testChartRender renders the chart as release suiro in namespace suiro. Each
// argument is "set:k=v", "file:<path>" or "yaml:<values document>", applied in
// the order given.
func testChartRender(t *testing.T, args ...string) (*testChartObjs, error) {
	t.Helper()
	c, top, err := testChartValues(t, args...)
	if err != nil {
		return nil, err
	}
	out, err := engine.Engine{}.RenderWithContext(context.Background(), c, top)
	if err != nil {
		return nil, err
	}
	return testChartParse(t, out), nil
}

// testChartValues loads the chart and builds what a render of args takes.
func testChartValues(t *testing.T, args ...string) (*chart.Chart, common.Values, error) {
	t.Helper()
	c, err := loader.LoadDir(testChartDir)
	if err != nil {
		t.Fatalf("load chart: %v", err)
	}
	values := map[string]any{}
	for _, a := range args {
		kind, v, _ := strings.Cut(a, ":")
		switch kind {
		case "set":
			if err := strvals.ParseInto(v, values); err != nil {
				t.Fatalf("set %q: %v", v, err)
			}
		case "file", "yaml":
			doc := v
			if kind == "file" {
				data, err := os.ReadFile(v) //nolint:gosec // test input path
				if err != nil {
					t.Fatal(err)
				}
				doc = string(data)
			}
			next, err := loader.LoadValues(strings.NewReader(doc))
			if err != nil {
				t.Fatalf("values %q: %v", a, err)
			}
			values = loader.MergeMaps(values, next)
		default:
			t.Fatalf("bad argument %q", a)
		}
	}
	caps := common.DefaultCapabilities.Copy()
	version, err := common.ParseKubeVersion("v1.37.0")
	if err != nil {
		t.Fatal(err)
	}
	caps.KubeVersion = *version
	top, err := commonutil.ToRenderValuesWithSchemaValidation(c, values, common.ReleaseOptions{
		Name: "suiro", Namespace: "suiro", Revision: 1, IsInstall: true,
	}, caps, true)
	return c, top, err
}

// testChartMust renders with the required values plus args and fails on error.
func testChartMust(t *testing.T, args ...string) *testChartObjs {
	t.Helper()
	o, err := testChartRender(t, slices.Concat(testChartBase, args)...)
	if err != nil {
		t.Fatalf("render %v: %v", args, err)
	}
	return o
}

func testChartParse(t *testing.T, out map[string]string) *testChartObjs {
	t.Helper()
	o := &testChartObjs{
		deployments:     map[string]*appsv1.Deployment{},
		statefulSets:    map[string]*appsv1.StatefulSet{},
		services:        map[string]*corev1.Service{},
		configMaps:      map[string]*corev1.ConfigMap{},
		secrets:         map[string]*corev1.Secret{},
		serviceAccounts: map[string]*corev1.ServiceAccount{},
		policies:        map[string]*networkingv1.NetworkPolicy{},
		ingresses:       map[string]*networkingv1.Ingress{},
	}
	for _, file := range slices.Sorted(maps.Keys(out)) {
		if !strings.HasSuffix(file, ".yaml") && !strings.HasSuffix(file, ".yml") {
			continue
		}
		for _, doc := range strings.Split("\n"+out[file], "\n---") {
			if strings.TrimSpace(testChartStripComments(doc)) == "" {
				continue
			}
			o.raw += doc + "\n---\n"
			var meta struct {
				metav1.TypeMeta `json:",inline"`
				Metadata        metav1.ObjectMeta `json:"metadata"`
			}
			if err := yaml.Unmarshal([]byte(doc), &meta); err != nil {
				t.Fatalf("%s: %v\n%s", file, err, doc)
			}
			name := meta.Metadata.Name
			o.all = append(o.all, meta.Kind+"/"+name)
			decode := func(v any) {
				if err := yaml.UnmarshalStrict([]byte(doc), v); err != nil {
					t.Fatalf("%s %s/%s: %v\n%s", file, meta.Kind, name, err, doc)
				}
			}
			switch meta.Kind {
			case "Deployment":
				v := &appsv1.Deployment{}
				decode(v)
				o.deployments[name] = v
			case "StatefulSet":
				v := &appsv1.StatefulSet{}
				decode(v)
				o.statefulSets[name] = v
			case "Service":
				v := &corev1.Service{}
				decode(v)
				o.services[name] = v
			case "ConfigMap":
				v := &corev1.ConfigMap{}
				decode(v)
				o.configMaps[name] = v
			case "Secret":
				v := &corev1.Secret{}
				decode(v)
				o.secrets[name] = v
			case "ServiceAccount":
				v := &corev1.ServiceAccount{}
				decode(v)
				o.serviceAccounts[name] = v
			case "NetworkPolicy":
				v := &networkingv1.NetworkPolicy{}
				decode(v)
				o.policies[name] = v
			case "Ingress":
				v := &networkingv1.Ingress{}
				decode(v)
				o.ingresses[name] = v
			}
		}
	}
	return o
}

func testChartStripComments(doc string) string {
	var b strings.Builder
	for _, l := range strings.Split(doc, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

func testChartVersion(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// testChartLabValues is the lab values file the contract describes.
func testChartLabValues() string {
	return "file:" + filepath.Join("..", "lab", "values.yaml")
}

func testChartSelects(sel *metav1.LabelSelector, l map[string]string) bool {
	s, err := metav1.LabelSelectorAsSelector(sel)
	if err != nil {
		return false
	}
	return s.Matches(labels.Set(l))
}

func testChartComponents() []string {
	return []string{"suiro-server", "suiro-git-collector", "suiro-renderer"}
}

func testChartResolvePort(t *testing.T, c corev1.Container, p intstr.IntOrString) int {
	t.Helper()
	if p.Type == intstr.Int {
		return p.IntValue()
	}
	for _, cp := range c.Ports {
		if cp.Name == p.StrVal {
			return int(cp.ContainerPort)
		}
	}
	t.Fatalf("container %s has no port named %q", c.Name, p.StrVal)
	return 0
}

// files returns the files a container sees from ConfigMap volumes:
// path -> "configmap/key".
func (o *testChartObjs) files(t *testing.T, p testChartPod, c corev1.Container) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, m := range c.VolumeMounts {
		for _, v := range p.spec.Volumes {
			if v.Name != m.Name || v.ConfigMap == nil {
				continue
			}
			cm := o.configMaps[v.ConfigMap.Name]
			if cm == nil {
				t.Fatalf("volume %s names ConfigMap %s that is not rendered", v.Name, v.ConfigMap.Name)
			}
			paths := map[string]string{}
			if len(v.ConfigMap.Items) > 0 {
				for _, it := range v.ConfigMap.Items {
					paths[it.Key] = it.Path
				}
			} else {
				for k := range cm.Data {
					paths[k] = k
				}
			}
			for k, p := range paths {
				switch m.SubPath {
				case "":
					files[path.Join(m.MountPath, p)] = v.ConfigMap.Name + "/" + k
				case p:
					files[m.MountPath] = v.ConfigMap.Name + "/" + k
				}
			}
		}
	}
	return files
}

func testChartQty(t *testing.T, s string) resource.Quantity {
	t.Helper()
	q, err := resource.ParseQuantity(s)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestChartMetadata(t *testing.T) {
	c, err := loader.LoadDir(testChartDir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Metadata.APIVersion != "v2" || c.Metadata.Name != "suiro" || c.Metadata.Version != "0.1.0" {
		t.Errorf("metadata %q %q %q, want v2 suiro 0.1.0", c.Metadata.APIVersion, c.Metadata.Name, c.Metadata.Version)
	}
	if want := testChartVersion(t); c.Metadata.AppVersion != want {
		t.Errorf("appVersion %q, want VERSION %q", c.Metadata.AppVersion, want)
	}
}

func TestChartRequiredValues(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no appId", []string{"set:githubApp.existingSecret=x"}, "githubApp.appId"},
		{"no existingSecret", []string{"set:githubApp.appId=1"}, "githubApp.existingSecret"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := testChartRender(t, tc.args...)
			if err == nil {
				t.Fatal("render succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name %q", err, tc.want)
			}
		})
	}
	if _, err := testChartRender(t); err == nil {
		t.Error("render without any required value succeeded")
	}
}

func TestChartResources(t *testing.T) {
	t.Run("bundled", func(t *testing.T) {
		o := testChartMust(t)
		for _, n := range testChartComponents() {
			if o.deployments[n] == nil {
				t.Errorf("no Deployment %s in %v", n, o.all)
			}
		}
		if len(o.deployments) != 3 {
			t.Errorf("Deployments %v, want exactly the three components", slices.Sorted(maps.Keys(o.deployments)))
		}
		if o.statefulSets["suiro-postgresql"] == nil || len(o.statefulSets) != 1 {
			t.Errorf("StatefulSets %v, want suiro-postgresql", slices.Sorted(maps.Keys(o.statefulSets)))
		}
		if s := o.secrets["suiro-postgresql"]; s == nil {
			t.Error("no Secret suiro-postgresql")
		} else if len(s.Data["password"]) == 0 && s.StringData["password"] == "" {
			t.Error("Secret suiro-postgresql has no password")
		}
		for _, n := range slices.Concat(testChartComponents(), []string{"suiro-postgresql"}) {
			if o.services[n] == nil {
				t.Errorf("no Service %s", n)
			}
		}
		if o.configMaps["suiro-registrations"] == nil {
			t.Error("no ConfigMap suiro-registrations")
		}
		if o.configMaps["suiro-profile"] != nil {
			t.Error("ConfigMap suiro-profile rendered without a cluster profile")
		}
		for _, n := range o.all {
			if strings.Contains(n, "cloud-collector") {
				t.Errorf("%s rendered, there is no cloud-collector", n)
			}
		}
	})

	t.Run("one ServiceAccount per pod", func(t *testing.T) {
		o := testChartMust(t)
		seen := map[string]string{}
		for _, p := range o.pods() {
			sa := p.spec.ServiceAccountName
			if sa == "" || o.serviceAccounts[sa] == nil {
				t.Errorf("pod %s uses ServiceAccount %q that is not rendered", p.name, sa)
				continue
			}
			if other, dup := seen[sa]; dup {
				t.Errorf("pods %s and %s share ServiceAccount %s", p.name, other, sa)
			}
			seen[sa] = p.name
		}
		if len(o.serviceAccounts) != len(o.pods()) {
			t.Errorf("%d ServiceAccounts for %d pods", len(o.serviceAccounts), len(o.pods()))
		}
	})

	t.Run("external", func(t *testing.T) {
		o := testChartMust(t, "set:database.url=postgres://suiro@db.example.org:5432/suiro")
		if len(o.statefulSets) != 0 {
			t.Errorf("StatefulSets %v, want none", slices.Sorted(maps.Keys(o.statefulSets)))
		}
		for _, n := range o.all {
			if strings.Contains(n, "postgresql") {
				t.Errorf("%s rendered with an external database", n)
			}
		}
		if len(o.deployments) != 3 {
			t.Errorf("%d Deployments, want 3", len(o.deployments))
		}
	})

	t.Run("profile", func(t *testing.T) {
		o := testChartMust(t, "yaml:clusterProfile: {cni: calico}")
		cm := o.configMaps["suiro-profile"]
		if cm == nil {
			t.Fatal("no ConfigMap suiro-profile")
		}
		var p model.ClusterProfile
		if err := yaml.UnmarshalStrict([]byte(cm.Data["profile.yaml"]), &p); err != nil || p.CNI != "calico" {
			t.Errorf("profile.yaml = %q (%v), want cni calico", cm.Data["profile.yaml"], err)
		}
	})
}

func TestChartPodSecurity(t *testing.T) {
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"bundled", nil},
		{"external", []string{"set:database.url=postgres://suiro@db.example.org:5432/suiro"}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			o := testChartMust(t, mode.args...)
			for _, p := range o.pods() {
				t.Run(p.name, func(t *testing.T) {
					sa := o.serviceAccounts[p.spec.ServiceAccountName]
					if sa == nil || sa.AutomountServiceAccountToken == nil || *sa.AutomountServiceAccountToken {
						t.Errorf("ServiceAccount %q does not set automountServiceAccountToken false", p.spec.ServiceAccountName)
					}
					if a := p.spec.AutomountServiceAccountToken; a == nil || *a {
						t.Errorf("pod automountServiceAccountToken = %v, want false", a)
					}
					if e := p.spec.EnableServiceLinks; e == nil || *e {
						t.Errorf("enableServiceLinks = %v, want false", e)
					}
					psc := p.spec.SecurityContext
					for _, c := range p.containers() {
						sc := c.SecurityContext
						if sc == nil {
							t.Errorf("container %s has no securityContext", c.Name)
							continue
						}
						nonRoot := (sc.RunAsNonRoot != nil && *sc.RunAsNonRoot) ||
							(sc.RunAsNonRoot == nil && psc != nil && psc.RunAsNonRoot != nil && *psc.RunAsNonRoot)
						if !nonRoot {
							t.Errorf("container %s does not run as non-root", c.Name)
						}
						seccomp := sc.SeccompProfile
						if seccomp == nil && psc != nil {
							seccomp = psc.SeccompProfile
						}
						if seccomp == nil || seccomp.Type != corev1.SeccompProfileTypeRuntimeDefault {
							t.Errorf("container %s seccomp = %v, want RuntimeDefault", c.Name, seccomp)
						}
						if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
							t.Errorf("container %s allowPrivilegeEscalation = %v, want false", c.Name, sc.AllowPrivilegeEscalation)
						}
						if sc.Capabilities == nil || !reflect.DeepEqual(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) {
							t.Errorf("container %s capabilities %v, want drop [ALL]", c.Name, sc.Capabilities)
						}
						if p.name != "suiro-postgresql" && (sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem) {
							t.Errorf("container %s readOnlyRootFilesystem = %v, want true", c.Name, sc.ReadOnlyRootFilesystem)
						}
					}
				})
			}
		})
	}
}

func TestChartNodeSelector(t *testing.T) {
	o := testChartMust(t)
	for _, p := range o.pods() {
		if len(p.spec.NodeSelector) != 0 {
			t.Errorf("pod %s nodeSelector %v by default, want none", p.name, p.spec.NodeSelector)
		}
	}
	o = testChartMust(t, "set:nodeSelector.workload=tool")
	for _, p := range o.pods() {
		if !reflect.DeepEqual(p.spec.NodeSelector, map[string]string{"workload": "tool"}) {
			t.Errorf("pod %s nodeSelector %v, want workload=tool", p.name, p.spec.NodeSelector)
		}
	}
}

func TestChartWorkloadShape(t *testing.T) {
	o := testChartMust(t)
	for _, n := range []string{"suiro-server", "suiro-git-collector"} {
		d := o.deployments[n]
		if d.Spec.Replicas == nil || *d.Spec.Replicas != 1 {
			t.Errorf("%s replicas %v, want 1", n, d.Spec.Replicas)
		}
		if d.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
			t.Errorf("%s strategy %q, want Recreate", n, d.Spec.Strategy.Type)
		}
	}
	commands := map[string]string{
		"suiro-server":        "/usr/local/bin/server",
		"suiro-git-collector": "/usr/local/bin/git-collector",
		"suiro-renderer":      "/usr/local/bin/renderer",
	}
	for n, want := range commands {
		c := o.pod(t, n).main(t)
		if !reflect.DeepEqual(c.Command, []string{want}) {
			t.Errorf("%s command %v, want [%s]", n, c.Command, want)
		}
	}
	for _, d := range o.deployments {
		sel := d.Spec.Selector
		if !testChartSelects(sel, d.Spec.Template.Labels) {
			t.Errorf("%s selector %v does not match its template labels %v", d.Name, sel, d.Spec.Template.Labels)
		}
		for _, other := range o.deployments {
			if other != d && testChartSelects(sel, other.Spec.Template.Labels) {
				t.Errorf("%s selector also matches %s pods", d.Name, other.Name)
			}
		}
	}
}

func TestChartImage(t *testing.T) {
	version := testChartVersion(t)
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tests := []struct {
		name string
		args []string
		want string
		pull corev1.PullPolicy
	}{
		{"default", nil, "suiro:v" + version, corev1.PullIfNotPresent},
		{"tag", []string{"set:image.tag=v9.9.9"}, "suiro:v9.9.9", corev1.PullIfNotPresent},
		{"repository", []string{"set:image.repository=reg.example.org/suiro"}, "reg.example.org/suiro:v" + version, corev1.PullIfNotPresent},
		{"digest", []string{"set:image.digest=" + digest}, "suiro@" + digest, corev1.PullIfNotPresent},
		{"digest wins over tag", []string{"set:image.tag=v9.9.9", "set:image.digest=" + digest}, "suiro@" + digest, corev1.PullIfNotPresent},
		{"pull policy", []string{"set:image.pullPolicy=Never"}, "suiro:v" + version, corev1.PullNever},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := testChartMust(t, tc.args...)
			for _, n := range testChartComponents() {
				c := o.pod(t, n).main(t)
				if c.Image != tc.want || c.ImagePullPolicy != tc.pull {
					t.Errorf("%s image %q pull %q, want %q %q", n, c.Image, c.ImagePullPolicy, tc.want, tc.pull)
				}
			}
		})
	}
}

func TestChartGitHubKey(t *testing.T) {
	for _, tc := range []struct{ name, key string }{{"default key", ""}, {"custom key", "app.pem"}} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{}
			wantKey := "private-key.pem"
			if tc.key != "" {
				args = append(args, "set:githubApp.existingSecretKey="+tc.key)
				wantKey = tc.key
			}
			o := testChartMust(t, args...)
			for _, p := range o.pods() {
				var secretVols []corev1.Volume
				for _, v := range p.spec.Volumes {
					if v.Secret != nil && v.Secret.SecretName == testChartKeyHolder {
						secretVols = append(secretVols, v)
					}
				}
				if p.name != "suiro-git-collector" {
					if len(secretVols) != 0 {
						t.Errorf("pod %s mounts the GitHub App secret", p.name)
					}
					continue
				}
				if len(secretVols) != 1 {
					t.Fatalf("git-collector has %d volumes from %s, want 1", len(secretVols), testChartKeyHolder)
				}
				items := secretVols[0].Secret.Items
				if len(items) != 1 || items[0].Key != wantKey || items[0].Path != "private-key.pem" {
					t.Errorf("secret items %v, want %s -> private-key.pem", items, wantKey)
				}
				c := p.main(t)
				var mounted bool
				for _, m := range c.VolumeMounts {
					if m.Name == secretVols[0].Name && m.MountPath == "/etc/suiro/github-app" && m.SubPath == "" {
						mounted = true
					}
				}
				if !mounted {
					t.Errorf("secret volume not mounted at /etc/suiro/github-app: %v", c.VolumeMounts)
				}
				if got := testChartEnvValue(t, c, "SUIRO_GITHUB_APP_KEY_FILE"); got != "/etc/suiro/github-app/private-key.pem" {
					t.Errorf("SUIRO_GITHUB_APP_KEY_FILE = %q", got)
				}
			}
			for _, p := range o.pods() {
				for _, c := range p.containers() {
					for _, e := range c.Env {
						if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == testChartKeyHolder {
							t.Errorf("env %s of %s reads the GitHub App secret", e.Name, c.Name)
						}
					}
				}
			}
			if strings.Contains(o.raw, "PRIVATE KEY") {
				t.Error("a rendered manifest contains PRIVATE KEY")
			}
		})
	}
}

func TestChartRenderer(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
		env  [2]string
	}{
		{"defaults", nil, "1408Mi", [2]string{"2", "512"}},
		{"lab sizing", []string{"set:renderer.workers=1", "set:renderer.memoryMiB=256"}, "576Mi", [2]string{"1", "256"}},
		{"all values", []string{"set:renderer.workers=3", "set:renderer.memoryMiB=100", "set:renderer.memoryHeadroomMiB=100"}, "592Mi", [2]string{"3", "100"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := testChartMust(t, tc.args...).pod(t, "suiro-renderer")
			c := p.main(t)
			got := c.Resources.Limits[corev1.ResourceMemory]
			if got.Cmp(testChartQty(t, tc.want)) != 0 {
				t.Errorf("memory limit %s, want %s", got.String(), tc.want)
			}
			if v := testChartEnvValue(t, c, "SUIRO_RENDER_WORKERS"); v != tc.env[0] {
				t.Errorf("SUIRO_RENDER_WORKERS = %q, want %q", v, tc.env[0])
			}
			if v := testChartEnvValue(t, c, "SUIRO_RENDER_MEMORY_MIB"); v != tc.env[1] {
				t.Errorf("SUIRO_RENDER_MEMORY_MIB = %q, want %q", v, tc.env[1])
			}
		})
	}

	t.Run("tmp volume", func(t *testing.T) {
		p := testChartMust(t, "set:renderer.tmpSizeLimit=128Mi").pod(t, "suiro-renderer")
		var vol string
		for _, m := range p.main(t).VolumeMounts {
			if m.MountPath == "/tmp" {
				vol = m.Name
			}
		}
		if vol == "" {
			t.Fatal("nothing mounted at /tmp")
		}
		for _, v := range p.spec.Volumes {
			if v.Name == vol {
				if v.EmptyDir == nil {
					t.Fatalf("volume %s is not an emptyDir", vol)
				}
				if l := v.EmptyDir.SizeLimit; l == nil || l.Cmp(testChartQty(t, "128Mi")) != 0 {
					t.Errorf("sizeLimit %v, want 128Mi", l)
				}
			}
		}
	})
}

func TestChartSharedLimits(t *testing.T) {
	tests := []struct {
		name                string
		args                []string
		message, snap, beat string
	}{
		{"defaults", nil, "64", "10000", "1m"},
		{"set", []string{"set:messageLimitMiB=32", "set:snapshotObjectLimit=500", "set:collectorHeartbeat=2m"}, "32", "500", "2m"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := testChartMust(t, tc.args...)
			for _, n := range testChartComponents() {
				c := o.pod(t, n).main(t)
				if v := testChartEnvValue(t, c, "SUIRO_MESSAGE_LIMIT_MIB"); v != tc.message {
					t.Errorf("%s SUIRO_MESSAGE_LIMIT_MIB = %q, want %q", n, v, tc.message)
				}
				if v := testChartEnvValue(t, c, "SUIRO_SNAPSHOT_OBJECT_LIMIT"); v != tc.snap {
					t.Errorf("%s SUIRO_SNAPSHOT_OBJECT_LIMIT = %q, want %q", n, v, tc.snap)
				}
			}
			for _, n := range []string{"suiro-server", "suiro-git-collector"} {
				if v := testChartEnvValue(t, o.pod(t, n).main(t), "SUIRO_COLLECTOR_HEARTBEAT"); v != tc.beat {
					t.Errorf("%s SUIRO_COLLECTOR_HEARTBEAT = %q, want %q", n, v, tc.beat)
				}
			}
		})
	}
}

func TestChartExtraEnv(t *testing.T) {
	o := testChartMust(t, "set:server.env.X_SERVER=a", "set:gitCollector.env.X_GIT=b", "set:renderer.env.X_RENDER=c")
	want := map[string][2]string{
		"suiro-server":        {"X_SERVER", "a"},
		"suiro-git-collector": {"X_GIT", "b"},
		"suiro-renderer":      {"X_RENDER", "c"},
	}
	for n, w := range want {
		env := testChartEnv(o.pod(t, n).main(t))
		if env[w[0]].Value != w[1] {
			t.Errorf("%s env %s = %q, want %q", n, w[0], env[w[0]].Value, w[1])
		}
		for other, ow := range want {
			if other != n {
				if _, leaked := env[ow[0]]; leaked {
					t.Errorf("%s has %s of %s", n, ow[0], other)
				}
			}
		}
	}
}

func TestChartServerEnv(t *testing.T) {
	t.Run("without profile", func(t *testing.T) {
		o := testChartMust(t)
		c := o.pod(t, "suiro-server").main(t)
		for k, v := range map[string]string{
			"SUIRO_HTTP_ADDR":          ":8080",
			"SUIRO_REGISTRATIONS_DIR":  "/etc/suiro/registrations",
			"SUIRO_GIT_COLLECTOR_ADDR": "suiro-git-collector:9090",
		} {
			if got := testChartEnvValue(t, c, k); got != v {
				t.Errorf("%s = %q, want %q", k, got, v)
			}
		}
		if _, ok := testChartEnv(c)["SUIRO_CLUSTER_PROFILE_FILE"]; ok {
			t.Error("SUIRO_CLUSTER_PROFILE_FILE set without a profile")
		}
	})

	t.Run("registrations mounted where the env says", func(t *testing.T) {
		o := testChartMust(t, `yaml:registrations: {environments: [{name: lab}]}`)
		p := o.pod(t, "suiro-server")
		files := o.files(t, p, p.main(t))
		if got := files["/etc/suiro/registrations/environment.lab.yaml"]; got != "suiro-registrations/environment.lab.yaml" {
			t.Errorf("files %v, want environment.lab.yaml from suiro-registrations under /etc/suiro/registrations", files)
		}
	})

	t.Run("with profile", func(t *testing.T) {
		o := testChartMust(t, "yaml:clusterProfile: {cni: calico}")
		p := o.pod(t, "suiro-server")
		c := p.main(t)
		if got := testChartEnvValue(t, c, "SUIRO_CLUSTER_PROFILE_FILE"); got != "/etc/suiro/profile/profile.yaml" {
			t.Errorf("SUIRO_CLUSTER_PROFILE_FILE = %q", got)
		}
		if got := o.files(t, p, c)["/etc/suiro/profile/profile.yaml"]; got != "suiro-profile/profile.yaml" {
			t.Errorf("profile file mounted from %q, want suiro-profile/profile.yaml", got)
		}
	})
}

func testChartRegValues(t *testing.T, envs []model.EnvironmentSpec, apps []model.ApplicationSpec) string {
	t.Helper()
	data, err := yaml.Marshal(map[string]any{"registrations": map[string]any{"environments": envs, "applications": apps}})
	if err != nil {
		t.Fatal(err)
	}
	return "yaml:" + string(data)
}

func testChartApp(team, name, env string) model.ApplicationSpec {
	return model.ApplicationSpec{
		Name: name, Team: team, Environment: env,
		Source: model.ApplicationSource{
			RepoURL: "https://github.com/acme/" + name, Path: "deploy/" + name, TargetRevision: "main", Render: "plain",
		},
		Destination: model.Destination{Namespace: name},
	}
}

func TestChartRegistrations(t *testing.T) {
	helmApp := testChartApp("orders", "orders", "prod")
	helmApp.Source.Render = "helm"
	helmApp.Source.Helm = &model.HelmSource{ValueFiles: []string{"values-prod.yaml"}}
	envs := []model.EnvironmentSpec{
		{Name: "lab", Cluster: &model.ClusterSource{}},
		{Name: "prod", AWS: &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-0abc", ClusterName: "prod"}},
	}
	apps := []model.ApplicationSpec{testChartApp("storefront", "web", "lab"), testChartApp("payments", "payments-api", "prod"), helmApp}

	o := testChartMust(t, testChartRegValues(t, envs, apps))
	cm := o.configMaps["suiro-registrations"]
	if cm == nil {
		t.Fatal("no ConfigMap suiro-registrations")
	}
	wantKeys := []string{
		"application.lab.storefront.web.yaml", "application.prod.orders.orders.yaml", "application.prod.payments.payments-api.yaml",
		"environment.lab.yaml", "environment.prod.yaml",
	}
	if got := slices.Sorted(maps.Keys(cm.Data)); !slices.Equal(got, wantKeys) {
		t.Fatalf("keys %v, want %v", got, wantKeys)
	}
	for k := range cm.Data {
		if strings.Contains(k, "/") {
			t.Errorf("key %q contains /", k)
		}
	}
	for i, env := range envs {
		var f model.EnvironmentFile
		if err := yaml.UnmarshalStrict([]byte(cm.Data["environment."+env.Name+".yaml"]), &f); err != nil {
			t.Fatalf("environment %d: %v", i, err)
		}
		want := model.EnvironmentFile{APIVersion: "suiro/v1", Kind: "Environment", EnvironmentSpec: env}
		if !reflect.DeepEqual(f, want) {
			t.Errorf("environment %s = %+v, want %+v", env.Name, f, want)
		}
	}
	for _, app := range apps {
		key := "application." + app.Environment + "." + app.Team + "." + app.Name + ".yaml"
		var f model.ApplicationFile
		if err := yaml.UnmarshalStrict([]byte(cm.Data[key]), &f); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		want := model.ApplicationFile{APIVersion: "suiro/v1", Kind: "Application", ApplicationSpec: app}
		if !reflect.DeepEqual(f, want) {
			t.Errorf("%s = %+v, want %+v", key, f, want)
		}
	}

	t.Run("same name in different teams", func(t *testing.T) {
		o := testChartMust(t, testChartRegValues(t, envs[:1], []model.ApplicationSpec{testChartApp("a", "web", "lab"), testChartApp("b", "web", "lab")}))
		for _, k := range []string{"application.lab.a.web.yaml", "application.lab.b.web.yaml"} {
			if _, ok := o.configMaps["suiro-registrations"].Data[k]; !ok {
				t.Errorf("missing key %s", k)
			}
		}
	})

	t.Run("duplicate team and name", func(t *testing.T) {
		dup := testChartApp("a", "web", "lab")
		other := dup
		other.Source.Path = "elsewhere"
		_, err := testChartRender(t, slices.Concat(testChartBase, []string{testChartRegValues(t, envs[:1], []model.ApplicationSpec{dup, other})})...)
		if err == nil {
			t.Fatal("render succeeded, want a failure for two applications a/web")
		}
	})

	t.Run("none", func(t *testing.T) {
		o := testChartMust(t)
		if o.configMaps["suiro-registrations"] == nil {
			t.Fatal("no ConfigMap suiro-registrations")
		}
		if n := len(o.configMaps["suiro-registrations"].Data); n != 0 {
			t.Errorf("%d keys without registrations", n)
		}
	})
}

func TestChartChecksumStart(t *testing.T) {
	envLab := []model.EnvironmentSpec{{Name: "lab"}}
	web := testChartApp("storefront", "web", "lab")
	const calico = "yaml:clusterProfile: {cni: calico}"
	sum := func(args ...string) string {
		t.Helper()
		s := testChartMust(t, args...).pod(t, "suiro-server").meta.Annotations["checksum/start"]
		if s == "" {
			t.Fatal("server pod template has no checksum/start annotation")
		}
		return s
	}
	base := sum(testChartRegValues(t, envLab, []model.ApplicationSpec{web}), calico)

	changedApp := web
	changedApp.Source.TargetRevision = "v2"
	prodEnv := []model.EnvironmentSpec{{Name: "lab"}, {Name: "prod"}}
	awsEnv := []model.EnvironmentSpec{{Name: "other", AWS: &model.AWSSource{Region: "r", VPCID: "v"}}}
	tests := []struct {
		name string
		args []string
		same bool
	}{
		{"same input", []string{testChartRegValues(t, envLab, []model.ApplicationSpec{web}), calico}, true},
		{"application added", []string{testChartRegValues(t, envLab, []model.ApplicationSpec{web, testChartApp("a", "b", "lab")}), calico}, true},
		{"application changed", []string{testChartRegValues(t, envLab, []model.ApplicationSpec{changedApp}), calico}, true},
		{"application removed", []string{testChartRegValues(t, envLab, nil), calico}, true},
		{"environment added", []string{testChartRegValues(t, prodEnv, []model.ApplicationSpec{web}), calico}, false},
		{"environment renamed", []string{testChartRegValues(t, awsEnv, []model.ApplicationSpec{web}), calico}, false},
		{"profile changed", []string{testChartRegValues(t, envLab, []model.ApplicationSpec{web}), "yaml:clusterProfile: {cni: cilium}"}, false},
		{"profile removed", []string{testChartRegValues(t, envLab, []model.ApplicationSpec{web})}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sum(tc.args...); (got == base) != tc.same {
				t.Errorf("checksum same = %v, want %v", got == base, tc.same)
			}
		})
	}
}

func TestChartDatabase(t *testing.T) {
	const url = "postgres://suiro@db.example.org:5432/suiro"
	const digest = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	t.Run("bundled", func(t *testing.T) {
		o := testChartMust(t)
		env := testChartEnv(o.pod(t, "suiro-server").main(t))
		if got := env["SUIRO_DATABASE_URL"].Value; got != "postgres://suiro@suiro-postgresql:5432/suiro?sslmode=disable" {
			t.Errorf("SUIRO_DATABASE_URL = %q", got)
		}
		ref := env["PGPASSWORD"].ValueFrom
		if ref == nil || ref.SecretKeyRef == nil || ref.SecretKeyRef.Name != "suiro-postgresql" || ref.SecretKeyRef.Key != "password" {
			t.Errorf("PGPASSWORD = %+v, want secretKeyRef suiro-postgresql/password", env["PGPASSWORD"])
		}
		if env["PGPASSWORD"].Value != "" {
			t.Error("PGPASSWORD carries a value")
		}
		if got := o.secrets["suiro-postgresql"].Annotations["helm.sh/resource-policy"]; got != "keep" {
			t.Errorf("resource-policy annotation %q, want keep", got)
		}
		svc := o.services["suiro-postgresql"]
		if svc == nil || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 5432 {
			t.Fatalf("Service suiro-postgresql = %+v, want port 5432", svc)
		}
		sts := o.statefulSets["suiro-postgresql"]
		c := o.pod(t, "suiro-postgresql").main(t)
		var data string
		for _, m := range c.VolumeMounts {
			if m.MountPath == "/var/lib/postgresql" {
				data = m.Name
			}
		}
		if data == "" {
			t.Fatalf("nothing mounted at /var/lib/postgresql: %v", c.VolumeMounts)
		}
		var claim bool
		for _, vc := range sts.Spec.VolumeClaimTemplates {
			if vc.Name == data {
				claim = true
				if r := vc.Spec.Resources.Requests[corev1.ResourceStorage]; r.Cmp(testChartQty(t, "20Gi")) != 0 {
					t.Errorf("storage %s, want 20Gi", r.String())
				}
				if vc.Spec.StorageClassName != nil {
					t.Errorf("storageClassName %q by default, want unset", *vc.Spec.StorageClassName)
				}
			}
		}
		if !claim {
			t.Errorf("data volume %s is not a volumeClaimTemplate", data)
		}
		if _, ok := testChartEnv(c)["PGDATA"]; ok {
			t.Error("PGDATA is set, want the image default")
		}
		if c.ImagePullPolicy != corev1.PullIfNotPresent {
			t.Errorf("pull policy %q, want IfNotPresent", c.ImagePullPolicy)
		}
	})

	t.Run("bundled settings", func(t *testing.T) {
		o := testChartMust(t, "set:database.bundled.storageClass=fast", "set:database.bundled.size=5Gi",
			"set:database.bundled.image.repository=reg/pg", "set:database.bundled.image.tag=17", "set:database.bundled.image.digest="+digest)
		vc := o.statefulSets["suiro-postgresql"].Spec.VolumeClaimTemplates[0]
		if vc.Spec.StorageClassName == nil || *vc.Spec.StorageClassName != "fast" {
			t.Errorf("storageClassName %v, want fast", vc.Spec.StorageClassName)
		}
		if r := vc.Spec.Resources.Requests[corev1.ResourceStorage]; r.Cmp(testChartQty(t, "5Gi")) != 0 {
			t.Errorf("storage %s, want 5Gi", r.String())
		}
		if got := o.pod(t, "suiro-postgresql").main(t).Image; got != "reg/pg@"+digest {
			t.Errorf("image %q, want reg/pg@%s", got, digest)
		}
	})

	t.Run("external", func(t *testing.T) {
		o := testChartMust(t, "set:database.url="+url)
		env := testChartEnv(o.pod(t, "suiro-server").main(t))
		if got := env["SUIRO_DATABASE_URL"].Value; got != url {
			t.Errorf("SUIRO_DATABASE_URL = %q, want %q", got, url)
		}
		if _, ok := env["PGPASSWORD"]; ok {
			t.Error("PGPASSWORD set without database.passwordSecret.name")
		}
	})

	t.Run("external password", func(t *testing.T) {
		for _, tc := range []struct {
			args []string
			key  string
		}{
			{[]string{"set:database.passwordSecret.name=dbpw"}, "password"},
			{[]string{"set:database.passwordSecret.name=dbpw", "set:database.passwordSecret.key=pw"}, "pw"},
		} {
			o := testChartMust(t, slices.Concat([]string{"set:database.url=" + url}, tc.args)...)
			ref := testChartEnv(o.pod(t, "suiro-server").main(t))["PGPASSWORD"].ValueFrom
			if ref == nil || ref.SecretKeyRef == nil || ref.SecretKeyRef.Name != "dbpw" || ref.SecretKeyRef.Key != tc.key {
				t.Errorf("PGPASSWORD = %+v, want secretKeyRef dbpw/%s", ref, tc.key)
			}
		}
	})
}

func TestChartProbes(t *testing.T) {
	o := testChartMust(t)
	s := o.pod(t, "suiro-server").main(t)
	if r := s.ReadinessProbe; r == nil || r.HTTPGet == nil || r.HTTPGet.Path != "/readyz" || testChartResolvePort(t, s, r.HTTPGet.Port) != 8080 {
		t.Errorf("server readiness %+v, want httpGet /readyz on http", r)
	}
	if l := s.LivenessProbe; l == nil || l.HTTPGet == nil || l.HTTPGet.Path != "/livez" || testChartResolvePort(t, s, l.HTTPGet.Port) != 8080 {
		t.Errorf("server liveness %+v, want httpGet /livez on http", l)
	}
	for _, n := range []string{"suiro-git-collector", "suiro-renderer"} {
		c := o.pod(t, n).main(t)
		for kind, pr := range map[string]*corev1.Probe{"readiness": c.ReadinessProbe, "liveness": c.LivenessProbe} {
			if pr == nil || pr.GRPC == nil || pr.GRPC.Port != 9090 {
				t.Errorf("%s %s probe %+v, want grpc on 9090", n, kind, pr)
			}
		}
	}
}

func TestChartServerProbeTimings(t *testing.T) {
	s := testChartMust(t).pod(t, "suiro-server").main(t)
	tests := []struct {
		name                       string
		probe                      *corev1.Probe
		period, timeout, threshold int32
	}{
		// The server's own database check ends after 2s.
		{"readiness", s.ReadinessProbe, 10, 3, 3},
		{"liveness", s.LivenessProbe, 10, 5, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.probe
			if p == nil || p.PeriodSeconds != tc.period || p.TimeoutSeconds != tc.timeout || p.FailureThreshold != tc.threshold {
				t.Errorf("probe %+v, want period %d, timeout %d, failureThreshold %d", p, tc.period, tc.timeout, tc.threshold)
			}
		})
	}
	if p := s.StartupProbe; p == nil || p.TCPSocket == nil || p.PeriodSeconds != 2 || p.FailureThreshold != 30 {
		t.Errorf("startup probe %+v, want tcpSocket every 2s, 30 times", p)
	}
}

func TestChartServices(t *testing.T) {
	o := testChartMust(t)
	want := map[string]struct {
		name string
		port int32
	}{"suiro-server": {"http", 8080}, "suiro-git-collector": {"grpc", 9090}, "suiro-renderer": {"grpc", 9090}}
	for n, w := range want {
		svc := o.services[n]
		if svc == nil || len(svc.Spec.Ports) != 1 {
			t.Fatalf("Service %s = %+v, want one port", n, svc)
		}
		sp := svc.Spec.Ports[0]
		if sp.Name != w.name || sp.Port != w.port {
			t.Errorf("%s port %s/%d, want %s/%d", n, sp.Name, sp.Port, w.name, w.port)
		}
		if sp.TargetPort != (intstr.IntOrString{}) {
			if target := testChartResolvePort(t, o.pod(t, n).main(t), sp.TargetPort); target != int(w.port) {
				t.Errorf("%s targetPort resolves to %d, want %d", n, target, w.port)
			}
		}
		if len(svc.Spec.Selector) == 0 {
			t.Fatalf("Service %s has no selector", n)
		}
		for _, other := range o.pods() {
			matches := testChartSelects(&metav1.LabelSelector{MatchLabels: svc.Spec.Selector}, other.meta.Labels)
			if matches != (other.name == n) {
				t.Errorf("Service %s selects pod %s = %v", n, other.name, matches)
			}
		}
	}
}

// testChartPeerName names a peer: one of the given named peers, "any" for an
// open address range, a pod name for a same-namespace pod selector.
func testChartPeerName(o *testChartObjs, peer networkingv1.NetworkPolicyPeer, named map[string]networkingv1.NetworkPolicyPeer) string {
	for n, p := range named {
		if reflect.DeepEqual(peer, p) {
			return n
		}
	}
	if b := peer.IPBlock; b != nil && peer.NamespaceSelector == nil && peer.PodSelector == nil && (b.CIDR == "0.0.0.0/0" || b.CIDR == "::/0") && len(b.Except) == 0 {
		return "any"
	}
	if peer.PodSelector != nil && peer.NamespaceSelector == nil && peer.IPBlock == nil {
		var hit []string
		for _, p := range o.pods() {
			if testChartSelects(peer.PodSelector, p.meta.Labels) {
				hit = append(hit, p.name)
			}
		}
		if len(hit) == 1 {
			return hit[0]
		}
		return fmt.Sprintf("pods%v", hit)
	}
	return fmt.Sprintf("other%+v", peer)
}

func testChartPorts(ports []networkingv1.NetworkPolicyPort) []string {
	var out []string
	for _, p := range ports {
		proto := corev1.ProtocolTCP
		if p.Protocol != nil {
			proto = *p.Protocol
		}
		num := "all"
		if p.Port != nil {
			num = p.Port.String()
		}
		if p.EndPort != nil {
			num += fmt.Sprintf("-%d", *p.EndPort)
		}
		out = append(out, fmt.Sprintf("%s/%s", proto, num))
	}
	return out
}

// testChartGrants flattens rules into sorted "peer PROTO/port" strings; a rule
// without peers or ports allows "any" peer or "all" ports.
func testChartGrants(o *testChartObjs, peers [][]networkingv1.NetworkPolicyPeer, ports [][]networkingv1.NetworkPolicyPort, named map[string]networkingv1.NetworkPolicyPeer) []string {
	var out []string
	for i := range peers {
		names := []string{"any"}
		if len(peers[i]) > 0 {
			names = nil
			for _, p := range peers[i] {
				names = append(names, testChartPeerName(o, p, named))
			}
		}
		ps := testChartPorts(ports[i])
		if len(ps) == 0 {
			ps = []string{"all"}
		}
		for _, n := range names {
			for _, p := range ps {
				out = append(out, n+" "+p)
			}
		}
	}
	slices.Sort(out)
	return out
}

func testChartIngressGrants(o *testChartObjs, rules []networkingv1.NetworkPolicyIngressRule, named map[string]networkingv1.NetworkPolicyPeer) []string {
	var peers [][]networkingv1.NetworkPolicyPeer
	var ports [][]networkingv1.NetworkPolicyPort
	for _, r := range rules {
		peers = append(peers, r.From)
		ports = append(ports, r.Ports)
	}
	return testChartGrants(o, peers, ports, named)
}

func testChartEgressGrants(o *testChartObjs, rules []networkingv1.NetworkPolicyEgressRule, named map[string]networkingv1.NetworkPolicyPeer) []string {
	var peers [][]networkingv1.NetworkPolicyPeer
	var ports [][]networkingv1.NetworkPolicyPort
	for _, r := range rules {
		peers = append(peers, r.To)
		ports = append(ports, r.Ports)
	}
	return testChartGrants(o, peers, ports, named)
}

// testChartPolicyOf returns the one policy that selects exactly the pods of
// component n and has both policy types.
func testChartPolicyOf(t *testing.T, o *testChartObjs, n string) *networkingv1.NetworkPolicy {
	t.Helper()
	var found []*networkingv1.NetworkPolicy
	for _, np := range o.policies {
		var hit []string
		for _, p := range o.pods() {
			if testChartSelects(&np.Spec.PodSelector, p.meta.Labels) {
				hit = append(hit, p.name)
			}
		}
		if len(hit) == 1 && hit[0] == n {
			found = append(found, np)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d NetworkPolicies select only %s, want 1 (policies: %v)", len(found), n, slices.Sorted(maps.Keys(o.policies)))
	}
	np := found[0]
	if want := []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}; !slices.Equal(np.Spec.PolicyTypes, want) {
		t.Errorf("%s policyTypes %v, want [Ingress Egress]", np.Name, np.Spec.PolicyTypes)
	}
	return np
}

func TestChartNetworkPolicies(t *testing.T) {
	dnsPeer := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"dns": "here"}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "dns"}},
	}
	edgePeer := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"edge": "ns"}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"edge": "pod"}},
	}
	named := map[string]networkingv1.NetworkPolicyPeer{"dns": dnsPeer, "edge": edgePeer}
	const dns = "yaml:networkPolicy: {dnsTo: [{namespaceSelector: {matchLabels: {dns: here}}, podSelector: {matchLabels: {app: dns}}}]}"
	const edge = "yaml:networkPolicy: {serverIngressFrom: [{namespaceSelector: {matchLabels: {edge: ns}}, podSelector: {matchLabels: {edge: pod}}}]}"
	const ext = "set:database.url=postgres://suiro@db.example.org:5432/suiro"

	tests := []struct {
		name    string
		args    []string
		pod     string
		ingress []string
		egress  []string
	}{
		{"renderer", []string{dns}, "suiro-renderer", []string{"suiro-git-collector TCP/9090"}, nil},
		{"git-collector", []string{dns}, "suiro-git-collector",
			[]string{"suiro-server TCP/9090"},
			[]string{"any TCP/443", "dns TCP/53", "dns UDP/53", "suiro-renderer TCP/9090"}},
		{"server bundled", []string{dns, edge}, "suiro-server",
			[]string{"edge TCP/8080"},
			[]string{"dns TCP/53", "dns UDP/53", "suiro-git-collector TCP/9090", "suiro-postgresql TCP/5432"}},
		{"server bundled no allow-list", []string{dns}, "suiro-server",
			nil,
			[]string{"dns TCP/53", "dns UDP/53", "suiro-git-collector TCP/9090", "suiro-postgresql TCP/5432"}},
		{"server external", []string{dns, edge, ext}, "suiro-server",
			[]string{"edge TCP/8080"},
			[]string{"any TCP/5432", "dns TCP/53", "dns UDP/53", "suiro-git-collector TCP/9090"}},
		{"postgresql", []string{dns}, "suiro-postgresql", []string{"suiro-server TCP/5432"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := testChartMust(t, tc.args...)
			np := testChartPolicyOf(t, o, tc.pod)
			if got := testChartIngressGrants(o, np.Spec.Ingress, named); !slices.Equal(got, tc.ingress) {
				t.Errorf("ingress %v, want %v", got, tc.ingress)
			}
			if got := testChartEgressGrants(o, np.Spec.Egress, named); !slices.Equal(got, tc.egress) {
				t.Errorf("egress %v, want %v", got, tc.egress)
			}
		})
	}

	t.Run("renderer has one ingress rule and no egress rule", func(t *testing.T) {
		np := testChartPolicyOf(t, testChartMust(t), "suiro-renderer")
		if len(np.Spec.Ingress) != 1 || len(np.Spec.Egress) != 0 {
			t.Errorf("%d ingress, %d egress rules, want 1 and 0", len(np.Spec.Ingress), len(np.Spec.Egress))
		}
	})

	t.Run("one policy per pod", func(t *testing.T) {
		o := testChartMust(t)
		if len(o.policies) != len(o.pods()) {
			t.Errorf("%d NetworkPolicies for %d pods: %v", len(o.policies), len(o.pods()), slices.Sorted(maps.Keys(o.policies)))
		}
	})

	t.Run("external has no postgresql policy", func(t *testing.T) {
		o := testChartMust(t, ext)
		if len(o.policies) != 3 {
			t.Errorf("%d NetworkPolicies, want 3: %v", len(o.policies), slices.Sorted(maps.Keys(o.policies)))
		}
		for n := range o.policies {
			if strings.Contains(n, "postgresql") {
				t.Errorf("policy %s rendered with an external database", n)
			}
		}
	})

	t.Run("default dnsTo is kube-dns", func(t *testing.T) {
		np := testChartPolicyOf(t, testChartMust(t), "suiro-git-collector")
		want := networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
		}
		var found bool
		for _, r := range np.Spec.Egress {
			if slices.Contains(testChartPorts(r.Ports), "UDP/53") && len(r.To) == 1 && reflect.DeepEqual(r.To[0], want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no DNS rule to kube-dns in %+v", np.Spec.Egress)
		}
	})

	t.Run("disabled", func(t *testing.T) {
		o := testChartMust(t, "set:networkPolicy.enabled=false")
		if len(o.policies) != 0 {
			t.Errorf("NetworkPolicies %v rendered while disabled", slices.Sorted(maps.Keys(o.policies)))
		}
	})
}

func TestChartIngress(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		if o := testChartMust(t); len(o.ingresses) != 0 {
			t.Errorf("Ingress %v rendered by default", slices.Sorted(maps.Keys(o.ingresses)))
		}
	})

	check := func(t *testing.T, ing *networkingv1.Ingress) {
		t.Helper()
		if len(ing.Spec.Rules) != 1 || ing.Spec.Rules[0].Host != "suiro.example.org" || ing.Spec.Rules[0].HTTP == nil {
			t.Fatalf("rules %+v, want one for suiro.example.org", ing.Spec.Rules)
		}
		paths := ing.Spec.Rules[0].HTTP.Paths
		if len(paths) != 1 {
			t.Fatalf("%d paths, want 1", len(paths))
		}
		p := paths[0]
		if p.Path != "/" || p.PathType == nil || *p.PathType != networkingv1.PathTypePrefix {
			t.Errorf("path %q type %v, want / Prefix", p.Path, p.PathType)
		}
		svc := p.Backend.Service
		if svc == nil || svc.Name != "suiro-server" || svc.Port.Name != "http" {
			t.Errorf("backend %+v, want service suiro-server port http", p.Backend)
		}
	}

	t.Run("without tls", func(t *testing.T) {
		o := testChartMust(t, "set:ingress.enabled=true", "set:ingress.host=suiro.example.org", "set:ingress.className=traefik",
			"set:ingress.annotations.example\\.org/x=y")
		if len(o.ingresses) != 1 {
			t.Fatalf("%d Ingresses, want 1", len(o.ingresses))
		}
		for _, ing := range o.ingresses {
			check(t, ing)
			if ing.Spec.IngressClassName == nil || *ing.Spec.IngressClassName != "traefik" {
				t.Errorf("class %v, want traefik", ing.Spec.IngressClassName)
			}
			if len(ing.Spec.TLS) != 0 {
				t.Errorf("tls %v, want none", ing.Spec.TLS)
			}
			if ing.Annotations["example.org/x"] != "y" {
				t.Errorf("annotations %v, want example.org/x=y", ing.Annotations)
			}
		}
	})

	t.Run("with tls and no class", func(t *testing.T) {
		o := testChartMust(t, "set:ingress.enabled=true", "set:ingress.host=suiro.example.org", "set:ingress.tls.secretName=suiro-tls")
		if len(o.ingresses) != 1 {
			t.Fatalf("%d Ingresses, want 1", len(o.ingresses))
		}
		for _, ing := range o.ingresses {
			check(t, ing)
			if ing.Spec.IngressClassName != nil && *ing.Spec.IngressClassName != "" {
				t.Errorf("class %q, want none", *ing.Spec.IngressClassName)
			}
			if len(ing.Spec.TLS) != 1 || ing.Spec.TLS[0].SecretName != "suiro-tls" || !slices.Equal(ing.Spec.TLS[0].Hosts, []string{"suiro.example.org"}) {
				t.Errorf("tls %+v, want suiro-tls for suiro.example.org", ing.Spec.TLS)
			}
		}
	})
}

func TestChartDefaultsExposeNothing(t *testing.T) {
	o := testChartMust(t)
	if len(o.ingresses) != 0 {
		t.Error("an Ingress is rendered by default")
	}
	np := testChartPolicyOf(t, o, "suiro-server")
	if len(np.Spec.Ingress) != 0 {
		t.Errorf("server ingress rules %+v by default, want none", np.Spec.Ingress)
	}
	for n, s := range o.services {
		if s.Spec.Type != "" && s.Spec.Type != corev1.ServiceTypeClusterIP {
			t.Errorf("Service %s type %s, want ClusterIP", n, s.Spec.Type)
		}
	}
}

func TestChartNoKeyMaterial(t *testing.T) {
	for name, args := range map[string][]string{
		"default":  nil,
		"external": {"set:database.url=postgres://suiro@db.example.org:5432/suiro"},
		"lab":      {testChartLabValues()},
	} {
		t.Run(name, func(t *testing.T) {
			if o := testChartMust(t, args...); strings.Contains(o.raw, "PRIVATE KEY") {
				t.Error("a rendered manifest contains PRIVATE KEY")
			}
		})
	}
}

func TestChartLabValues(t *testing.T) {
	o, err := testChartRender(t, testChartLabValues(), "set:githubApp.appId=1")
	if err != nil {
		t.Fatal(err)
	}
	if len(o.pods()) != 4 {
		t.Fatalf("%d pods, want 4", len(o.pods()))
	}
	for _, p := range o.pods() {
		if !reflect.DeepEqual(p.spec.NodeSelector, map[string]string{"workload": "tool"}) {
			t.Errorf("pod %s nodeSelector %v, want workload=tool", p.name, p.spec.NodeSelector)
		}
		for _, c := range p.containers() {
			want := corev1.PullNever
			if p.name == "suiro-postgresql" {
				want = corev1.PullIfNotPresent
			}
			if c.ImagePullPolicy != want {
				t.Errorf("%s container %s pull policy %q, want %q", p.name, c.Name, c.ImagePullPolicy, want)
			}
		}
	}

	np := testChartPolicyOf(t, o, "suiro-server")
	traefik := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "traefik"}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "traefik"}},
	}
	if got := testChartIngressGrants(o, np.Spec.Ingress, map[string]networkingv1.NetworkPolicyPeer{"traefik": traefik}); !slices.Equal(got, []string{"traefik TCP/8080"}) {
		t.Errorf("server ingress %v, want traefik on TCP/8080", got)
	}

	if len(o.ingresses) != 1 {
		t.Fatalf("%d Ingresses, want 1", len(o.ingresses))
	}
	for _, ing := range o.ingresses {
		if len(ing.Spec.Rules) != 1 || ing.Spec.Rules[0].Host != "suiro.lab" {
			t.Errorf("ingress rules %+v, want host suiro.lab", ing.Spec.Rules)
		}
		if ing.Spec.IngressClassName == nil || *ing.Spec.IngressClassName != "traefik" {
			t.Errorf("ingress class %v, want traefik", ing.Spec.IngressClassName)
		}
	}

	r := o.pod(t, "suiro-renderer").main(t)
	if m := r.Resources.Limits[corev1.ResourceMemory]; m.Cmp(testChartQty(t, "576Mi")) != 0 {
		t.Errorf("renderer memory limit %s, want 576Mi", m.String())
	}

	cm := o.configMaps["suiro-registrations"]
	if cm == nil {
		t.Fatal("no registrations ConfigMap")
	}
	wantKeys := []string{
		"application.lab.finance.ledger.yaml", "application.lab.orders.orders.yaml", "application.lab.payments.payments-api.yaml",
		"application.lab.storefront.web.yaml", "environment.lab.yaml",
	}
	if got := slices.Sorted(maps.Keys(cm.Data)); !slices.Equal(got, wantKeys) {
		t.Errorf("registration keys %v, want %v", got, wantKeys)
	}

	prof := o.configMaps["suiro-profile"]
	if prof == nil {
		t.Fatal("no profile ConfigMap")
	}
	var p model.ClusterProfile
	if err := yaml.UnmarshalStrict([]byte(prof.Data["profile.yaml"]), &p); err != nil {
		t.Fatal(err)
	}
	if p.CNI != "calico" || p.NetworkPolicyEnforcement != model.ToggleOn || !slices.Equal(p.PodCIDRs, []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")}) {
		t.Errorf("profile %+v, want calico, enforcement on, pod CIDR 10.244.0.0/16", p)
	}
}

// TestChartIntegerValues loads values as a values file does, where YAML numbers
// are floats and large ones must not render in exponent form.
func TestChartIntegerValues(t *testing.T) {
	for _, form := range []struct{ name, q string }{{"number", ""}, {"string", "\""}} {
		t.Run(form.name, func(t *testing.T) {
			q := form.q
			doc := "githubApp:\n  appId: " + q + "1234567" + q + "\n" +
				"messageLimitMiB: " + q + "1234567" + q + "\n" +
				"snapshotObjectLimit: " + q + "20000000" + q + "\n" +
				"renderer:\n  workers: " + q + "3" + q + "\n  memoryMiB: " + q + "1000000" + q + "\n  memoryHeadroomMiB: " + q + "100" + q + "\n"
			o := testChartMust(t, "yaml:"+doc)
			if v := testChartEnvValue(t, o.pod(t, "suiro-git-collector").main(t), "SUIRO_GITHUB_APP_ID"); v != "1234567" {
				t.Errorf("SUIRO_GITHUB_APP_ID = %q, want 1234567", v)
			}
			for _, n := range testChartComponents() {
				c := o.pod(t, n).main(t)
				if v := testChartEnvValue(t, c, "SUIRO_MESSAGE_LIMIT_MIB"); v != "1234567" {
					t.Errorf("%s SUIRO_MESSAGE_LIMIT_MIB = %q, want 1234567", n, v)
				}
				if v := testChartEnvValue(t, c, "SUIRO_SNAPSHOT_OBJECT_LIMIT"); v != "20000000" {
					t.Errorf("%s SUIRO_SNAPSHOT_OBJECT_LIMIT = %q, want 20000000", n, v)
				}
			}
			c := o.pod(t, "suiro-renderer").main(t)
			if v := testChartEnvValue(t, c, "SUIRO_RENDER_WORKERS"); v != "3" {
				t.Errorf("SUIRO_RENDER_WORKERS = %q, want 3", v)
			}
			if v := testChartEnvValue(t, c, "SUIRO_RENDER_MEMORY_MIB"); v != "1000000" {
				t.Errorf("SUIRO_RENDER_MEMORY_MIB = %q, want 1000000", v)
			}
			// 3 × (1000000 + 64) + 100
			got := c.Resources.Limits[corev1.ResourceMemory]
			if got.Cmp(testChartQty(t, "3000292Mi")) != 0 {
				t.Errorf("memory limit %s, want 3000292Mi", got.String())
			}
		})
	}
}

// TestChartIntegerValuesRejected pins that the error names the value's key and
// what it got. How a null is spelled is not fixed, so only its key is checked.
func TestChartIntegerValuesRejected(t *testing.T) {
	for _, tc := range []struct{ name, doc, key, got string }{
		{"appId", "githubApp:\n  appId: Iv1.abc\n", "githubApp.appId", "Iv1.abc"},
		{"messageLimitMiB", "messageLimitMiB: 64MiB\n", "messageLimitMiB", "64MiB"},
		{"renderer.workers", "renderer:\n  workers: 2.5\n", "renderer.workers", "2.5"},
		{"null", "messageLimitMiB: null\n", "messageLimitMiB", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := testChartRender(t, slices.Concat(testChartBase, []string{"yaml:" + tc.doc})...)
			if err == nil {
				t.Fatalf("render with %q succeeded, want an error naming %s", tc.doc, tc.key)
			}
			for _, want := range []string{tc.key, tc.got} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestChartPostgresStartupProbe(t *testing.T) {
	c := testChartMust(t).pod(t, "suiro-postgresql").main(t)
	l, s := c.LivenessProbe, c.StartupProbe
	if l == nil || l.Exec == nil {
		t.Fatalf("liveness probe %+v, want exec", l)
	}
	if s == nil || s.Exec == nil {
		t.Fatalf("startupProbe %+v, want exec", s)
	}
	if !slices.Equal(s.Exec.Command, l.Exec.Command) {
		t.Errorf("startup command %v, want the liveness command %v", s.Exec.Command, l.Exec.Command)
	}
	if s.PeriodSeconds != 5 || s.FailureThreshold != 60 {
		t.Errorf("startup period %d failureThreshold %d, want 5 and 60", s.PeriodSeconds, s.FailureThreshold)
	}
}

// testChartCluster answers the chart's lookup calls from a fixed set of objects.
type testChartCluster struct{ client dynamic.Interface }

func (c testChartCluster) GetClientFor(apiVersion, kind string) (dynamic.NamespaceableResourceInterface, bool, error) {
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return nil, false, err
	}
	return c.client.Resource(gv.WithResource(strings.ToLower(kind) + "s")), true, nil
}

func TestChartDatabaseVolumeThere(t *testing.T) {
	storage := func(size string) map[string]any {
		return map[string]any{"resources": map[string]any{"requests": map[string]any{"storage": size}}}
	}
	object := func(apiVersion, kind, name string, spec map[string]any) runtime.Object {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": apiVersion, "kind": kind,
			"metadata": map[string]any{"name": name, "namespace": "suiro"},
			"spec":     spec,
		}}
	}
	sts := func(size string) runtime.Object {
		return object("apps/v1", "StatefulSet", "suiro-postgresql",
			map[string]any{"volumeClaimTemplates": []any{map[string]any{"spec": storage(size)}}})
	}
	claim := func(size string) runtime.Object {
		return object("v1", "PersistentVolumeClaim", "data-suiro-postgresql-0", storage(size))
	}
	for name, c := range map[string]struct {
		there []runtime.Object
		set   string
		want  string
		note  bool
	}{
		"nothing":                      {nil, "20Gi", "20Gi", false},
		"a kept claim":                 {[]runtime.Object{claim("1Gi")}, "20Gi", "1Gi", true},
		"a smaller size than the kept": {[]runtime.Object{claim("20Gi")}, "1Gi", "20Gi", true},
		"a StatefulSet over its claim": {[]runtime.Object{sts("1Gi"), claim("5Gi")}, "5Gi", "1Gi", true},
		"the size there":               {[]runtime.Object{sts("20Gi"), claim("20Gi")}, "20Gi", "20Gi", false},
	} {
		t.Run(name, func(t *testing.T) {
			ch, values, err := testChartValues(t, append(slices.Clone(testChartBase), "set:database.bundled.size="+c.set)...)
			if err != nil {
				t.Fatal(err)
			}
			client := fake.NewSimpleDynamicClient(runtime.NewScheme(), c.there...)
			out, err := engine.RenderWithClientProvider(ch, values, testChartCluster{client})
			if err != nil {
				t.Fatal(err)
			}
			got := testChartParse(t, out).statefulSets["suiro-postgresql"].
				Spec.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage]
			if got.Cmp(testChartQty(t, c.want)) != 0 {
				t.Errorf("storage %s, want %s", got.String(), c.want)
			}
			notes := out["suiro/templates/NOTES.txt"]
			note := fmt.Sprintf("The database volume keeps its installed size, %s; database.bundled.size is %s.", c.want, c.set)
			if strings.Contains(notes, "The database volume") != c.note || c.note && !strings.Contains(notes, note) {
				t.Errorf("want note %t %q, got notes:\n%s", c.note, note, notes)
			}
		})
	}
}
