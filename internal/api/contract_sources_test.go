package api_test

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
)

func testSourcesSchema(t *testing.T, name string) *openapi3.Schema {
	t.Helper()
	ref := loadSpec(t).Components.Schemas[name]
	if ref == nil || ref.Value == nil {
		t.Fatalf("components.schemas.%s is missing", name)
	}
	return ref.Value
}

func TestSourceListSchemaShape(t *testing.T) {
	sh := shapeOf(testSourcesSchema(t, "SourceList"))
	if got := slices.Sorted(maps.Keys(sh.properties)); !slices.Equal(got, []string{"collectors", "items"}) {
		t.Errorf("properties = %v", got)
	}
	if !slices.Equal(sh.required, []string{"items"}) {
		t.Errorf("required = %v", sh.required)
	}
	f, ok := jsonFields(reflect.TypeFor[api.SourceList]())["items"]
	if !ok || f.optional {
		t.Errorf("items field = %+v, ok %v; want present and not optional", f, ok)
	}
}

func TestRegisteredSourceSchemaShape(t *testing.T) {
	sh := shapeOf(testSourcesSchema(t, "RegisteredSource"))
	props := []string{
		"application", "id", "message", "namespace", "path", "readAt", "reason", "render",
		"repoURL", "revision", "state", "targetRevision", "team",
	}
	if got := slices.Sorted(maps.Keys(sh.properties)); !slices.Equal(got, props) {
		t.Errorf("properties = %v, want %v", got, props)
	}
	required := []string{"application", "id", "namespace", "path", "render", "repoURL", "targetRevision", "team"}
	if got := slices.Sorted(slices.Values(sh.required)); !slices.Equal(got, required) {
		t.Errorf("required = %v, want %v", got, required)
	}
}

func TestSourceStateEnum(t *testing.T) {
	got := enumOf(testSourcesSchema(t, "SourceState"))
	want := values(model.SourceConnecting, model.SourceConnected, model.SourceAccessError, model.SourceReadError)
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("enum = %v, want %v", got, want)
	}
}

func TestRegisteredSourceRenderListsKnownValues(t *testing.T) {
	render := shapeOf(testSourcesSchema(t, "RegisteredSource")).properties["render"]
	if render == nil || render.Value == nil {
		t.Fatal("no render property")
	}
	listed := knownValues(render.Value.Description)
	for _, v := range values(model.RenderPlain, model.RenderKustomize, model.RenderHelm) {
		if !slices.Contains(listed, v) {
			t.Errorf("render description lacks %q: %q", v, render.Value.Description)
		}
	}
}

func TestErrorCodeKnowsEnvironmentNotFound(t *testing.T) {
	code := shapeOf(testSourcesSchema(t, "Error")).properties["code"]
	if code == nil || code.Value == nil {
		t.Fatal("no code property")
	}
	if !slices.Contains(knownValues(code.Value.Description), "environment-not-found") {
		t.Errorf("Known values lacks environment-not-found: %q", code.Value.Description)
	}
}

func TestSourceListRejectsBadBodies(t *testing.T) {
	s := testSourcesSchema(t, "SourceList")
	for _, v := range []any{nil, "text", []any{}, map[string]any{}} {
		if s.VisitJSON(v, openapi3.EnableJSONSchema2020()) == nil {
			t.Errorf("SourceList accepts %s", compact(v))
		}
	}
}

func TestSpecHasAnEmptySourceListExample(t *testing.T) {
	found := false
	for _, e := range responseExamples(t, loadSpec(t)) {
		if e.op.id != "listSources" || e.status != 200 {
			continue
		}
		if m, ok := e.value.(map[string]any); ok {
			if items, ok := m["items"].([]any); ok && len(items) == 0 {
				found = true
			}
		}
	}
	if !found {
		t.Error("listSources has no 200 example with \"items\": []")
	}
}
