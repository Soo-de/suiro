package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// Sources: the A1-8a contract (--profile) and the Kubernetes NetworkPolicy
// documentation, "Default deny all ingress traffic": a policy selecting every
// pod of a namespace with policyTypes [Ingress] and no rules lets no pod
// connect to them. testFrontManifests holds that policy for namespace shop.

// testProfileYAML says what testutil.LabProfile says.
const testProfileYAML = `cni: calico
networkPolicyEnforcement: on
podCIDRs: [10.244.0.0/16]
`

const testProfileRow = "local mode cluster profile from --profile; no rule set or before side (see suiro analyze -h)"

// testProfileClosed returns the paths from the payments workloads into the
// default-deny namespace.
func testProfileClosed(t *testing.T, a testutil.Listed) []model.Path {
	t.Helper()
	var out []model.Path
	for _, p := range a.Paths {
		if strings.HasPrefix(string(p.Key.Source), "k8s:apps/Deployment/payments/") &&
			p.Key.Destination == "k8s:apps/Deployment/shop/front" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		t.Fatal("no path into the default-deny namespace")
	}
	return out
}

func testProfileWantDeny(t *testing.T, a testutil.Listed) {
	t.Helper()
	for _, p := range testProfileClosed(t, a) {
		if p.Verdict != model.Deny {
			t.Errorf("%s: verdict %s, reasons %v, want deny", p.Key, p.Verdict, p.Reasons)
		}
	}
	if a.Profile.NetworkPolicyEnforcement != model.ToggleOn {
		t.Errorf("profile enforcement %q, want on", a.Profile.NetworkPolicyEnforcement)
	}
}

func testProfileWantUnknown(t *testing.T, a testutil.Listed) {
	t.Helper()
	for _, p := range testProfileClosed(t, a) {
		if p.Verdict != model.Unknown || !slices.Contains(p.Reasons, model.ReasonPolicyEnforcementUnknown) {
			t.Errorf("%s: verdict %s, reasons %v, want unknown with policy-enforcement-unknown", p.Key, p.Verdict, p.Reasons)
		}
	}
	if slices.ContainsFunc(a.Paths, func(p model.Path) bool { return p.Verdict == model.Deny }) {
		t.Error("a path is denied without a cluster profile")
	}
}

func TestProfileShowsDenyWithDir(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	profile := testWriteFile(t, []byte(testProfileYAML))

	without, _ := testDirAnalysis(t, ExitOK, folder, registrations)
	testProfileWantUnknown(t, without)

	with, r := testDirAnalysis(t, ExitOK, folder, registrations, "--profile", profile)
	testProfileWantDeny(t, with)
	if strings.Contains(r.stderr, "local mode ignores") {
		t.Errorf("a folder has nothing to ignore: %q", r.stderr)
	}

	// The fingerprint is that of the bundle with the profile.
	b.Profile = testutil.LabProfile()
	want, err := model.ComputeFingerprint(b, wantLimits)
	if err != nil {
		t.Fatal(err)
	}
	if with.Fingerprint != want {
		t.Errorf("fingerprint %s, want %s", with.Fingerprint, want)
	}
	// And the same bundle with the same file prints the same.
	b.Profile = model.ClusterProfile{}
	fromBundle := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--profile", profile, "--format", "json")
	if fromBundle.code != ExitOK || fromBundle.stdout != r.stdout {
		t.Errorf("--bundle: exit %d, stderr %q, stdout:\n%s\n--dir printed:\n%s",
			fromBundle.code, fromBundle.stderr, fromBundle.stdout, r.stdout)
	}
}

