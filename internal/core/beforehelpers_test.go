package core_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// testBeforeID is the ID every test Before carries.
const testBeforeID = 42

// testBefore returns the Analysis of b with its ID set, as a stored Before.
func testBefore(t testing.TB, b model.Bundle) model.Analysis {
	t.Helper()
	a := analyze(t, b)
	a.ID = testBeforeID
	return a
}

// testWithBefore returns b with before attached; b itself is not changed.
func testWithBefore(b model.Bundle, before model.Analysis) model.Bundle {
	b.Before = &before
	return b
}

// testOutdated is the problem inputs raises for a Before it cannot use.
func testOutdated(id model.AnalysisID) model.Problem {
	return model.Problem{Reason: model.ReasonBeforeOutdated, Subject: strconv.FormatInt(int64(id), 10)}
}

// testBrokenBefore is a Before of testBeforeBundle that core cannot use. Each
// call of broken returns a fresh Analysis that shares nothing with another.
type testBrokenBefore struct {
	name   string
	broken func(t testing.TB) model.Analysis
}

func testBrokenBefores() []testBrokenBefore {
	mutate := func(change func(a *model.Analysis)) func(t testing.TB) model.Analysis {
		return func(t testing.TB) model.Analysis {
			t.Helper()
			a := testBefore(t, testBeforeBundle(t))
			change(&a)
			return a
		}
	}
	return []testBrokenBefore{
		{"algorithm version", mutate(func(a *model.Analysis) { a.AlgorithmVersion++ })},
		{"schema version", mutate(func(a *model.Analysis) { a.SchemaVersion++ })},
		{"status failed", mutate(func(a *model.Analysis) { a.Status = model.AnalysisFailed })},
		{"status no_preview", mutate(func(a *model.Analysis) { a.Status = model.AnalysisNoPreview })},
		{"status empty", mutate(func(a *model.Analysis) { a.Status = "" })},
		{"no ID", mutate(func(a *model.Analysis) { a.ID = 0 })},
		{"endpoints out of order", mutate(func(a *model.Analysis) {
			a.Endpoints[0], a.Endpoints[1] = a.Endpoints[1], a.Endpoints[0]
		})},
		{"path end not among endpoints", mutate(func(a *model.Analysis) {
			a.Paths[0].Key.Source = "missing/endpoint"
		})},
		{"a path of a pair removed", mutate(func(a *model.Analysis) {
			a.Paths = a.Paths[1:]
		})},
	}
}

// testBeforeBundle is the bundle every broken Before is made from.
func testBeforeBundle(t testing.TB) model.Bundle {
	t.Helper()
	return lab(t, deploy("default", "web", "", ""), deploy("default", "api", "", ""))
}

// testExplainKey is a path of testBeforeBundle.
func testExplainKey() model.PathKey {
	return pathKey(web, api, model.ProtocolTCP, 0, 65535)
}

// testAnalyzeBoth runs Analyze and Explain on b over roomy limits and returns
// both results with their errors.
func testAnalyzeBoth(t testing.TB, b model.Bundle, k model.PathKey) (model.Analysis, model.PathDetail, error, error) {
	t.Helper()
	an := newAnalyzerWith(t, adapters(), roomy())
	a, aerr := try(context.Background(), t, an, b)
	d, derr := tryExplain(context.Background(), t, an, b, k)
	return a, d, aerr, derr
}
