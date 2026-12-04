package render

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
)

var errNoNetwork = errors.New("render: a render job has no network")

// remoteAttempted records that something in the process tried to go remote.
var remoteAttempted atomic.Bool

// denyNetwork shuts the calling process off from the network, for good. The
// default HTTP transport and resolver fail without sending a packet; on Linux
// the kernel also refuses every socket except Unix-domain ones, and io_uring.
// It errors when that kernel guard cannot be installed.
func denyNetwork() error {
	refuse := func(context.Context, string, string) (net.Conn, error) {
		remoteAttempted.Store(true)
		return nil, errNoNetwork
	}
	http.DefaultTransport = &http.Transport{DialContext: refuse, DialTLSContext: refuse}
	net.DefaultResolver.PreferGo = true
	net.DefaultResolver.Dial = refuse
	return denySockets()
}
