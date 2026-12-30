package awsread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"golang.org/x/sync/errgroup"

	"github.com/Soo-de/suiro/internal/model"
)

const (
	// pageSize is inside the range of every list call a read makes.
	pageSize    = 100
	maxInFlight = 4
	vpcCNIAddon = "vpc-cni"
)

// read makes one pass, and a second one when the first names a resource it did
// not read: it was most likely created while the pass ran.
func read(ctx context.Context, clients Clients, src model.Source) (Result, error) {
	p, err := readPass(ctx, clients, src)
	if err == nil && p.incomplete() {
		p, err = readPass(ctx, clients, src)
	}
	if err != nil {
		return Result{}, err
	}
	return p.result(), nil
}

// pass collects one reading of the VPC. mu guards the maps and denied while
// the calls run.
type pass struct {
	clients Clients
	source  model.SourceID
	vpcID   string
	cluster string
	tagKeys []string

	mu      sync.Mutex
	objects map[model.ObjectKey]model.Object
	// oversized holds the objects with a number no body can carry.
	oversized map[model.ObjectKey]model.Problem
	needed    map[model.ObjectKey]bool
	denied    []string
}

// readPass returns everything one reading found, or the error that ends the
// read; missing permissions come first and are reported together.
func readPass(ctx context.Context, clients Clients, src model.Source) (*pass, error) {
	p := &pass{
		clients:   clients,
		source:    src.ID,
		vpcID:     src.AWS.VPCID,
		cluster:   src.AWS.ClusterName,
		tagKeys:   src.KeptTagKeys,
		objects:   map[model.ObjectKey]model.Object{},
		oversized: map[model.ObjectKey]model.Problem{},
		needed:    map[model.ObjectKey]bool{},
	}
	// The VPC is read alone: without it there is nothing else to ask for.
	err := p.tolerate(p.vpc(ctx))
	if err == nil {
		err = p.rest(ctx)
	}
	if len(p.denied) > 0 {
		return nil, accessError(p.denied)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// rest runs every call after the VPC's. The first failure other than a denial
// cancels the others.
func (p *pass) rest(ctx context.Context) error {
	tasks := []func(context.Context) error{
		p.subnets, p.routeTables, p.securityGroups, p.networkACLs,
		p.networkInterfaces, p.natGateways, p.instances, p.databases,
	}
	if p.cluster != "" {
		tasks = append(tasks, p.eksCluster, p.nodegroups, p.fargateProfiles, p.addon)
	}
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(maxInFlight)
	for _, task := range tasks {
		g.Go(func() error { return p.tolerate(task(ctx)) })
	}
	return g.Wait()
}

// tolerate records a denial and lets the other calls go on.
func (p *pass) tolerate(err error) error {
	var denied *deniedError
	if !errors.As(err, &denied) {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.denied = append(p.denied, denied.action)
	return nil
}

// errNoID fails a read on an answer of action that lacks what names its object.
func errNoID(action string) error {
	return fmt.Errorf("awsread: %s returned an object without an ID", action)
}

// add keeps one item of action's answer; a later item with the same ID
// replaces it.
func (p *pass) add(kind model.ObjectKind, action string, id *string, item any) error {
	resource := aws.ToString(id)
	if resource == "" {
		return errNoID(action)
	}
	body, err := reduce(kind, item, p.tagKeys)
	tooLarge := errors.Is(err, model.ErrNumberTooLarge)
	if err != nil && !tooLarge {
		return err
	}
	key := model.NewObjectKey(kind, "", resource)
	origin := model.Origin{Source: p.source, Resource: resource}

	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.objects, key)
	delete(p.oversized, key)
	if tooLarge {
		p.oversized[key] = model.Problem{
			Reason:  model.ReasonNumberTooLarge,
			Subject: string(p.source),
			Message: "number beyond 2^53 in a kept field",
			Origin:  &origin,
		}
		return nil
	}
	p.objects[key] = model.Object{Kind: kind, Key: key, Origin: origin, Body: json.RawMessage(body)}
	return nil
}

// need notes the resources of kind that an object names.
func (p *pass) need(kind model.ObjectKind, ids ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, id := range ids {
		if id != "" {
			p.needed[model.NewObjectKey(kind, "", id)] = true
		}
	}
}

// incomplete reports whether an object names a resource the pass did not read.
func (p *pass) incomplete() bool {
	for key := range p.needed {
		_, read := p.objects[key]
		_, oversized := p.oversized[key]
		if !read && !oversized {
			return true
		}
	}
	return false
}

func (p *pass) result() Result {
	var r Result
	if len(p.oversized) > 0 {
		for _, key := range slices.Sorted(maps.Keys(p.oversized)) {
			r.Problems = append(r.Problems, p.oversized[key])
		}
		return r
	}
	for _, key := range slices.Sorted(maps.Keys(p.objects)) {
		r.Objects = append(r.Objects, p.objects[key])
	}
	return r
}

// pager is an SDK paginator.
type pager[Page, Options any] interface {
	HasMorePages() bool
	NextPage(context.Context, ...func(*Options)) (Page, error)
}

// list returns the items of every page of action.
func list[Item, Page, Options any](
	ctx context.Context, action string, pages pager[Page, Options], items func(Page) []Item,
) ([]Item, error) {
	var all []Item
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, callError(action, err)
		}
		all = append(all, items(page)...)
	}
	return all, nil
}

