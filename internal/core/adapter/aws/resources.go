package aws

import "github.com/Soo-de/suiro/internal/model"

// resources emits the AWS-side endpoints: the instances that are not nodes, and
// the databases.
func (t *translation) resources(n nodes) {
	t.instances(n)
	t.databases()
}

func (t *translation) instances(n nodes) {
	for _, i := range t.in.instances {
		interfaces := i.body.interfaceIDs()
		if _, node := n.group[i.body.InstanceId]; node || len(interfaces) == 0 {
			continue
		}
		t.fragment.Resources = append(t.fragment.Resources, model.Resource{
			Key:  model.EndpointKey("aws:instance/" + i.body.InstanceId),
			Kind: model.ResourceInstance, Name: i.body.InstanceId,
			Interfaces: interfaces, Tags: tagMap(i.body.Tags), Origin: i.object.Origin,
		})
	}
}

// databases places each DB instance by its own record: AWS does not say which
// interfaces are its.
func (t *translation) databases() {
	zones := make(map[string]string, len(t.fragment.Network.Subnets))
	for _, s := range t.fragment.Network.Subnets {
		zones[s.ID] = s.Zone
	}
	for _, d := range t.in.databases {
		b := d.body
		members := b.members()
		if len(members) == 0 {
			t.invalid(d.object, "")
			continue
		}
		var groups []string
		for _, g := range b.VpcSecurityGroups {
			if g.VpcSecurityGroupId != "" {
				groups = append(groups, g.VpcSecurityGroupId)
			}
		}
		if groups != nil {
			groups = sortedUnique(groups)
		}
		t.fragment.Resources = append(t.fragment.Resources, model.Resource{
			Key:  model.EndpointKey("aws:database/" + b.DBInstanceIdentifier),
			Kind: model.ResourceDatabase, Name: b.DBInstanceIdentifier,
			Interfaces: []string{}, Subnets: placedIn(b, members, zones), SecurityGroups: groups,
			Tags: tagMap(b.TagList), Origin: d.object.Origin,
		})
	}
}

// placedIn narrows the subnet group's members to the database's zones. Whenever
// the zones do not settle it, every member stays a possible place.
func placedIn(b databaseBody, members []string, zones map[string]string) []string {
	if b.AvailabilityZone == "" || b.MultiAZ && b.SecondaryAvailabilityZone == "" {
		return members
	}
	var in []string
	for _, id := range members {
		zone := zones[id]
		if zone != "" && (zone == b.AvailabilityZone || zone == b.SecondaryAvailabilityZone) {
			in = append(in, id)
		}
	}
	if in == nil {
		return members
	}
	return in
}
