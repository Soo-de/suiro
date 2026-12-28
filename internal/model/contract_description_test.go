package model_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// The description forms are the ones FieldPath lists; 123456789012 is the
// account number of AWS's documentation.
const testInterfaceID = "0123456789abcdef"

func wantDescription(t *testing.T, description string, managed any, kept bool) {
	t.Helper()
	in := map[string]any{"NetworkInterfaceId": "eni-1", "Description": description}
	if managed != nil {
		in["RequesterManaged"] = managed
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	got := reduce(t, model.KindNetworkInterface, raw)
	var body map[string]any
	if err := json.Unmarshal(got, &body); err != nil {
		t.Fatal(err)
	}
	value, present := body["Description"]
	if present != kept || (kept && value != description) {
		t.Errorf("Description %q: got %s, want kept %v", description, got, kept)
	}
	if managed != nil && body["RequesterManaged"] != managed {
		t.Errorf("RequesterManaged: got %s, want %v", got, managed)
	}
}

// Criterion 1.
func TestReduceBodyDropsDescriptionsWithAnAccountNumber(t *testing.T) {
	names := []string{
		"123456789012", "1234-5678-9012", "logs-123456789012", "acct123456789012",
		"123456789012-logs", "lb-1234-5678-9012-a",
	}
	for _, name := range names {
		for _, d := range []string{
			"ELB " + name,
			"ELB app/" + name + "/" + testInterfaceID,
			"ELB net/" + name + "/" + testInterfaceID,
		} {
			t.Run(d, func(t *testing.T) { wantDescription(t, d, true, false) })
		}
	}
}

// Criteria 2 and 52.
func TestReduceBodyKeepsGeneratedNames(t *testing.T) {
	for _, d := range []string{
		// A hex letter right after or before the digits continues the run.
		"ELB 123456789012abc",
		"ELB abc123456789012",
		"ELB app/123456789012abc/" + testInterfaceID,
		"ELB net/123456789012abc/" + testInterfaceID,
		// 31 hex digits holding 12 decimal digits in a row.
		"ELB a" + "abcdef" + "123456789012" + strings.Repeat("f", 13),
		// A Terraform name: 18 digits and 8 hex digits.
		"ELB app/tf-lb-" + "202612281030451234" + "0a1b2c3d" + "/" + testInterfaceID,
		"ELB app/web/1234567890123456",
		"ELB net/web/1234567890123456",
		"ELB lb-20261228-1030",
		"ELB lb-12345678901",
	} {
		t.Run(d, func(t *testing.T) { wantDescription(t, d, true, true) })
	}
}

// Criterion 3.
func TestReduceBodyDescriptionIgnoresRequesterManaged(t *testing.T) {
	for name, managed := range map[string]any{"true": true, "false": false, "absent": nil} {
		t.Run(name, func(t *testing.T) { wantDescription(t, "ELB my-clb", managed, true) })
	}
}