func (p *pass) inVPC() []ec2types.Filter {
	return []ec2types.Filter{{Name: aws.String("vpc-id"), Values: []string{p.vpcID}}}
}

// The paginators replace the input's page size with their own Limit, so the
// size is set there.

func (p *pass) vpc(ctx context.Context) error {
	const action = "ec2:DescribeVpcs"
	pages := ec2.NewDescribeVpcsPaginator(p.clients.EC2, &ec2.DescribeVpcsInput{Filters: p.inVPC()},
		func(o *ec2.DescribeVpcsPaginatorOptions) { o.Limit = pageSize })
	vpcs, err := list(ctx, action, pages, func(o *ec2.DescribeVpcsOutput) []ec2types.Vpc { return o.Vpcs })
	if err != nil {
		return err
	}
	if len(vpcs) == 0 {
		return ErrVPCNotFound
	}
	for _, v := range vpcs {
		if err := p.add(model.KindVPC, action, v.VpcId, v); err != nil {
			return err
		}
	}
	return nil
}

func (p *pass) subnets(ctx context.Context) error {
	const action = "ec2:DescribeSubnets"
	pages := ec2.NewDescribeSubnetsPaginator(p.clients.EC2, &ec2.DescribeSubnetsInput{Filters: p.inVPC()},
		func(o *ec2.DescribeSubnetsPaginatorOptions) { o.Limit = pageSize })
	subnets, err := list(ctx, action, pages, func(o *ec2.DescribeSubnetsOutput) []ec2types.Subnet { return o.Subnets })
	if err != nil {
		return err
	}
	for _, s := range subnets {
		if err := p.add(model.KindSubnet, action, s.SubnetId, s); err != nil {
			return err
		}
	}
	return nil
}

func (p *pass) routeTables(ctx context.Context) error {
	const action = "ec2:DescribeRouteTables"
	pages := ec2.NewDescribeRouteTablesPaginator(p.clients.EC2, &ec2.DescribeRouteTablesInput{Filters: p.inVPC()},
		func(o *ec2.DescribeRouteTablesPaginatorOptions) { o.Limit = pageSize })
	tables, err := list(ctx, action, pages,
		func(o *ec2.DescribeRouteTablesOutput) []ec2types.RouteTable { return o.RouteTables })
	if err != nil {
		return err
	}
	for _, t := range tables {
		if err := p.add(model.KindRouteTable, action, t.RouteTableId, t); err != nil {
			return err
		}
		for _, a := range t.Associations {
			p.need(model.KindSubnet, aws.ToString(a.SubnetId))
		}
		for _, r := range t.Routes {
			// A blackhole route's target is gone for good.
			if r.State == ec2types.RouteStateBlackhole {
				continue
			}
			p.need(model.KindNATGateway, aws.ToString(r.NatGatewayId))
			p.need(model.KindNetworkInterface, aws.ToString(r.NetworkInterfaceId))
		}
	}
	return nil
}

