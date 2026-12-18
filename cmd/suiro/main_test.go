package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantErr    bool
		wantStdout bool
		stderrHas  string
	}{
		{"version", []string{"version"}, false, true, ""},
		{"nope", []string{"nope"}, true, false, ""},
		{"no arguments", nil, true, false, "Usage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := run(tt.args, &out, &errOut)
			if (err != nil) != tt.wantErr {
				t.Fatalf("run error = %v, wantErr %v", err, tt.wantErr)
			}
			if got := strings.TrimSpace(out.String()) != ""; got != tt.wantStdout {
				t.Fatalf("stdout printed = %v, want %v: %q", got, tt.wantStdout, out.String())
			}
			if !strings.Contains(errOut.String(), tt.stderrHas) {
				t.Fatalf("stderr %q lacks %q", errOut.String(), tt.stderrHas)
			}
		})
	}
}
