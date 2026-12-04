package render_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/render"
	"github.com/Soo-de/suiro/internal/rpc"
)

const wantUTF8Source model.SourceID = "git:shop/web"

const wantUTF8Policy = `apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: deny%d
spec:
  podSelector: {}
  policyTypes: [Ingress]
`

func testUTF8Service(t *testing.T) *render.Service {
	t.Helper()
	s, err := render.New(render.Options{
		Timeout: 30 * time.Second, MemoryLimit: 1 << 30, Workers: 1,
		ObjectLimit: 1000, MessageLimit: 1 << 20, ExpectationsLimit: 100,
		TempDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func testUTF8Request(paths ...string) rpc.RenderRequest {
	req := rpc.RenderRequest{Source: wantUTF8Source, Kind: model.RenderPlain, Path: "app", Namespace: "shop"}
	for i, p := range paths {
		// A distinct name per file keeps the objects' keys unique.
		req.Files = append(req.Files, rpc.File{Path: p, Content: []byte(fmt.Sprintf(wantUTF8Policy, i))})
	}
	return req
}

func TestRenderRefusesPathThatIsNotUTF8(t *testing.T) {
	tests := []struct {
		name  string
		paths []string
	}{
		{"invalid byte", []string{"app/\xff.yaml"}},
		{"truncated sequence", []string{"app/caf\xc3.yaml"}},
		{"valid file next to an invalid one", []string{"app/ok.yaml", "app/\xfe\xfe.yaml"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := testUTF8Service(t).Render(context.Background(), testUTF8Request(tt.paths...))
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			want := rpc.RenderResult{Problems: []model.Problem{{
				Reason: model.ReasonRenderFailed, Subject: string(wantUTF8Source), Message: "invalid file path in the request",
			}}}
			if !reflect.DeepEqual(res, want) {
				t.Errorf("result = %+v, want %+v", res, want)
			}
		})
	}
}

func TestRenderAcceptsNonASCIIPath(t *testing.T) {
	res, err := testUTF8Service(t).Render(context.Background(), testUTF8Request("app/café.yaml"))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if len(res.Problems) != 0 {
		t.Errorf("problems = %+v, want none", res.Problems)
	}
	if len(res.Objects) != 1 || !strings.HasSuffix(string(res.Objects[0].Kind), "/NetworkPolicy") || res.Objects[0].Origin.File != "app/café.yaml" {
		t.Errorf("objects = %+v, want one NetworkPolicy from app/café.yaml", res.Objects)
	}
}
