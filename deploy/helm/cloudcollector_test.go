package helm

// The chart with cloud-collector (criteria 41-45).

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"helm.sh/helm/v4/pkg/chart/common"
	commonutil "helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/engine"
	"helm.sh/helm/v4/pkg/strvals"
)

const (
	wantCloud        = "suiro-cloud-collector"
	testCloudOn      = "set:cloudCollector.enabled=true"
	testCloudRoles   = "set:cloudCollector.awsRoles.existingSecret=team-aws-roles"
	testCloudRegion  = "set:cloudCollector.awsRegion=eu-central-1"
	testCloudExtDB   = "set:database.url=postgres://suiro@db.example.org:5432/suiro"
	wantCloudRoleEnv = "SUIRO_AWS_ROLES_FILE"
)

// testCloudRBAC decodes the cluster roles and bindings of a render.
func testCloudRBAC(t *testing.T, o *testChartObjs) (roles []rbacv1.ClusterRole, bindings []rbacv1.ClusterRoleBinding) {
	t.Helper()
	for _, doc := range strings.Split(o.raw, "\n---\n") {
		var meta metav1.TypeMeta
		if err := yaml.Unmarshal([]byte(doc), &meta); err != nil {
			t.Fatal(err)
		}
		switch meta.Kind {
		case "ClusterRole":
			var r rbacv1.ClusterRole
			if err := yaml.UnmarshalStrict([]byte(doc), &r); err != nil {
				t.Fatal(err)
			}
			roles = append(roles, r)
		case "ClusterRoleBinding":
			var b rbacv1.ClusterRoleBinding
			if err := yaml.UnmarshalStrict([]byte(doc), &b); err != nil {
				t.Fatal(err)
			}
			bindings = append(bindings, b)
		}
	}
	return roles, bindings
}

// Criterion 41.
func TestChartCloudCollectorOffByDefault(t *testing.T) {
	for name, args := range map[string][]string{
		"default":  nil,
		"external": {testCloudExtDB},
		"lab":      {testChartLabValues()},
		"disabled": {"set:cloudCollector.enabled=false"},
	} {
		t.Run(name, func(t *testing.T) {
			o := testChartMust(t, args...)
			for _, n := range o.all {
				if strings.Contains(n, "cloud-collector") || strings.HasPrefix(n, "ClusterRole") {
					t.Errorf("%s rendered with the collector off", n)
				}
			}
			server := o.pod(t, "suiro-server").main(t)
			for _, k := range []string{"SUIRO_CLOUD_COLLECTOR_ADDR", "SUIRO_READ_STALE_AFTER"} {
				if _, ok := testChartEnv(server)[k]; ok {
					t.Errorf("server has %s with the collector off", k)
				}
			}
		})
	}

	t.Run("its other values change nothing", func(t *testing.T) {
		base := testChartMust(t, testCloudExtDB).raw
		got := testChartMust(t, testCloudExtDB, testCloudRoles, testCloudRegion,
			"set:cloudCollector.pollInterval=10m", "set:cloudCollector.staleAfter=3h",
			"set:cloudCollector.env.X_CLOUD=d", "set:networkPolicy.kubernetesAPIPort=443").raw
		if got != base {
			t.Errorf("the render changed although the collector is off:\n%s", got)
		}
	})
}

