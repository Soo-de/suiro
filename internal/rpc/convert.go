package rpc

import (
	"math"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
)

// convertAll maps in through f. An empty input gives nil.
func convertAll[A, B any](in []A, f func(A) B) []B {
	if len(in) == 0 {
		return nil
	}
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

// renderKindFromProto maps the wire kind; UNSPECIFIED and unknown numbers
// give the empty kind, which the render service refuses as unsupported.
func renderKindFromProto(k suirov1.RenderKind) model.RenderKind {
	switch k {
	case suirov1.RenderKind_RENDER_KIND_PLAIN:
		return model.RenderPlain
	case suirov1.RenderKind_RENDER_KIND_KUSTOMIZE:
		return model.RenderKustomize
	case suirov1.RenderKind_RENDER_KIND_HELM:
		return model.RenderHelm
	default:
		return model.RenderKind("")
	}
}

func helmFromProto(h *suirov1.HelmSource) *model.HelmSource {
	if h == nil {
		return nil
	}
	return &model.HelmSource{
		ReleaseName: h.GetReleaseName(),
		ValueFiles:  convertAll(h.GetValueFiles(), func(s string) string { return s }),
		Parameters: convertAll(h.GetParameters(), func(p *suirov1.HelmParameter) model.HelmParameter {
			return model.HelmParameter{Name: p.GetName(), Value: p.GetValue(), ForceString: p.GetForceString()}
		}),
	}
}

// originFromProto decodes an origin; a missing one is the zero Origin.
func originFromProto(o *suirov1.Origin) model.Origin {
	return model.Origin{
		Source:   model.SourceID(o.GetSourceId()),
		File:     o.GetFile(),
		Line:     int(o.GetLine()),
		Resource: o.GetResource(),
		Locator:  o.GetLocator(),
	}
}

// lineToProto sends a line outside [0, 2^31-1] as 0 rather than wrapping it.
func lineToProto(line int) int32 {
	if line < 0 || line > math.MaxInt32 {
		return 0
	}
	return int32(line) //nolint:gosec // range checked above
}

func originToProto(o model.Origin) *suirov1.Origin {
	return &suirov1.Origin{
		SourceId: string(o.Source),
		File:     o.File,
		Line:     lineToProto(o.Line),
		Resource: o.Resource,
		Locator:  o.Locator,
	}
}

func objectToProto(o model.Object) *suirov1.Object {
	return &suirov1.Object{
		Kind:   string(o.Kind),
		Key:    string(o.Key),
		Origin: originToProto(o.Origin),
		Body:   o.Body,
	}
}

func problemToProto(p model.Problem) *suirov1.Problem {
	out := &suirov1.Problem{
		Reason:  string(p.Reason),
		Subject: p.Subject,
		Message: p.Message,
	}
	if p.Origin != nil {
		out.Origin = originToProto(*p.Origin)
	}
	return out
}

// requestFromProto decodes a request; lists with no entries become nil.
func requestFromProto(r *suirov1.RenderRequest) RenderRequest {
	return RenderRequest{
		Source:    model.SourceID(r.GetSourceId()),
		Kind:      renderKindFromProto(r.GetKind()),
		Path:      r.GetPath(),
		Namespace: r.GetNamespace(),
		Helm:      helmFromProto(r.GetHelm()),
		Files: convertAll(r.GetFiles(), func(f *suirov1.File) File {
			return File{Path: f.GetPath(), Content: f.GetContent(), Truncated: f.GetTruncated()}
		}),
	}
}

func resultToProto(r RenderResult) *suirov1.RenderResponse {
	return &suirov1.RenderResponse{
		Objects:  convertAll(r.Objects, objectToProto),
		Problems: convertAll(r.Problems, problemToProto),
	}
}
