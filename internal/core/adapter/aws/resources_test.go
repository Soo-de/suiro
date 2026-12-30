package aws_test

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// Criterion 36.
func TestInstanceResources(t *testing.T) {
	// A tag an admin chose to keep is in the body beside the node tags.
	kept := testAsIs(model.KindInstance, "i-1", testMap{
		"SubnetId": "subnet-a",
		// The interface objects are not all in the snapshot.
		"NetworkInterfaces": testEach("NetworkInterfaceId", "eni-z", "eni-a"),
		"Tags":              testTags("Name", "bastion", "team", "payments", testASGTag, "other-asg"),
	})
	f := testRun(t, testClusterObj(nil), kept,
		testENI("eni-a", "subnet-a", "i-1", []string{"sg-a"}),
		testInstance("i-bare", "subnet-a", []string{"sg-a"}, nil, "eks:nodegroup-name", "x"),
		testInstance("i-untagged", "subnet-a", []string{"sg-a"}, []string{"eni-u"}),
		testENI("eni-u", "subnet-a", "i-untagged", []string{"sg-a"}),
	)
	testWantProblems(t, f)
	untagged := testJSON(t, f.Resources)
	if len(f.Resources) != 2 {
		t.Fatalf("resources = %s, want i-1 and i-untagged", untagged)
	}
	testEqual(t, "i-1", f.Resources[0], model.Resource{
		Key: "aws:instance/i-1", Kind: model.ResourceInstance, Name: "i-1",
		Interfaces: []string{"eni-a", "eni-z"},
		Tags:       map[string]string{"Name": "bastion", "team": "payments", testASGTag: "other-asg"},
		Origin:     testOrigin("i-1"),
	})
	testEqual(t, "i-untagged", f.Resources[1], model.Resource{
		Key: "aws:instance/i-untagged", Kind: model.ResourceInstance, Name: "i-untagged",
		Interfaces: []string{"eni-u"}, Origin: testOrigin("i-untagged"),
	})
}

// testDB is a DB instance whose subnet group has members; zone and secondary
// are left out when "".
func testDB(id, zone, secondary string, multiAZ bool, members []string) model.Object {
	body := testMap{
		"DBSubnetGroup": testMap{"VpcId": testVPCID, "Subnets": testEach("SubnetIdentifier", members...)},
		"MultiAZ":       multiAZ,
	}
	if zone != "" {
		body["AvailabilityZone"] = zone
	}
	if secondary != "" {
		body["SecondaryAvailabilityZone"] = secondary
	}
	return testObj(model.KindDBInstance, id, body)
}

// Criterion 37.
func TestDatabaseSubnets(t *testing.T) {
	members := []string{"subnet-c", "subnet-a", "subnet-b", "subnet-a2"}
	all := []string{"subnet-a", "subnet-a2", "subnet-b", "subnet-c"}
	cases := []struct {
		name, zone, secondary string
		multiAZ               bool
		want                  []string
	}{
		{"single zone", "c", "", false, []string{"subnet-c"}},
		{"two members in the zone", "a", "", false, []string{"subnet-a", "subnet-a2"}},
		{"two zones", "c", "b", true, []string{"subnet-b", "subnet-c"}},
		{"no zone", "", "", false, all},
		{"Multi-AZ without a second zone", "c", "", true, all},
		{"no member in the zone", "d", "", false, all},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := testRun(t,
				testSubnet("subnet-a", "10.0.1.0/24", "a"),
				testSubnet("subnet-a2", "10.0.2.0/24", "a"),
				testSubnet("subnet-b", "10.0.3.0/24", "b"),
				testSubnet("subnet-c", "10.0.4.0/24", "c"),
				testDB("db", c.zone, c.secondary, c.multiAZ, members),
			)
			testWantProblems(t, f)
			testEqual(t, "resources", f.Resources, []model.Resource{{
				Key: "aws:database/db", Kind: model.ResourceDatabase, Name: "db",
				Interfaces: []string{}, Subnets: c.want, Origin: testOrigin("db"),
			}})
		})
	}
}

// Criterion 37: Security Groups and tags come from the record.
func TestDatabaseGroupsAndTags(t *testing.T) {
	db := testAsIs(model.KindDBInstance, "db", testMap{
		"DBSubnetGroup":     testMap{"Subnets": testEach("SubnetIdentifier", "subnet-a")},
		"AvailabilityZone":  "a",
		"VpcSecurityGroups": testEach("VpcSecurityGroupId", "sg-b", "sg-a", "sg-b"),
		"TagList":           testTags("team", "payments"),
		"Endpoint":          testMap{"Port": 5432},
	})
	f := testRun(t, testSubnet("subnet-a", "10.0.1.0/24", "a"), db)
	testWantProblems(t, f)
	testEqual(t, "resources", f.Resources, []model.Resource{{
		Key: "aws:database/db", Kind: model.ResourceDatabase, Name: "db", Interfaces: []string{},
		Subnets: []string{"subnet-a"}, SecurityGroups: []string{"sg-a", "sg-b"},
		Tags: map[string]string{"team": "payments"}, Origin: testOrigin("db"),
	}})
}