// Criterion 42.
func TestChartCloudCollectorObjects(t *testing.T) {
	o := testChartMust(t, testCloudOn)
	if o.deployments[wantCloud] == nil || len(o.deployments) != 4 {
		t.Fatalf("Deployments %v, want the three and %s", slices.Sorted(maps.Keys(o.deployments)), wantCloud)
	}
	if o.services[wantCloud] == nil || o.serviceAccounts[wantCloud] == nil || o.policies[wantCloud] == nil {
		t.Errorf("want Service, ServiceAccount and NetworkPolicy %s in %v", wantCloud, o.all)
	}
	svc := o.services[wantCloud]
	if svc != nil {
		if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Name != "grpc" || svc.Spec.Ports[0].Port != 9090 {
			t.Errorf("Service ports %+v, want grpc 9090", svc.Spec.Ports)
		}
		for _, p := range o.pods() {
			if got := testChartSelects(&metav1.LabelSelector{MatchLabels: svc.Spec.Selector}, p.meta.Labels); got != (p.name == wantCloud) {
				t.Errorf("Service %s selects pod %s = %v", wantCloud, p.name, got)
			}
		}
	}
	d := o.deployments[wantCloud]
	for _, other := range o.deployments {
		if other != d && (testChartSelects(d.Spec.Selector, other.Spec.Template.Labels) || testChartSelects(other.Spec.Selector, d.Spec.Template.Labels)) {
			t.Errorf("selectors of %s and %s overlap", wantCloud, other.Name)
		}
	}

	c := o.pod(t, wantCloud).main(t)
	if !reflect.DeepEqual(c.Command, []string{"/usr/local/bin/cloud-collector"}) {
		t.Errorf("command %v", c.Command)
	}
	for kind, pr := range map[string]*corev1.Probe{"readiness": c.ReadinessProbe, "liveness": c.LivenessProbe} {
		if pr == nil || pr.GRPC == nil || pr.GRPC.Port != 9090 {
			t.Errorf("%s probe %+v, want grpc on 9090", kind, pr)
		}
	}
	for name, want := range map[string]struct{ got, want string }{
		"cpu request":    {c.Resources.Requests.Cpu().String(), "50m"},
		"memory request": {c.Resources.Requests.Memory().String(), "64Mi"},
		"memory limit":   {c.Resources.Limits.Memory().String(), "512Mi"},
	} {
		if want.got != want.want {
			t.Errorf("%s = %s, want %s", name, want.got, want.want)
		}
	}
}

func TestChartCloudCollectorClusterRole(t *testing.T) {
	for _, namespace := range []string{"suiro", "platform"} {
		t.Run(namespace, func(t *testing.T) {
			o := testCloudRenderIn(t, namespace, testCloudOn)
			roles, bindings := testCloudRBAC(t, o)
			if len(roles) != 1 || len(bindings) != 1 {
				t.Fatalf("%d ClusterRoles and %d bindings, want one each", len(roles), len(bindings))
			}
			// The fullname of release suiro is suiro in every namespace.
			want := namespace + "-suiro-cloud-collector"
			role, binding := roles[0], bindings[0]
			if role.Name != want || binding.Name != want {
				t.Errorf("names %q and %q, want %q", role.Name, binding.Name, want)
			}
			if role.AggregationRule != nil || len(role.Rules) != 1 {
				t.Fatalf("rules %+v, want exactly one", role.Rules)
			}
			r := role.Rules[0]
			verbs := slices.Sorted(slices.Values(r.Verbs))
			if !slices.Equal(r.APIGroups, []string{""}) || !slices.Equal(r.Resources, []string{"namespaces"}) ||
				!slices.Equal(verbs, []string{"list", "watch"}) || len(r.ResourceNames) != 0 || len(r.NonResourceURLs) != 0 {
				t.Errorf("rule %+v, want list and watch on namespaces", r)
			}
			if binding.RoleRef != (rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: want}) {
				t.Errorf("roleRef %+v", binding.RoleRef)
			}
			subjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: wantCloud, Namespace: namespace}}
			if !reflect.DeepEqual(binding.Subjects, subjects) {
				t.Errorf("subjects %+v, want %+v", binding.Subjects, subjects)
			}
		})
	}
}

// testCloudRenderIn is testChartMust into another namespace.
func testCloudRenderIn(t *testing.T, namespace string, args ...string) *testChartObjs {
	t.Helper()
	c, err := loader.LoadDir(testChartDir)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]any{}
	for _, a := range slices.Concat(testChartBase, args) {
		_, v, _ := strings.Cut(a, ":")
		if err := strvals.ParseInto(v, values); err != nil {
			t.Fatal(err)
		}
	}
	caps := common.DefaultCapabilities.Copy()
	version, err := common.ParseKubeVersion("v1.37.0")
	if err != nil {
		t.Fatal(err)
	}
	caps.KubeVersion = *version
	top, err := commonutil.ToRenderValuesWithSchemaValidation(c, values, common.ReleaseOptions{
		Name: "suiro", Namespace: namespace, Revision: 1, IsInstall: true,
	}, caps, true)
	if err != nil {
		t.Fatal(err)
	}
	out, err := engine.Engine{}.RenderWithContext(context.Background(), c, top)
	if err != nil {
		t.Fatal(err)
	}
	return testChartParse(t, out)
}

