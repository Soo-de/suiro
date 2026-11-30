package conformance

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var exportBundles = flag.String("export-bundles", "", "write each scenario as a bundle file into this directory")

// TestExportBundles writes the files of "make bundles"; without the flag it
// does nothing.
func TestExportBundles(t *testing.T) {
	if *exportBundles == "" {
		return
	}
	if err := os.MkdirAll(*exportBundles, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, s := range Load(t, "k8s") {
		data, err := json.MarshalIndent(scenarioBundle(t, s), "", "  ")
		if err != nil {
			t.Fatalf("%s: %v", s.Name, err)
		}
		file := filepath.Join(*exportBundles, s.Name+".json")
		if err := os.WriteFile(file, append(data, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