func (p *pass) securityGroups(ctx context.Context) error {
	const action = "ec2:DescribeSecurityGroups"
	pages := ec2.NewDescribeSecurityGroupsPaginator(p.clients.EC2,
		&ec2.DescribeSecurityGroupsInput{Filters: p.inVPC()},
		func(o *ec2.DescribeSecurityGroupsPaginatorOptions) { o.Limit = pageSize })
	groups, err := list(ctx, action, pages,
		func(o *ec2.DescribeSecurityGroupsOutput) []ec2types.SecurityGroup { return o.SecurityGroups })
	if err != nil {
		return err
	}
	// The groups a rule names are not needed: they may be in a peered VPC.
	for _, g := range groups {
		if err := p.add(model.KindSecurityGroup, action, g.GroupId, g); err != nil {
			return err
		}
	}
	return nil
}

func (p *pass) networkACLs(ctx context.Context) error {
	const action = "ec2:DescribeNetworkAcls"
	pages := ec2.NewDescribeNetworkAclsPaginator(p.clients.EC2, &ec2.DescribeNetworkAclsInput{Filters: p.inVPC()},
		func(o *ec2.DescribeNetworkAclsPaginatorOptions) { o.Limit = pageSize })
	acls, err := list(ctx, action, pages,
		func(o *ec2.DescribeNetworkAclsOutput) []ec2types.NetworkAcl { return o.NetworkAcls })
	if err != nil {
		return err
	}
	for _, acl := range acls {
		if err := p.add(model.KindNetworkACL, action, acl.NetworkAclId, acl); err != nil {
			return err
		}
		for _, a := range acl.Associations {
			p.need(model.KindSubnet, aws.ToString(a.SubnetId))
		}
	}
	return nil
}

func (p *pass) networkInterfaces(ctx context.Context) error {
	const action = "ec2:DescribeNetworkInterfaces"
	pages := ec2.NewDescribeNetworkInterfacesPaginator(p.clients.EC2,
		&ec2.DescribeNetworkInterfacesInput{Filters: p.inVPC(), IncludeManagedResources: aws.Bool(true)},
		func(o *ec2.DescribeNetworkInterfacesPaginatorOptions) { o.Limit = pageSize })
	interfaces, err := list(ctx, action, pages,
		func(o *ec2.DescribeNetworkInterfacesOutput) []ec2types.NetworkInterface { return o.NetworkInterfaces })
	if err != nil {
		return err
	}
	for _, n := range interfaces {
		if err := p.add(model.KindNetworkInterface, action, n.NetworkInterfaceId, n); err != nil {
			return err
		}
		p.need(model.KindSubnet, aws.ToString(n.SubnetId))
		for _, g := range n.Groups {
			p.need(model.KindSecurityGroup, aws.ToString(g.GroupId))
		}
		if n.Attachment != nil {
			p.need(model.KindInstance, aws.ToString(n.Attachment.InstanceId))
		}
	}
	return nil
}

