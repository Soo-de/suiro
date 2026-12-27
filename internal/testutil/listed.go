package testutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// Listed is an analysis with its rows as lists. Tests read and write rows
// only through it, so that only this file knows how an analysis carries them.
// The embedded Analysis holds the header; its own row fields are empty.
type Listed struct {
	model.Analysis
	Paths   []model.Path
	Changes []model.Change
}

// List returns a with its rows as lists, which share a's memory. Lists that
// were not read stay nil.
func List(tb testing.TB, a model.Analysis) Listed {
	tb.Helper()
	l := Listed{Analysis: a, Paths: a.Paths, Changes: a.Changes}
	l.Analysis.Paths, l.Analysis.Changes = nil, nil
	return l
}

// ToModel returns the analysis of l with its rows, as production code takes it.
func (l Listed) ToModel(tb testing.TB) model.Analysis {
	tb.Helper()
	return l.whole()
}

// Validate is model.Analysis.Validate over the header and the rows of l.
func (l Listed) Validate() error { return l.whole().Validate() }

// MarshalJSON writes the JSON of an analysis with its lists.
func (l Listed) MarshalJSON() ([]byte, error) { return json.Marshal(l.whole()) }

func (l Listed) whole() model.Analysis {
	a := l.Analysis
	a.Paths, a.Changes = l.Paths, l.Changes
	return a
}

// DecodeListed reads the JSON of one analysis with its lists. An unknown field
// or data after the analysis fails tb.
func DecodeListed(tb testing.TB, data []byte) Listed {
	tb.Helper()
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var a model.Analysis
	if err := d.Decode(&a); err != nil {
		tb.Fatalf("decode analysis: %v", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		tb.Fatal("decode analysis: data after the analysis")
	}
	return List(tb, a)
}

// BundleJSON writes b as a bundle file, Before included with its lists.
func BundleJSON(tb testing.TB, b model.Bundle) []byte {
	tb.Helper()
	data, err := json.Marshal(b)
	if err != nil {
		tb.Fatalf("marshal bundle: %v", err)
	}
	return data
}
