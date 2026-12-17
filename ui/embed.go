// Package ui embeds the built web UI so the server can serve it.
package ui

import (
	"embed"
	"io/fs"
)

// The placeholder ui/dist/.gitkeep keeps the pattern matching before any UI build.
//
//go:embed all:dist
var dist embed.FS

// Files returns the UI build output (ui/dist/app). It is never nil; without a
// UI build it has no index.html.
func Files() fs.FS {
	sub, err := fs.Sub(dist, "dist/app")
	if err != nil {
		// Unreachable: the path is valid.
		return dist
	}
	return sub
}
