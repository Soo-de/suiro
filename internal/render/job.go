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
func run(req rpc.RenderRequest, l limits) rpc.RenderResult {
	_ = l
	_, _, f := build(req)
	if f != nil {
		return failed(req.Source, f)
	}
	return rpc.RenderResult{}
}

// build runs the stages up to assembly: tree, path, kind.
func build(req rpc.RenderRequest) ([]model.Object, []model.Problem, *failure) {
	t, f := newTree(req.Files)
	if f != nil {
		return nil, nil, f
	}
	if _, f = t.root(req.Path); f != nil {
		return nil, nil, f
	}
	// Every kind is unsupported until the plain renderer lands.
	return nil, nil, fail(model.ReasonRenderFailed, msgUnsupportedKind, "", 0)
}
