// Package cloudcollector is the cloud-collector service; it implements
// rpc.Collector for aws and cluster sources. It reads the AWS network
// through awsread and the Namespace objects of the cluster it runs in through
// clusterread, whose ClusterRole allows list and watch on namespaces and
// nothing else, both on a schedule and on request, and returns snapshots to
// the server. It never sees pull request content. Watching, polling and what a
// failed read changes are package collector's.
//
// Each environment's aws source may be read with a role of its own (see
// ParseRoles and NewAWSReaders). Access errors are those of the identity; every
// other failure is a read error. No status message holds AWS's or
// client-go's words.
package cloudcollector
