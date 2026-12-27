package model

// Transition is what changed from the baseline in force to a new result.
type Transition struct {
	// From is the baseline in force before; 0 when there was none.
	From AnalysisID
	// Causes are every input found to differ between the two results, sorted by
	// kind, then subject. Several mean that their effects cannot be told apart.
	// Empty means that none was found.
	Causes []Cause
	// Added are the endpoints only the new result has, sorted. A path with one of
	// them at either end had no path before and is not in Verdicts.
	Added []EndpointKey
	// Verdicts holds, as Changes with only Key, Before and After, every port
	// range whose verdict differs, except paths with an added endpoint. An empty
	// Before or After means that the side has no such path. The zero PathSet
	// means none differs.
	Verdicts PathSet
	// Incomparable says that the two sides' verdicts could not be compared, so
	// Added and Verdicts are unknown rather than empty.
	Incomparable bool
}

// Cause is one input that differs. Before and After describe it for a reader
// and are empty when there is nothing to show.
type Cause struct {
	Kind CauseKind `json:"kind"`
	// Subject is the SourceID, or for CauseSettings limits, profile or rules.
	Subject string `json:"subject,omitempty"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
}

// CauseKind is the closed set of causes.
type CauseKind string

const (
	// CauseCommit: a source's content differs; Before and After are revisions.
	CauseCommit CauseKind = "commit"
	// CauseSource: a source became unreadable or came back; Before and After
	// are the reason codes, comma-separated.
	CauseSource CauseKind = "source"
	// CauseRegistration: a source was registered, removed or redefined.
	CauseRegistration CauseKind = "registration"
	// CauseSettings: the limits, the cluster profile or the rules differ.
	CauseSettings CauseKind = "settings"
	// CauseVersion: SchemaVersion or AlgorithmVersion differ; Before and After
	// are the Suiro versions.
	CauseVersion CauseKind = "version"
	// CauseCollector: a collector reported another state; After is its reason
	// or message.
	CauseCollector CauseKind = "collector"
	// CauseUnknown: the inputs of the previous result cannot be read.
	CauseUnknown CauseKind = "unknown"
)
