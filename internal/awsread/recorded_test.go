package awsread_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/awsread/recorded"
	"github.com/Soo-de/suiro/internal/model"
)

// A longer run of hex digits is a resource ID, not an account number.
var testDigitRun = regexp.MustCompile(`(?:^|[^0-9a-f])([0-9]{12})(?:[^0-9a-f]|$)`)

var testDocumentKinds = map[string]model.ObjectKind{
	"Vpcs": model.KindVPC, "Subnets": model.KindSubnet, "RouteTables": model.KindRouteTable,
	"SecurityGroups": model.KindSecurityGroup, "NetworkAcls": model.KindNetworkACL,
	"NetworkInterfaces": model.KindNetworkInterface, "NatGateways": model.KindNATGateway,
	"Instances": model.KindInstance, "DBInstances": model.KindDBInstance, "Cluster": model.KindEKSCluster,
	"Nodegroups": model.KindNodegroup, "Addon": model.KindEKSAddon,
}

// Criterion 36, over every committed recording; there may be none yet.
func TestCommittedRecordings(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := fs.ReadFile(os.DirFS("testdata"), filepath.Base(file))
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{"OwnerId", "arn:"} {
				if strings.Contains(string(data), s) {
					t.Errorf("holds %q", s)
				}
			}
			for _, m := range testDigitRun.FindAllStringSubmatch(string(data), -1) {
				if m[1] != "000000000000" {
					t.Error("holds a 12-digit run that is not zeros")
				}
			}
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			want := map[model.ObjectKind]int{}
			for field, raw := range doc {
				kind, ok := testDocumentKinds[field]
				if !ok {
					t.Fatalf("unknown field %q", field)
				}
				var list []json.RawMessage
				switch {
				case string(raw) == "null":
				case field == "Cluster" || field == "Addon":
					want[kind] = 1
				default:
					if err := json.Unmarshal(raw, &list); err != nil {
						t.Fatalf("%s: %v", field, err)
					}
					if len(list) > 0 {
						want[kind] = len(list)
					}
				}
			}
			rec, err := recorded.Load(data)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			r, err := awsread.NewReader(awsread.Config{Clients: rec.Clients, ReadTimeout: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			src := rec.AWSSource("eu-central-1")
			res, err := r.Read(context.Background(), model.Source{ID: "aws/lab", Kind: model.SourceAWS, AWS: &src})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			got := map[model.ObjectKind]int{}
			for _, o := range res.Objects {
				got[o.Kind]++
			}
			for _, kind := range testDocumentKinds {
				if got[kind] != want[kind] {
					t.Errorf("%s: read %d, the document holds %d", kind, got[kind], want[kind])
				}
			}
		})
	}
}