func TestProfileTableRow(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	profile := testWriteFile(t, []byte(testProfileYAML))
	bundle := testWriteBundle(t, b)
	for name, args := range map[string][]string{
		"--dir":    {"analyze", "--dir", folder, "--registrations", registrations, "--profile", profile},
		"--bundle": {"analyze", "--bundle", bundle, "--profile", profile},
	} {
		t.Run(name, func(t *testing.T) {
			r := testRunCLI(t, args...)
			if r.code != ExitOK {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			header := testSqueezeAll(testSections(t, r.stdout)[0])
			if !slices.Contains(header, testProfileRow) {
				t.Errorf("header %q lacks the row %q", header, testProfileRow)
			}
			rows := 0
			for _, line := range header {
				if strings.HasPrefix(line, "local mode") {
					rows++
				}
			}
			if rows != 1 {
				t.Errorf("%d local mode rows in %q", rows, header)
			}
		})
	}
}

func TestProfileReplacesTheBundles(t *testing.T) {
	profile := testWriteFile(t, []byte(testProfileYAML))
	plain := testValidBundle(t)
	want := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, plain), "--profile", profile, "--format", "json")
	if want.code != ExitOK {
		t.Fatalf("exit %d, stderr %q", want.code, want.stderr)
	}
	testProfileWantDeny(t, testDecodeAnalysis(t, want.stdout))
	if strings.Contains(want.stderr, "local mode ignores") {
		t.Errorf("a bundle with nothing to ignore prints the notice: %q", want.stderr)
	}

	cases := testIgnoredContent(t)
	cases["a profile that says off"] = func(b *model.Bundle) {
		b.Profile = model.ClusterProfile{CNI: "flannel", NetworkPolicyEnforcement: model.ToggleOff}
	}
	for _, name := range []string{"a profile that says off", "lab profile", "rule set version", "forbidden rule", "before side", "everything"} {
		t.Run(name, func(t *testing.T) {
			b := testValidBundle(t)
			cases[name](&b)
			r := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b), "--profile", profile, "--format", "json")
			if r.code != want.code || r.stdout != want.stdout {
				t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", r.code, r.stderr, r.stdout, want.stdout)
			}
			if !testHasLine(r.stderr, testIgnoredNotice) {
				t.Errorf("stderr %q lacks the notice", r.stderr)
			}
		})
	}
}

func TestProfileFileErrors(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	bundle := testWriteBundle(t, b)
	good := testWriteFile(t, []byte(testProfileYAML))
	inputs := map[string][]string{
		"--dir":    {"analyze", "--dir", folder, "--registrations", registrations},
		"--bundle": {"analyze", "--bundle", bundle},
	}
	files := map[string]string{
		"missing":       filepath.Join(t.TempDir(), "absent.yaml"),
		"a directory":   t.TempDir(),
		"unknown field": testWriteFile(t, []byte(testProfileYAML+"cniName: x\n")),
		"sources":       testWriteFile(t, []byte(testProfileYAML+"sources: {}\n")),
		"bad toggle":    testWriteFile(t, []byte("networkPolicyEnforcement: maybe\n")),
		"empty":         testWriteFile(t, nil),
		"over 1 MiB":    testWriteFile(t, []byte(testProfileYAML+strings.Repeat("# padding\n", 1<<17))),
	}
	for input, args := range inputs {
		// The good file is accepted, so each case fails for its own file.
		if r := testRunCLI(t, append(slices.Clone(args), "--profile", good)...); r.code != ExitOK {
			t.Fatalf("%s with a good profile: exit %d, stderr %q", input, r.code, r.stderr)
		}
		for name, file := range files {
			t.Run(input+"/"+name, func(t *testing.T) {
				wantNoResult(t, testRunCLI(t, append(slices.Clone(args), "--profile", file)...))
			})
		}
	}
}

func TestProfileFileNeedsTheExclusionList(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	without := testWriteFile(t, []byte(testProfileYAML+"externalSNAT: off\n"))
	with := testWriteFile(t, []byte(testProfileYAML+"externalSNAT: off\nexcludeSNATCIDRs: []\n"))
	for name, args := range map[string][]string{
		"--dir":    {"analyze", "--dir", folder, "--registrations", registrations},
		"--bundle": {"analyze", "--bundle", testWriteBundle(t, b)},
	} {
		t.Run(name, func(t *testing.T) {
			r := testRunCLI(t, append(slices.Clone(args), "--profile", without)...)
			wantNoResult(t, r)
			if !strings.Contains(r.stderr, "excludeSNATCIDRs") {
				t.Errorf("stderr %q does not name excludeSNATCIDRs", r.stderr)
			}
			if r := testRunCLI(t, append(slices.Clone(args), "--profile", with)...); r.code != ExitOK {
				t.Errorf("with the list: exit %d, stderr %q", r.code, r.stderr)
			}
		})
	}
}
