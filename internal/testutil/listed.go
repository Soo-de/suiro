package testutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

// Listed is an analysis with its rows as lists. Tests read and write rows
// only through it, so that only this file knows how an analysis carries them.
// The embedded Analysis holds the header; its own Paths are the zero PathSet.
type Listed struct {
	model.Analysis
	Paths   []model.Path
	Changes []model.Change
}

// List returns a with its rows as lists. Both are nil when a's rows were not
// read; otherwise Paths is never nil, and Changes is nil when there are none.
// Rows share reasons and class pair lists with each other, but no memory with a.
// A set that cannot be read fails tb.
func List(tb testing.TB, a model.Analysis) Listed {
	tb.Helper()
	l := Listed{Analysis: a}
	l.Analysis.Paths = model.PathSet{}
	if unread(a.Paths) {
		return l
	}
	var err error
	if l.Paths, l.Changes, err = pathset.Unpack(a.Paths); err != nil {
		tb.Fatalf("list analysis: %v", err)
	}
	if l.Paths == nil {
		l.Paths = []model.Path{}
	}
	return l
}

func unread(s model.PathSet) bool {
	return s.Format == 0 && s.Dictionary == nil && s.Packets == nil
}

// ToModel returns the analysis of l with its rows, as production code takes it.
// Nil lists give the zero PathSet, which means "not read". Rows that break an
// invariant are packed as they are, sources out of order included; what a packet
// cannot hold (rows of one source out of order or in two runs) fails tb.
func (l Listed) ToModel(tb testing.TB) model.Analysis {
	tb.Helper()
	a := l.Analysis
	a.Paths = model.PathSet{}
	if l.Paths == nil && l.Changes == nil {
		return a
	}
	w := pathset.NewWriter(a)
	err := l.eachSource(w.Add)
	if err == nil {
		a.Paths, err = w.Finish()
	}
	if err != nil {
		tb.Fatalf("pack analysis: %v", err)
	}
	return a
}

// eachSource calls fn with each source's run of rows, the lower source first
// where the two lists' next runs differ.
func (l Listed) eachSource(fn func(model.EndpointKey, []model.Path, []model.Change) error) error {
	paths, changes := l.Paths, l.Changes
	for len(paths) > 0 || len(changes) > 0 {
		var source model.EndpointKey
		switch {
		case len(changes) == 0:
			source = paths[0].Key.Source
		case len(paths) == 0:
			source = changes[0].Key.Source
		default:
			source = min(paths[0].Key.Source, changes[0].Key.Source)
		}
		n, m := 0, 0
		for n < len(paths) && paths[n].Key.Source == source {
			n++
		}
		for m < len(changes) && changes[m].Key.Source == source {
			m++
		}
		if err := fn(source, paths[:n], changes[:m]); err != nil {
			return err
		}
		paths, changes = paths[n:], changes[m:]
	}
	return nil
}

// Validate is pathset.Validate for lists, without packing them: the header, the
// order of the sources and model.RowCheck over the rows of each. Lists that were
// not read are not checked.
func (l Listed) Validate() error {
	if err := l.Analysis.Validate(); err != nil {
		return err
	}
	check := model.NewRowCheck(l.Endpoints)
	var previous model.EndpointKey
	first := true
	return l.eachSource(func(source model.EndpointKey, paths []model.Path, changes []model.Change) error {
		if !first && source <= previous {
			return fmt.Errorf("source %q after %q: out of order or repeated", source, previous)
		}
		first, previous = false, source
		return check.Source(paths, changes)
	})
}

// listedDocument is model.Analysis with lists in place of its Paths, under the
// keys "paths" and "changes". It is built from the type, so that no field a test
// compares or decodes can be missing here.
var listedDocument = func() reflect.Type {
	var fields []reflect.StructField
	header := reflect.TypeFor[model.Analysis]()
	for i := range header.NumField() {
		if f := header.Field(i); f.Name != "Paths" {
			fields = append(fields, f)
			continue
		}
		fields = append(fields,
			reflect.StructField{Name: "Paths", Type: reflect.TypeFor[[]model.Path](), Tag: `json:"paths"`},
			reflect.StructField{Name: "Changes", Type: reflect.TypeFor[[]model.Change](), Tag: `json:"changes,omitempty"`})
	}
	return reflect.StructOf(fields)
}()

// MarshalJSON writes the JSON of an analysis with its lists.
func (l Listed) MarshalJSON() ([]byte, error) {
	document := reflect.New(listedDocument).Elem()
	header := reflect.ValueOf(l.Analysis)
	for i := range header.NumField() {
		if name := header.Type().Field(i).Name; name != "Paths" {
			document.FieldByName(name).Set(header.Field(i))
		}
	}
	document.FieldByName("Paths").Set(reflect.ValueOf(l.Paths))
	document.FieldByName("Changes").Set(reflect.ValueOf(l.Changes))
	return json.Marshal(document.Interface())
}

// DecodeListed reads the JSON of one analysis with its lists. An unknown field
// or data after the analysis fails tb.
func DecodeListed(tb testing.TB, data []byte) Listed {
	tb.Helper()
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	document := reflect.New(listedDocument)
	if err := d.Decode(document.Interface()); err != nil {
		tb.Fatalf("decode analysis: %v", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		tb.Fatal("decode analysis: data after the analysis")
	}
	var l Listed
	header := reflect.ValueOf(&l.Analysis).Elem()
	for i := range header.NumField() {
		if name := header.Type().Field(i).Name; name != "Paths" {
			header.Field(i).Set(document.Elem().FieldByName(name))
		}
	}
	l.Paths = document.Elem().FieldByName("Paths").Interface().([]model.Path)
	l.Changes = document.Elem().FieldByName("Changes").Interface().([]model.Change)
	return l
}

// BundleJSON writes b as a bundle file, Before included with its lists.
func BundleJSON(tb testing.TB, b model.Bundle) []byte {
	tb.Helper()
	file := struct {
		model.Bundle
		Before *Listed `json:"before,omitempty"`
	}{Bundle: b}
	if b.Before != nil {
		before := List(tb, *b.Before)
		file.Before = &before
	}
	data, err := json.Marshal(file)
	if err != nil {
		tb.Fatalf("marshal bundle: %v", err)
	}
	return data
}