// Criterion 43.
func TestChartCloudCollectorPodSecurity(t *testing.T) {
	o := testChartMust(t, testCloudOn, testCloudRoles, testCloudRegion)
	if len(o.serviceAccounts) != len(o.pods()) {
		t.Errorf("%d ServiceAccounts for %d pods", len(o.serviceAccounts), len(o.pods()))
	}
	for _, p := range o.pods() {
		sa := o.serviceAccounts[p.spec.ServiceAccountName]
		if sa == nil || sa.AutomountServiceAccountToken == nil || *sa.AutomountServiceAccountToken {
			t.Errorf("%s: ServiceAccount %q does not set automountServiceAccountToken false", p.name, p.spec.ServiceAccountName)
		}
		mounts := p.spec.AutomountServiceAccountToken
		if mounts == nil || *mounts != (p.name == wantCloud) {
			t.Errorf("%s: pod automountServiceAccountToken = %v, want %v", p.name, mounts, p.name == wantCloud)
		}
		for _, v := range p.spec.Volumes {
			if v.Projected == nil {
				continue
			}
			for _, s := range v.Projected.Sources {
				if s.ServiceAccountToken != nil && p.name != wantCloud {
					t.Errorf("%s projects a service account token", p.name)
				}
			}
		}
	}

	p := o.pod(t, wantCloud)
	if p.spec.ServiceAccountName != wantCloud {
		t.Errorf("ServiceAccount %q, want %s", p.spec.ServiceAccountName, wantCloud)
	}
	if p.spec.HostNetwork || p.spec.HostPID || p.spec.HostIPC {
		t.Error("the pod uses a host namespace")
	}
	if e := p.spec.EnableServiceLinks; e == nil || *e {
		t.Errorf("enableServiceLinks = %v, want false", e)
	}
	psc := p.spec.SecurityContext
	for _, c := range p.containers() {
		sc := c.SecurityContext
		if sc == nil {
			t.Fatalf("container %s has no securityContext", c.Name)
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
			t.Errorf("container %s allows privilege escalation", c.Name)
		}
		if sc.Privileged != nil && *sc.Privileged {
			t.Errorf("container %s is privileged", c.Name)
		}
		if sc.Capabilities == nil || !reflect.DeepEqual(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(sc.Capabilities.Add) != 0 {
			t.Errorf("container %s capabilities %v, want drop [ALL]", c.Name, sc.Capabilities)
		}
		if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
			t.Errorf("container %s root filesystem is writable", c.Name)
		}
	}
}

