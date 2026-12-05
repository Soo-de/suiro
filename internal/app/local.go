package app

import "time"

// The limits of local mode's folder read: the programs' defaults.
const (
	localRenderTimeout     = 30 * time.Second
	localRenderMemory      = 512 << 20
	localRenderWorkers     = 2
	localObjectLimit       = 10000
	localMessageLimit      = 64 << 20
	localExpectationsLimit = 200
	localFileLimit         = 5 << 20
	localArchiveLimit      = 512 << 20
	localFileMax           = 1 << 20 // a registrations or profile file
)
