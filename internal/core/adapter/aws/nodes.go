package aws

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

const (
	// eksClusterTag is set by AWS itself; the others anyone can set.
	eksClusterTag = "aws:eks:cluster-name"
	// eniClusterTag is what the VPC CNI puts on the interfaces it makes.
	eniClusterTag = "cluster.k8s.amazonaws.com/name"
	autoScaleTag  = "aws:autoscaling:groupName"
	autoModeGroup = "nodes/auto-mode"
)

var taintEffects = map[string]string{
	"NO_SCHEDULE":        "NoSchedule",
	"NO_EXECUTE":         "NoExecute",
	"PREFER_NO_SCHEDULE": "PreferNoSchedule",
}

// checkNodegroups drops the node groups with an unknown taint effect: they count
// as not read.
func (t *translation) checkNodegroups() {
	t.in.nodegroups = slices.DeleteFunc(t.in.nodegroups, func(g item[nodegroupBody]) bool {
		for i, taint := range g.body.Taints {
			if _, ok := taintEffects[taint.Effect]; !ok {
				t.invalid(g.object, fmt.Sprintf("Taints[%d]", i))
				return true
			}
		}
		return false
	})
}

// nodes says which instances are nodes of our cluster and in which group.
type nodes struct {
	cluster     string
	group       map[string]string // instance ID -> NodeGroup.Name; holds nodes only
	unconfirmed []model.Object
}

// findNodes is O(instances + interfaces + node groups), plus their tags.
func findNodes(in objects) nodes {
	n := nodes{group: map[string]string{}}
	if len(in.clusters) == 0 {
		return n
	}
	n.cluster = in.clusters[0].body.Name
	read := map[string]bool{}     // names of the node groups read
	scaled := map[string]string{} // autoscaling group -> read node group
	tagged := map[string]bool{}   // instances with an interface tagged with our cluster
	for _, g := range in.nodegroups {
		read[g.body.NodegroupName] = true
		if g.body.Resources != nil {
			for _, a := range g.body.Resources.AutoScalingGroups {
				// An instance without the group tag looks up "", which must miss.
				if a.Name != "" {
					scaled[a.Name] = g.body.NodegroupName
				}
			}
		}
	}
	for _, i := range in.interfaces {
		if i.body.instance() != "" && tagMap(i.body.TagSet)[eniClusterTag] == n.cluster {
			tagged[i.body.instance()] = true
		}
	}
	for _, i := range in.instances {
		if len(i.body.interfaceIDs()) == 0 {
			continue
		}
		tags := tagMap(i.body.Tags)
		group, managed := scaled[tags[autoScaleTag]]
		confirmed := managed || tagged[i.body.InstanceId] || tags[eksClusterTag] == n.cluster
		_, owned := tags["kubernetes.io/cluster/"+n.cluster]
		if !confirmed && !owned && tags["eks:cluster-name"] != n.cluster && tags["eks:eks-cluster-name"] != n.cluster {
			continue
		}
		if !managed {
			group = unmanagedGroup(tags, read)
		}
		n.group[i.body.InstanceId] = group
		if !confirmed {
			n.unconfirmed = append(n.unconfirmed, i.object)
		}
	}
	return n
}

// unmanagedGroup names the group of a node outside every read autoscaling group.
func unmanagedGroup(tags map[string]string, read map[string]bool) string {
	if name := tags["eks:nodegroup-name"]; name != "" && !read[name] {
		return name
	}
	if tags["eks:kubernetes-node-pool-name"] != "" {
		return autoModeGroup
	}
	if pool := tags["karpenter.sh/nodepool"]; pool != "" {
		return "karpenter/" + pool
	}
	if group := tags[autoScaleTag]; group != "" {
		return "autoscaling/" + group
	}
	return "nodes/self-managed"
}

// member is a node or one of its interfaces, with the Security Groups it carries.
type member struct {
	id     string
	object model.Object
	groups []string
}

// groupNodes is what the nodes of one group say about it.
type groupNodes struct {
	subnets []string
	members []member
}

// nodeGroups returns the groups sorted by name, nil without a cluster.
func (t *translation) nodeGroups(n nodes) []model.NodeGroup {
	if n.cluster == "" {
		return nil
	}
	found := t.collectNodes(n)
	groups := map[string]*model.NodeGroup{}
	for _, g := range t.in.nodegroups {
		group := &model.NodeGroup{
			Name: g.body.NodegroupName, Complete: true,
			Subnets: sortedUnique(g.body.Subnets), Labels: maps.Clone(g.body.Labels),
		}
		for _, taint := range g.body.Taints {
			group.Taints = append(group.Taints,
				model.Taint{Key: taint.Key, Value: taint.Value, Effect: taintEffects[taint.Effect]})
		}
		groups[group.Name] = group
	}
	add := func(name string, subnets []string) {
		if groups[name] == nil {
			groups[name] = &model.NodeGroup{Name: name, Subnets: sortedUnique(subnets)}
		}
	}
	if t.in.clusters[0].body.ComputeConfig.Enabled && found[autoModeGroup] == nil {
		add(autoModeGroup, nil)
	}
	for name, nodes := range found {
		add(name, nodes.subnets)
	}
	var out []model.NodeGroup
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		group := groups[name]
		group.SecurityGroups = []string{}
		if nodes := found[name]; nodes != nil {
			group.SecurityGroups = t.sharedGroups(name, nodes.members)
		}
		out = append(out, *group)
	}
	return out
}

// collectNodes gathers per group the nodes, their subnets and their attached
// interfaces.
func (t *translation) collectNodes(n nodes) map[string]*groupNodes {
	attached := map[string][]member{} // instance ID -> its interfaces
	for _, i := range t.in.interfaces {
		id := i.body.instance()
		attached[id] = append(attached[id],
			member{id: i.body.NetworkInterfaceId, object: i.object, groups: i.body.securityGroups()})
	}
	found := map[string]*groupNodes{}
	for _, i := range t.in.instances {
		name, ok := n.group[i.body.InstanceId]
		if !ok {
			continue
		}
		g := found[name]
		if g == nil {
			g = &groupNodes{}
			found[name] = g
		}
		if i.body.SubnetId != "" {
			g.subnets = append(g.subnets, i.body.SubnetId)
		}
		g.members = append(g.members,
			member{id: i.body.InstanceId, object: i.object, groups: i.body.securityGroups()})
		g.members = append(g.members, attached[i.body.InstanceId]...)
	}
	return found
}

// sharedGroups returns the Security Groups every member carries, and flags the
// group when they do not all carry the same ones.
func (t *translation) sharedGroups(name string, members []member) []string {
	slices.SortFunc(members, func(a, b member) int { return cmp.Compare(a.id, b.id) })
	first := members[0].groups
	carriers := map[string]int{}
	var differs *model.Object
	for i := range members {
		for _, id := range members[i].groups {
			carriers[id]++
		}
		if differs == nil && !slices.Equal(first, members[i].groups) {
			differs = &members[i].object
		}
	}
	shared := []string{}
	for _, id := range first {
		if carriers[id] == len(members) {
			shared = append(shared, id)
		}
	}
	if differs != nil {
		t.problem(*differs, model.ReasonNodeSecurityGroupsMixed, name, "",
			"the nodes of the group carry different Security Groups")
	}
	return shared
}