// Criterion 44, the environment.
func TestChartCloudCollectorEnv(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		o := testChartMust(t, testCloudOn)
		server := o.pod(t, "suiro-server").main(t)
		for k, want := range map[string]string{
			"SUIRO_CLOUD_COLLECTOR_ADDR": wantCloud + ":9090",
			"SUIRO_READ_STALE_AFTER":     "1h",
		} {
			if got := testChartEnvValue(t, server, k); got != want {
				t.Errorf("server %s = %q, want %q", k, got, want)
			}
		}
		c := o.pod(t, wantCloud).main(t)
		for k, want := range map[string]string{
			"SUIRO_COLLECTOR_HEARTBEAT": "1m",
			"SUIRO_CLOUD_POLL_INTERVAL": "5m",
		} {
			if got := testChartEnvValue(t, c, k); got != want {
				t.Errorf("cloud %s = %q, want %q", k, got, want)
			}
		}
		for _, k := range []string{"AWS_REGION", wantCloudRoleEnv} {
			if _, ok := testChartEnv(c)[k]; ok {
				t.Errorf("cloud has %s without a value for it", k)
			}
		}
	})

	t.Run("set", func(t *testing.T) {
		o := testChartMust(t, testCloudOn, testCloudRegion, "set:collectorHeartbeat=2m",
			"set:cloudCollector.pollInterval=10m", "set:cloudCollector.staleAfter=30m", "set:cloudCollector.env.X_CLOUD=d")
		server := o.pod(t, "suiro-server").main(t)
		if got := testChartEnvValue(t, server, "SUIRO_READ_STALE_AFTER"); got != "30m" {
			t.Errorf("SUIRO_READ_STALE_AFTER = %q, want 30m", got)
		}
		c := o.pod(t, wantCloud).main(t)
		for k, want := range map[string]string{
			"SUIRO_COLLECTOR_HEARTBEAT": "2m",
			"SUIRO_CLOUD_POLL_INTERVAL": "10m",
			"AWS_REGION":                "eu-central-1",
			"X_CLOUD":                   "d",
		} {
			if got := testChartEnvValue(t, c, k); got != want {
				t.Errorf("cloud %s = %q, want %q", k, got, want)
			}
		}
		for _, p := range o.pods() {
			if _, ok := testChartEnv(p.main(t))["X_CLOUD"]; ok && p.name != wantCloud {
				t.Errorf("%s has the cloud collector's extra env", p.name)
			}
		}
	})

	// The message size limit is one both ends of GetSnapshot share
	// (model.ReasonSnapshotLimit), and the object limit is chart-wide.
	t.Run("shared limits", func(t *testing.T) {
		c := testChartMust(t, testCloudOn, "set:messageLimitMiB=32", "set:snapshotObjectLimit=500").pod(t, wantCloud).main(t)
		for k, want := range map[string]string{"SUIRO_MESSAGE_LIMIT_MIB": "32", "SUIRO_SNAPSHOT_OBJECT_LIMIT": "500"} {
			if got := testChartEnvValue(t, c, k); got != want {
				t.Errorf("cloud %s = %q, want %q", k, got, want)
			}
		}
	})
}

// Criterion 44, the network policies.
func TestChartCloudCollectorNetworkPolicies(t *testing.T) {
	dnsPeer := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"dns": "here"}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "dns"}},
	}
	named := map[string]networkingv1.NetworkPolicyPeer{
		"dns":         dnsPeer,
		"identity-v4": {IPBlock: &networkingv1.IPBlock{CIDR: "169.254.170.23/32"}},
		"identity-v6": {IPBlock: &networkingv1.IPBlock{CIDR: "fd00:ec2::23/128"}},
	}
	const dns = "yaml:networkPolicy: {dnsTo: [{namespaceSelector: {matchLabels: {dns: here}}, podSelector: {matchLabels: {app: dns}}}]}"
	cloudEgress := func(apiPort string) []string {
		out := []string{
			"any TCP/443", "any TCP/" + apiPort, "dns TCP/53", "dns UDP/53",
			"identity-v4 TCP/80", "identity-v6 TCP/80",
		}
		slices.Sort(out)
		return slices.Compact(out)
	}

	for _, tc := range []struct {
		name            string
		args            []string
		pod             string
		ingress, egress []string
	}{
		{"cloud", nil, wantCloud, []string{"suiro-server TCP/9090"}, cloudEgress("6443")},
		{"cloud on EKS", []string{"set:networkPolicy.kubernetesAPIPort=443"}, wantCloud,
			[]string{"suiro-server TCP/9090"}, cloudEgress("443")},
		{"cloud, another API port", []string{"set:networkPolicy.kubernetesAPIPort=8443"}, wantCloud,
			[]string{"suiro-server TCP/9090"}, cloudEgress("8443")},
		{"server", nil, "suiro-server", nil,
			[]string{"dns TCP/53", "dns UDP/53", wantCloud + " TCP/9090", "suiro-git-collector TCP/9090", "suiro-postgresql TCP/5432"}},
		{"git-collector", nil, "suiro-git-collector", []string{"suiro-server TCP/9090"},
			[]string{"any TCP/443", "dns TCP/53", "dns UDP/53", "suiro-renderer TCP/9090"}},
		{"renderer", nil, "suiro-renderer", []string{"suiro-git-collector TCP/9090"}, nil},
		{"postgresql", nil, "suiro-postgresql", []string{"suiro-server TCP/5432"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := testChartMust(t, slices.Concat([]string{testCloudOn, dns}, tc.args)...)
			np := testChartPolicyOf(t, o, tc.pod)
			// Compact: two rules may grant the same, as 443 does on EKS.
			if got := slices.Compact(testChartIngressGrants(o, np.Spec.Ingress, named)); !slices.Equal(got, tc.ingress) {
				t.Errorf("ingress %v, want %v", got, tc.ingress)
			}
			if got := slices.Compact(testChartEgressGrants(o, np.Spec.Egress, named)); !slices.Equal(got, tc.egress) {
				t.Errorf("egress %v, want %v", got, tc.egress)
			}
			if len(o.policies) != len(o.pods()) {
				t.Errorf("%d NetworkPolicies for %d pods", len(o.policies), len(o.pods()))
			}
		})
	}

	t.Run("disabled policies", func(t *testing.T) {
		o := testChartMust(t, testCloudOn, "set:networkPolicy.enabled=false")
		if len(o.policies) != 0 {
			t.Errorf("NetworkPolicies %v rendered while disabled", slices.Sorted(maps.Keys(o.policies)))
		}
	})
}

