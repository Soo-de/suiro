// Package clusterread reads the Namespace objects of a cluster with paginated
// list calls, the only requests it makes. Each object is reduced to its
// identity fields and labels by model.ReduceBody before it leaves the package.
// client-go's error text, which can hold addresses, never leaves it either.
// Importing the package turns off klog, client-go's logger, for the process.
package clusterread
