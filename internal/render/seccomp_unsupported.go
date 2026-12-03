//go:build linux && !amd64 && !arm64

package render

import "errors"

// denySockets errors: there is no socket filter for this architecture.
func denySockets() error {
	return errors.New("render: no socket filter for this architecture")
}
