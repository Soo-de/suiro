package api

import "github.com/Soo-de/suiro/internal/model"

// NewEnvironment returns the view of the environment name from its baseline
// analyses, oldest first. The refs in the result are copies: they never point
// into baselines.
func NewEnvironment(name string, baselines []AnalysisRef) Environment {
	env := Environment{Name: name}
	for i := len(baselines) - 1; i >= 0; i-- {
		if s := baselines[i].Status; s == model.AnalysisDone || s == model.AnalysisPartial {
			ref := baselines[i]
			env.Baseline = &ref
			break
		}
	}
	if n := len(baselines); n > 0 {
		if s := baselines[n-1].Status; s != model.AnalysisDone && s != model.AnalysisPartial {
			ref := baselines[n-1]
			env.LatestAttempt = &ref
		}
	}
	return env
}
