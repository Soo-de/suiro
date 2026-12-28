package helm

import (
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

func TestEnvProfileRendersIntoTheEnvironmentFile(t *testing.T) {
	o := testChartMust(t, `yaml:registrations:
  environments:
    - name: lab
      profile:
        networkPolicyEnforcement: on
        podSecurityGroups: off
        externalSNAT: off
        excludeSNATCIDRs: []
        customNetworking: "on"
    - name: empty
      profile: {}
    - name: none
`)
	cm := o.configMaps["suiro-registrations"]
	if cm == nil {
		t.Fatal("no ConfigMap suiro-registrations")
	}
	fsys := fstest.MapFS{}
	for name, data := range cm.Data {
		fsys[name] = &fstest.MapFile{Data: []byte(data)}
	}
	r, files, err := inputs.LoadRegistrationsFolder(fsys)
	if err != nil {
		t.Fatalf("LoadRegistrationsFolder: %v", err)
	}
	for _, f := range files {
		if !f.InForce() || f.Refused != "" {
			t.Errorf("%s = %+v, want in force\n%s", f.Path, f, cm.Data[f.Path])
		}
	}
	lab, own := r.Profile("lab", model.ClusterProfile{})
	if !own || lab.NetworkPolicyEnforcement != model.ToggleOn || lab.PodSecurityGroups != model.ToggleOff ||
		lab.ExternalSNAT != model.ToggleOff || lab.CustomNetworking != model.ToggleOn || len(lab.ExcludeSNATCIDRs) != 0 {
		t.Errorf("Profile(lab) = %+v, %t", lab, own)
	}
	global := model.ClusterProfile{CNI: "calico"}
	if p, own := r.Profile("empty", global); !own || !reflect.DeepEqual(p, model.ClusterProfile{}) {
		t.Errorf("Profile(empty) = %+v, %t, want its own, all unknown", p, own)
	}
	if p, own := r.Profile("none", global); own || p.CNI != "calico" {
		t.Errorf("Profile(none) = %+v, %t, want the global one", p, own)
	}
}

func TestEnvProfileEditKeepsTheServerChecksum(t *testing.T) {
	const global = "yaml:clusterProfile: {cni: calico}"
	sum := func(profile, global string) string {
		t.Helper()
		values := "yaml:registrations: {environments: [{name: lab" + profile + "}]}"
		s := testChartMust(t, values, global).pod(t, "suiro-server").meta.Annotations["checksum/start"]
		if s == "" {
			t.Fatal("server pod template has no checksum/start annotation")
		}
		return s
	}
	base := sum("", global)
	for _, profile := range []string{", profile: {}", ", profile: {cni: cilium}"} {
		if sum(profile, global) != base {
			t.Errorf("checksum changed with the environment's %q", profile)
		}
	}
	if sum(", profile: {cni: cilium}", "yaml:clusterProfile: {cni: cilium}") == base {
		t.Error("checksum unchanged after the global profile changed")
	}
}
