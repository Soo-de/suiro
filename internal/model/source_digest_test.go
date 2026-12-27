package model_test

// An analysis keeps a digest of each registered source instead of the source
// (see FileAPIVersion). The fields are found by reflection, so that one added
// later cannot be left out of the digest unnoticed.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// testSourceFill sets every field under v to a value that is not zero.
func testSourceFill(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString("x-" + path)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		testSourceFill(t, v.Elem(), path)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		testSourceFill(t, v.Index(0), path+"[0]")
	case reflect.Struct:
		for i := range v.NumField() {
			testSourceFill(t, v.Field(i), path+"."+v.Type().Field(i).Name)
		}
	default:
		t.Fatalf("%s is a %s, which this test cannot fill yet", path, v.Kind())
	}
}

// testSourceChanges are the single changes under v: every leaf with another
// value, every pointer unset and every list made empty or longer. Each is
// applied to a fresh source by following steps from its root.
func testSourceChanges(v reflect.Value, path string, at func(reflect.Value) reflect.Value,
	add func(name string, change func(root reflect.Value))) {
	set := func(name string, change func(reflect.Value)) {
		add(name, func(root reflect.Value) { change(at(root)) })
	}
	switch v.Kind() {
	case reflect.String:
		set(path, func(f reflect.Value) { f.SetString(f.String() + "-other") })
	case reflect.Bool:
		set(path, func(f reflect.Value) { f.SetBool(!f.Bool()) })
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		set(path, func(f reflect.Value) { f.SetInt(f.Int() + 1) })
	case reflect.Pointer:
		set(path+" unset", func(f reflect.Value) { f.SetZero() })
		testSourceChanges(v.Elem(), path, func(root reflect.Value) reflect.Value { return at(root).Elem() }, add)
	case reflect.Slice:
		set(path+" emptied", func(f reflect.Value) { f.SetZero() })
		set(path+" longer", func(f reflect.Value) { f.Set(reflect.Append(f, f.Index(0))) })
		testSourceChanges(v.Index(0), path+"[0]", func(root reflect.Value) reflect.Value { return at(root).Index(0) }, add)
	case reflect.Struct:
		for i := range v.NumField() {
			testSourceChanges(v.Field(i), path+"."+v.Type().Field(i).Name,
				func(root reflect.Value) reflect.Value { return at(root).Field(i) }, add)
		}
	}
}

func testSourceFull(t *testing.T) model.Source {
	t.Helper()
	var src model.Source
	testSourceFill(t, reflect.ValueOf(&src).Elem(), "Source")
	return src
}

func testSourceAnalyzed(t *testing.T, src model.Source) model.AnalyzedSource {
	t.Helper()
	got, err := model.NewAnalyzedSource(src)
	if err != nil {
		t.Fatalf("NewAnalyzedSource: %v", err)
	}
	return got
}

func TestAnalyzedSourceDefinitionCoversEveryField(t *testing.T) {
	full := testSourceFull(t)
	base := testSourceAnalyzed(t, full)
	if base.ID != full.ID || !slices.Equal(base.KeptTagKeys, full.KeptTagKeys) || base.Definition == "" {
		t.Fatalf("NewAnalyzedSource = %+v, want ID %q, KeptTagKeys %v and a Definition", base, full.ID, full.KeptTagKeys)
	}
	if again := testSourceAnalyzed(t, testSourceFull(t)); again.Definition != base.Definition {
		t.Fatalf("equal sources give %q and %q", base.Definition, again.Definition)
	}

	changes := 0
	testSourceChanges(reflect.ValueOf(full), "Source", func(root reflect.Value) reflect.Value { return root },
		func(name string, change func(reflect.Value)) {
			changes++
			t.Run(name, func(t *testing.T) {
				src := testSourceFull(t)
				change(reflect.ValueOf(&src).Elem())
				if reflect.DeepEqual(src, testSourceFull(t)) {
					t.Fatal("setup: nothing changed")
				}
				got := testSourceAnalyzed(t, src).Definition
				if isKeptTagKeys(name) {
					if got != base.Definition {
						t.Errorf("Definition changed with %s, which comes from the profile", name)
					}
				} else if got == base.Definition {
					t.Errorf("Definition did not change with %s", name)
				}
			})
		})
	if changes == 0 {
		t.Fatal("setup: no change was tried")
	}
}

func isKeptTagKeys(change string) bool {
	return slices.Contains([]string{
		"Source.KeptTagKeys emptied", "Source.KeptTagKeys longer", "Source.KeptTagKeys[0]",
	}, change)
}

func TestAnalyzedSourceNilAndEmptyListsAreAlike(t *testing.T) {
	with := func(empty bool) model.AnalyzedSource {
		src := testSourceFull(t)
		src.KeptTagKeys, src.Git.Helm.ValueFiles, src.Git.Helm.Parameters = nil, nil, nil
		if empty {
			src.KeptTagKeys, src.Git.Helm.ValueFiles = []string{}, []string{}
			src.Git.Helm.Parameters = []model.HelmParameter{}
		}
		return testSourceAnalyzed(t, src)
	}
	none, empty := with(false), with(true)
	if none.Definition != empty.Definition {
		t.Errorf("nil lists give %q, empty lists %q", none.Definition, empty.Definition)
	}
	if len(none.KeptTagKeys) != 0 || len(empty.KeptTagKeys) != 0 {
		t.Errorf("KeptTagKeys = %v and %v, want none", none.KeptTagKeys, empty.KeptTagKeys)
	}
}

func TestAnalyzedSourceSharesNothingWithTheSource(t *testing.T) {
	src := testSourceFull(t)
	got := testSourceAnalyzed(t, src)
	if !reflect.DeepEqual(src, testSourceFull(t)) {
		t.Errorf("NewAnalyzedSource changed its argument: %+v", src)
	}
	want := slices.Clone(got.KeptTagKeys)
	src.KeptTagKeys[0] = "scribbled"
	if !slices.Equal(got.KeptTagKeys, want) {
		t.Errorf("KeptTagKeys = %v after the source changed, want %v", got.KeptTagKeys, want)
	}
}