func (p *pass) natGateways(ctx context.Context) error {
	const action = "ec2:DescribeNatGateways"
	pages := ec2.NewDescribeNatGatewaysPaginator(p.clients.EC2, &ec2.DescribeNatGatewaysInput{Filter: p.inVPC()},
		func(o *ec2.DescribeNatGatewaysPaginatorOptions) { o.Limit = pageSize })
	gateways, err := list(ctx, action, pages,
		func(o *ec2.DescribeNatGatewaysOutput) []ec2types.NatGateway { return o.NatGateways })
	if err != nil {
		return err
	}
	for _, n := range gateways {
		if err := p.add(model.KindNATGateway, action, n.NatGatewayId, n); err != nil {
			return err
		}
		// A deleted or failed gateway may outlive its subnet.
		if n.State != ec2types.NatGatewayStateDeleted && n.State != ec2types.NatGatewayStateFailed {
			p.need(model.KindSubnet, aws.ToString(n.SubnetId))
		}
	}
	return nil
}

func (p *pass) instances(ctx context.Context) error {
	const action = "ec2:DescribeInstances"
	// An account can hide what AWS services manage, such as EKS Auto Mode nodes,
	// and AWS then leaves it out without a word.
	pages := ec2.NewDescribeInstancesPaginator(p.clients.EC2,
		&ec2.DescribeInstancesInput{Filters: p.inVPC(), IncludeManagedResources: aws.Bool(true)},
		func(o *ec2.DescribeInstancesPaginatorOptions) { o.Limit = pageSize })
	instances, err := list(ctx, action, pages, func(o *ec2.DescribeInstancesOutput) []ec2types.Instance {
		var all []ec2types.Instance
		for _, r := range o.Reservations {
			all = append(all, r.Instances...)
		}
		return all
	})
	if err != nil {
		return err
	}
	for _, i := range instances {
		if err := p.add(model.KindInstance, action, i.InstanceId, i); err != nil {
			return err
		}
		p.need(model.KindSubnet, aws.ToString(i.SubnetId))
		for _, g := range i.SecurityGroups {
			p.need(model.KindSecurityGroup, aws.ToString(g.GroupId))
		}
		for _, n := range i.NetworkInterfaces {
			p.need(model.KindNetworkInterface, aws.ToString(n.NetworkInterfaceId))
		}
	}
	return nil
}

// databases keeps the VPC's DB instances: the call cannot filter by VPC.
func (p *pass) databases(ctx context.Context) error {
	const action = "rds:DescribeDBInstances"
	pages := rds.NewDescribeDBInstancesPaginator(p.clients.RDS, &rds.DescribeDBInstancesInput{},
		func(o *rds.DescribeDBInstancesPaginatorOptions) { o.Limit = pageSize })
	databases, err := list(ctx, action, pages,
		func(o *rds.DescribeDBInstancesOutput) []rdstypes.DBInstance { return o.DBInstances })
	if err != nil {
		return err
	}
	for _, db := range databases {
		group := db.DBSubnetGroup
		if group == nil || aws.ToString(group.VpcId) != p.vpcID {
			continue
		}
		if err := p.add(model.KindDBInstance, action, db.DBInstanceIdentifier, db); err != nil {
			return err
		}
		for _, g := range db.VpcSecurityGroups {
			p.need(model.KindSecurityGroup, aws.ToString(g.VpcSecurityGroupId))
		}
		for _, s := range group.Subnets {
			p.need(model.KindSubnet, aws.ToString(s.SubnetIdentifier))
		}
	}
	return nil
}

// notFound reports whether EKS answered that what was asked for is not there.
func notFound(err error) bool {
	var missing *ekstypes.ResourceNotFoundException
	return errors.As(err, &missing)
}

func (p *pass) eksCluster(ctx context.Context) error {
	const action = "eks:DescribeCluster"
	out, err := p.clients.EKS.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: aws.String(p.cluster)})
	switch {
	case notFound(err):
		return ErrClusterNotFound
	case err != nil:
		return callError(action, err)
	case out.Cluster == nil:
		return errNoID(action)
	}
	vpc := out.Cluster.ResourcesVpcConfig
	if vpc == nil || aws.ToString(vpc.VpcId) != p.vpcID {
		return ErrClusterOutsideVPC
	}
	if err := p.add(model.KindEKSCluster, action, out.Cluster.Name, out.Cluster); err != nil {
		return err
	}
	p.need(model.KindSubnet, vpc.SubnetIds...)
	p.need(model.KindSecurityGroup, vpc.SecurityGroupIds...)
	p.need(model.KindSecurityGroup, aws.ToString(vpc.ClusterSecurityGroupId))
	return nil
}

