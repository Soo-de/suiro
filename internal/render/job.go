package render

import (
	"encoding/json"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// limits are the result limits a job enforces.
type limits struct {
	objects      int
	message      int
	expectations int // entries in one expectations file
}

// run renders req. It is a pure function of req and l: any content problem
// gives one input-level Problem alone, otherwise the objects come with
// their warnings. It does not modify req.
func run(req rpc.RenderRequest, l limits) rpc.RenderResult {
	objects, warnings, f := build(req, l.expectations)
	if f == nil && len(objects) > l.objects {
		f = fail(model.ReasonRenderLimit, msgTooManyObjects, "", 0)
	}
	if f != nil {
		return failed(req.Source, f)
	}
	res := rpc.RenderResult{Objects: objects, Problems: warnings}
	if b, err := json.Marshal(res); err != nil || len(b) > l.message {
		return failed(req.Source, fail(model.ReasonRenderLimit, msgResultTooBig, "", 0))
	}
	return res
}

// build runs the stages up to assembly: tree, path, kind, objects, then the
// expectations file, whose objects and warning follow the manifests'.
func build(req rpc.RenderRequest, entryLimit int) ([]model.Object, []model.Problem, *failure) {
	t, f := newTree(req.Files)
	if f != nil {
		return nil, nil, f
	}
	dir, f := t.root(req.Path)
	if f != nil {
		return nil, nil, f
	}
	var ms []manifest
	switch req.Kind {
	case model.RenderPlain:
		ms, f = plainManifests(t, dir)
	case model.RenderKustomize:
		ms, f = kustomizeManifests(t, dir)
	case model.RenderHelm:
		ms, f = helmManifests(req, t, dir)
	default:
		// Jsonnet is unsupported.
		return nil, nil, fail(model.ReasonRenderFailed, msgUnsupportedKind, "", 0)
	}
	if f != nil {
		return nil, nil, f
	}
	objects, warnings, f := assemble(req, ms)
	if f != nil {
		return nil, nil, f
	}
	entries, invalid, f := expectations(req, t, dir, entryLimit)
	if f != nil {
		return nil, nil, f
	}
	return append(objects, entries...), append(warnings, invalid...), nil
}
