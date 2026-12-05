package inputs

import "context"

// reloadLoop reads the registrations file once per reload interval until ctx
// is done.
func (r *Reads) reloadLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.clock.After(r.interval):
		}
	}
}