func (p *pass) nodegroups(ctx context.Context) error {
	const action = "eks:ListNodegroups"
	pages := eks.NewListNodegroupsPaginator(p.clients.EKS,
		&eks.ListNodegroupsInput{ClusterName: aws.String(p.cluster)},
		func(o *eks.ListNodegroupsPaginatorOptions) { o.Limit = pageSize })
	var names []string
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		switch {
		case notFound(err):
			return ErrClusterNotFound
		case err != nil:
			return callError(action, err)
		}
		names = append(names, page.Nodegroups...)
	}
	for _, name := range names {
		if err := p.nodegroup(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

func (p *pass) nodegroup(ctx context.Context, name string) error {
	const action = "eks:DescribeNodegroup"
	out, err := p.clients.EKS.DescribeNodegroup(ctx,
		&eks.DescribeNodegroupInput{ClusterName: aws.String(p.cluster), NodegroupName: aws.String(name)})
	switch {
	case notFound(err):
		return nil // deleted after the list
	case err != nil:
		return callError(action, err)
	case out.Nodegroup == nil:
		return errNoID(action)
	}
	group := out.Nodegroup
	if err := p.add(model.KindNodegroup, action, group.NodegroupName, group); err != nil {
		return err
	}
	p.need(model.KindSubnet, group.Subnets...)
	if group.Resources != nil {
		p.need(model.KindSecurityGroup, aws.ToString(group.Resources.RemoteAccessSecurityGroup))
	}
	return nil
}

func (p *pass) fargateProfiles(ctx context.Context) error {
	const action = "eks:ListFargateProfiles"
	pages := eks.NewListFargateProfilesPaginator(p.clients.EKS,
		&eks.ListFargateProfilesInput{ClusterName: aws.String(p.cluster)},
		func(o *eks.ListFargateProfilesPaginatorOptions) { o.Limit = pageSize })
	var names []string
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		switch {
		case notFound(err):
			return ErrClusterNotFound
		case err != nil:
			return callError(action, err)
		}
		names = append(names, page.FargateProfileNames...)
	}
	for _, name := range names {
		if err := p.fargateProfile(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// fargateProfile needs none of the profile's subnets: they are not kept.
func (p *pass) fargateProfile(ctx context.Context, name string) error {
	const action = "eks:DescribeFargateProfile"
	out, err := p.clients.EKS.DescribeFargateProfile(ctx,
		&eks.DescribeFargateProfileInput{ClusterName: aws.String(p.cluster), FargateProfileName: aws.String(name)})
	switch {
	case notFound(err):
		return nil // deleted after the list
	case err != nil:
		return callError(action, err)
	case out.FargateProfile == nil:
		return errNoID(action)
	}
	return p.add(model.KindFargateProfile, action, out.FargateProfile.FargateProfileName, out.FargateProfile)
}

// addon reads the VPC CNI add-on; a cluster that runs its own has none.
func (p *pass) addon(ctx context.Context) error {
	const action = "eks:DescribeAddon"
	out, err := p.clients.EKS.DescribeAddon(ctx,
		&eks.DescribeAddonInput{ClusterName: aws.String(p.cluster), AddonName: aws.String(vpcCNIAddon)})
	switch {
	case notFound(err):
		return nil
	case err != nil:
		return callError(action, err)
	case out.Addon == nil:
		return errNoID(action)
	}
	return p.add(model.KindEKSAddon, action, out.Addon.AddonName, out.Addon)
}
