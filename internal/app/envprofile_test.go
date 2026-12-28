package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

const wantEnvProfileRow = "local mode cluster profile from the environment's registration; no rule set or before side (see suiro analyze -h)"

const wantEnvProfileNotice = `suiro: --profile is not used: environment "lab" carries its own cluster profile`

// testEnvProfileOwn says what testProfileYAML says, as a registration's field.
const testEnvProfileOwn = "profile: {cni: calico, networkPolicyEnforcement: on, podCIDRs: [10.244.0.0/16]}\n"

// testEnvProfileWrite replaces the Environment file of lab in a registrations
// folder by one with lines after it.
func testEnvProfileWrite(t *testing.T, registrations, lines string) {
	t.Helper()
	data := "apiVersion: suiro/v1\nkind: Environment\nname: lab\n" + lines
	if err := os.WriteFile(filepath.Join(registrations, "environments", "lab.yaml"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// testEnvProfileNotices counts the stderr lines that are the notice.
func testEnvProfileNotices(stderr string) int {
	n := 0
	for line := range strings.SplitSeq(stderr, "\n") {
		if line == wantEnvProfileNotice {
			n++
		}
	}
	return n
}

func TestEnvProfileDirUsesTheRegistrations(t *testing.T) {
	folder, registrations, b := testDirTwoApps(t)
	testEnvProfileWrite(t, registrations, testEnvProfileOwn)

	a, r := testDirAnalysis(t, ExitOK, folder, registrations)
	testProfileWantDeny(t, a)
	if strings.Contains(r.stderr, "--profile is not used") {
		t.Errorf("notice without --profile: %q", r.stderr)
	}
	b.Profile = testutil.LabProfile()
	want, err := model.ComputeFingerprint(b, wantLimits)
	if err != nil {
		t.Fatal(err)
	}
	if a.Fingerprint != want {
		t.Errorf("fingerprint %s, want %s", a.Fingerprint, want)
	}

	table := testDirRun(t, folder, registrations)
	if table.code != ExitOK {
		t.Fatalf("exit %d, stderr %q", table.code, table.stderr)
	}
	header := testSqueezeAll(testSections(t, table.stdout)[0])
	if !slices.Contains(header, wantEnvProfileRow) || slices.Contains(header, testProfileRow) {
		t.Errorf("header %q, want the row %q", header, wantEnvProfileRow)
	}
}

func TestEnvProfileDirReplacesTheFlag(t *testing.T) {
	folder, registrations, _ := testDirTwoApps(t)
	testEnvProfileWrite(t, registrations, "profile: {}\n")
	flag := testWriteFile(t, []byte(testProfileYAML))

	a, r := testDirAnalysis(t, ExitOK, folder, registrations, "--profile", flag)
	testProfileWantUnknown(t, a)
	if n := testEnvProfileNotices(r.stderr); n != 1 {
		t.Errorf("notice %d times in %q, want once", n, r.stderr)
	}
	table := testDirRun(t, folder, registrations, "--profile", flag)
	if n := testEnvProfileNotices(table.stderr); table.code != ExitOK || n != 1 {
		t.Fatalf("table: exit %d, notice %d times; stderr %q", table.code, n, table.stderr)
	}
	if header := testSqueezeAll(testSections(t, table.stdout)[0]); !slices.Contains(header, wantEnvProfileRow) {
		t.Errorf("header %q lacks the row %q", header, wantEnvProfileRow)
	}
}

func TestEnvProfileDirWithoutOneTakesTheFlag(t *testing.T) {
	folder, registrations, _ := testDirTwoApps(t)
	a, r := testDirAnalysis(t, ExitOK, folder, registrations, "--profile", testWriteFile(t, []byte(testProfileYAML)))
	testProfileWantDeny(t, a)
	if strings.Contains(r.stderr, "--profile is not used") {
		t.Errorf("notice without an own profile: %q", r.stderr)
	}
}

func TestEnvProfileDirChecksTheFlagAnyway(t *testing.T) {
	folder, registrations, _ := testDirTwoApps(t)
	testEnvProfileWrite(t, registrations, testEnvProfileOwn)
	if r := testDirRun(t, folder, registrations); r.code != ExitOK {
		t.Fatalf("without --profile: exit %d, stderr %q", r.code, r.stderr)
	}
	for name, file := range map[string]string{
		"missing":       filepath.Join(t.TempDir(), "absent.yaml"),
		"unknown field": testWriteFile(t, []byte("cniName: x\n")),
		"off, no list":  testWriteFile(t, []byte("externalSNAT: off\n")),
	} {
		t.Run(name, func(t *testing.T) {
			wantNoResult(t, testDirRun(t, folder, registrations, "--profile", file))
		})
	}
}

func TestEnvProfileDirRefusesAnInvalidOne(t *testing.T) {
	folder, registrations, _ := testDirTwoApps(t)
	for name, c := range map[string][2]string{
		"off, no list":  {"profile: {externalSNAT: off}\n", "excludeSNATCIDRs"},
		"unknown field": {"profile: {cniName: x}\n", "profile"},
		"null":          {"profile:\n", "profile"},
	} {
		t.Run(name, func(t *testing.T) {
			testEnvProfileWrite(t, registrations, c[0])
			r := testDirRun(t, folder, registrations)
			wantNoResult(t, r)
			if !strings.Contains(r.stderr, c[1]) {
				t.Errorf("stderr %q does not name %s", r.stderr, c[1])
			}
		})
	}
}
