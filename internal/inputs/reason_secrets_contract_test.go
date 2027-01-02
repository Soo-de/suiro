package inputs_test

import (
	"strings"
	"testing"
)

// wantReason loads one file beside environment lab and returns why it is
// refused.
func wantReason(t *testing.T, content string) string {
	t.Helper()
	_, files := testRegDirLoad(t, map[string]string{
		"environments/lab.yaml": testRegDirEnv("lab"),
		"x.yaml":                content,
	})
	f := testRegDirFile(t, files, "x.yaml")
	if f.Refused == "" {
		t.Fatalf("file = %+v, want it refused\n%s", f, content)
	}
	return f.Refused
}

// A field name is repeated only when it is 1-40 letters, "-" or "_"; its
// parent is named either way.
func TestContractFieldNameRepeated(t *testing.T) {
	long := strings.Repeat("q", 41)
	tests := []struct {
		name, field string
		repeated    bool
	}{
		{"one letter", "Q", true},
		{"forty letters", strings.Repeat("q", 40), true},
		{"dash and underscore", "target-rev_name", true},
		{"misspelt", "targetRevison", true},
		{"forty-one letters", long, false},
		{"digits", "abcdef" + "417", false},
		{"dot", "abcdef.ghij", false},
		{"space", "abcdef ghij", false},
	}
	base := testRegDirApp("t", "a", "lab", "a", "a")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := strings.Replace(base, "render: plain}", "render: plain, \""+tt.field+"\": x}", 1)
			got := wantReason(t, content)
			if !strings.Contains(got, "source") {
				t.Errorf("reason %q does not name the parent source", got)
			}
			if has := strings.Contains(got, tt.field); has != tt.repeated && len(tt.field) > 1 {
				t.Errorf("reason %q repeats the field name = %v, want %v", got, has, tt.repeated)
			}
		})
	}
}

// A value of a field that cannot hold a secret stays in the reason.
func TestContractHarmlessValueStays(t *testing.T) {
	base := testRegDirApp("t", "a", "lab", "dir", "a")
	tests := []struct{ name, old, replacement, want string }{
		{"kind", "kind: Application", "kind: Deployment", "Deployment"},
		{"render", "render: plain", "render: jsonnet", "jsonnet"},
		{"path", `path: "dir"`, `path: "../outside"`, "../outside"},
		{"team", `team: "t"`, `team: "red/blue"`, "red/blue"},
		{"field name", "targetRevision: main", "targetRevison: main", "targetRevison"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wantReason(t, testReplace(t, base, tt.old, tt.replacement)); !strings.Contains(got, tt.want) {
				t.Errorf("reason %q does not contain %q", got, tt.want)
			}
		})
	}
}

func TestContractDuplicateKeyLine(t *testing.T) {
	tests := []struct{ name, content, line string }{
		{"line 4", "apiVersion: suiro/v1\nkind: Environment\nname: \"a\"\nname: \"b\"\n", "line 4"},
		{
			"after a comment and a document marker",
			"# who\n# what\n---\napiVersion: suiro/v1\nkind: Environment\nname: \"a\"\nname: \"b\"\n",
			"line 7",
		},
		{
			"nested",
			"# who\n---\napiVersion: suiro/v1\nkind: Environment\nname: \"a\"\naws:\n  region: x\n  region: y\n",
			"line 8",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wantReason(t, tt.content); !strings.Contains(got, tt.line) {
				t.Errorf("reason %q does not say %q", got, tt.line)
			}
		})
	}
}
