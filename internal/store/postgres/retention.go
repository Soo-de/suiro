package postgres

import "time"

// bodyTouch is how old a body's last use must be for a load to record a new
// one.
const bodyTouch = time.Hour

// now is the store's clock at the precision timestamps are stored with, so
// that stored times and cutoffs compare exactly.
func (s *Store) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }
