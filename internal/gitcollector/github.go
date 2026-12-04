package gitcollector

// Wire limits.
const (
	maxAnswerBytes  = 1 << 20
	maxTreeBytes    = 64 << 20
	maxMessageBytes = 200
	maxTrailerBytes = 1 << 20
)
