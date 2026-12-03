package render

import (
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// limits are the result limits a job enforces.
type limits struct {
	objects int
	message int
}

// run renders req. It is a pure function of req and l: any content problem
// gives one input-level Problem alone, otherwise the objects come with
// their warnings. It does not modify req.
func run(req rpc.RenderRequest, _ limits) rpc.RenderResult {
	objects, warnings, f := build(req)
	if f != nil {
		return failed(req.Source, f)
	}
	return rpc.RenderResult{Objects: objects, Problems: warnings}
}

// build runs the stages up to assembly: tree, path, kind, objects.
func build(req rpc.RenderRequest) ([]model.Object, []model.Problem, *failure) {
	t, f := newTree(req.Files)
	if f != nil {
		return nil, nil, f
	}
	dir, f := t.root(req.Path)
	if f != nil {
		return nil, nil, f
	}
	// Kustomize and Helm are unsupported until their parts land.
	if req.Kind != model.RenderPlain {
		return nil, nil, fail(model.ReasonRenderFailed, msgUnsupportedKind, "", 0)
	}
	ms, f := plainManifests(t, dir)
	if f != nil {
		return nil, nil, f
	}
	return assemble(req, ms)
}
