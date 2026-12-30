// Package awsread reads AWS network objects with read-only calls, filtered
// to the VPC and paginated, handling throttling: the AWS kinds of
// model.KeptFields (VPC, subnet, route table, Security Group, Network ACL,
// network interface, NAT gateway, instance, RDS DB instance, EKS cluster,
// node group, Fargate profile and the VPC CNI add-on) and nothing else. Each
// object is reduced to its kept fields by model.ReduceBody before it leaves
// the package, which also drops account IDs, ARNs and every tag whose key
// model.Source.KeptTagKeys does not hold, except the ones model.KeptFields
// lists.
//
// A body omits what AWS did not answer but keeps an answered false, 0, "" or
// empty list. AWS answers its lists in no fixed order, so every list outside
// ConfigurationValues is sorted. A read that names a resource it did not read
// runs a second time and takes the second answer. AWS's own error text never
// leaves the package.
package awsread