// Criterion 45.
func TestChartCloudCollectorRoles(t *testing.T) {
	const secret = "team-aws-roles" //nolint:gosec // a Secret name, not a credential
	volumes := func(p testChartPod) (out []corev1.Volume) {
		for _, v := range p.spec.Volumes {
			if v.Secret != nil && v.Secret.SecretName == secret {
				out = append(out, v)
			}
		}
		return out
	}

	for _, tc := range []struct {
		name, key string
		args      []string
	}{
		{"default key", "roles.yaml", nil},
		{"custom key", "iam.yaml", []string{"set:cloudCollector.awsRoles.existingSecretKey=iam.yaml"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := testChartMust(t, slices.Concat([]string{testCloudOn, testCloudRoles, testCloudRegion}, tc.args)...)
			for _, p := range o.pods() {
				if p.name != wantCloud && len(volumes(p)) != 0 {
					t.Errorf("pod %s mounts the roles Secret", p.name)
				}
				for _, c := range p.containers() {
					for _, e := range c.Env {
						if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == secret {
							t.Errorf("env %s of %s reads the roles Secret", e.Name, p.name)
						}
					}
				}
			}
			p := o.pod(t, wantCloud)
			vols := volumes(p)
			if len(vols) != 1 {
				t.Fatalf("%d volumes from %s, want 1", len(vols), secret)
			}
			items := vols[0].Secret.Items
			switch {
			case len(items) == 0 && tc.key == "roles.yaml": // the whole Secret, key as file name
			case len(items) == 1 && items[0].Key == tc.key && items[0].Path == "roles.yaml":
			default:
				t.Errorf("items %+v, want %s -> roles.yaml", items, tc.key)
			}
			c := p.main(t)
			var mounted bool
			for _, m := range c.VolumeMounts {
				if m.Name == vols[0].Name && m.MountPath == "/etc/suiro/aws" && m.SubPath == "" {
					mounted = true
					if !m.ReadOnly {
						t.Error("the roles Secret is not mounted read-only")
					}
				}
			}
			if !mounted {
				t.Errorf("roles not mounted at /etc/suiro/aws: %+v", c.VolumeMounts)
			}
			if got := testChartEnvValue(t, c, wantCloudRoleEnv); got != "/etc/suiro/aws/roles.yaml" {
				t.Errorf("%s = %q", wantCloudRoleEnv, got)
			}
		})
	}

	t.Run("not named", func(t *testing.T) {
		o := testChartMust(t, testCloudOn, testCloudRegion)
		p := o.pod(t, wantCloud)
		for _, v := range p.spec.Volumes {
			if v.Secret != nil {
				t.Errorf("Secret volume %+v without a roles Secret", v)
			}
		}
		for _, m := range p.main(t).VolumeMounts {
			if m.MountPath == "/etc/suiro/aws" {
				t.Errorf("mount %+v without a roles Secret", m)
			}
		}
		if _, ok := testChartEnv(p.main(t))[wantCloudRoleEnv]; ok {
			t.Errorf("%s set without a roles Secret", wantCloudRoleEnv)
		}
	})

	t.Run("roles need a region", func(t *testing.T) {
		_, err := testChartRender(t, slices.Concat(testChartBase, []string{testCloudOn, testCloudRoles})...)
		if err == nil || !strings.Contains(err.Error(), "awsRegion") {
			t.Errorf("render = %v, want an error naming awsRegion", err)
		}
	})
}
