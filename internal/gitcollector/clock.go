package gitcollector

import "time"

// Clock is the time a Service schedules by; every wait goes through Timer.
type Clock interface {
	Now() time.Time
	// Timer returns a channel that receives once the clock reaches at (at once when at is not after Now) and a func that stops it.
	Timer(at time.Time) (<-chan time.Time, func())
}

// systemClock is the wall clock, the only place a Service touches package time's timers.
type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Timer relies on time.NewTimer firing at once for a negative duration.
func (systemClock) Timer(at time.Time) (<-chan time.Time, func()) {
	t := time.NewTimer(time.Until(at))
	return t.C, func() { t.Stop() }
}
