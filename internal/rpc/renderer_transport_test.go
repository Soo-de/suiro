package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	suirov1 "github.com/Soo-de/suiro/internal/gen/suiro/v1"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const testSource model.SourceID = "git:shop/web"

func testRender(t *testing.T, c *rpc.RendererClient, req rpc.RenderRequest) rpc.RenderResult {
	t.Helper()
	res, err := c.Render(context.Background(), req)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return res
}

func testRawConn(t *testing.T, addr string, opts ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	opts = append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, opts...)
	cc, err := grpc.NewClient(addr, opts...)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return cc
}

// wantSingleProblem checks the in-process shape of a refusal: nil error and
// one Problem with Subject = Source, no Origin and no objects.
func wantSingleProblem(t *testing.T, res rpc.RenderResult, err error, reason model.ReasonCode, msg string) {
	t.Helper()
	if err != nil {
		t.Fatalf("Render error = %v, want nil", err)
	}
	want := rpc.RenderResult{Problems: []model.Problem{{Reason: reason, Subject: string(testSource), Message: msg}}}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("result = %+v, want %+v", res, want)
	}
}

func testPlainRequest() rpc.RenderRequest {
	return rpc.RenderRequest{Source: testSource, Kind: model.RenderPlain, Path: "a"}
}

func TestRequestRoundTrip(t *testing.T) {
	binary := []byte{0, 1, 0xff, 0xfe, 'a', 0, 0xc3}
	full := rpc.RenderRequest{
		Source: testSource, Path: "deploy", Namespace: "shop",
		Helm: &model.HelmSource{
			ReleaseName: "web",
			ValueFiles:  []string{"b.yaml", "a.yaml", "c.yaml"},
			Parameters: []model.HelmParameter{
				{Name: "z", Value: "1", ForceString: true},
				{Name: "a", Value: "2"},
			},
		},
		Files: []rpc.File{
			{Path: "z.yaml", Content: []byte("x: 1\n")},
			{Path: "bin/b", Content: binary},
			{Path: "big.bin", Truncated: true},
			{Path: "app/café.yaml", Content: []byte("  \n")},
		},
	}
	for _, kind := range []model.RenderKind{model.RenderPlain, model.RenderKustomize, model.RenderHelm} {
		t.Run(string(kind), func(t *testing.T) {
			f := &testFake{}
			req := full
			req.Kind = kind
			testRender(t, testPair(t, f), req)
			if got := f.lastRequest(t); !reflect.DeepEqual(got, req) {
				t.Errorf("renderer got %+v, want %+v", got, req)
			}
		})
	}
}

func TestRequestNilnessAndEmptiness(t *testing.T) {
	tests := []struct {
		name string
		req  rpc.RenderRequest
	}{
		{"helm nil, no files", testPlainRequest()},
		{"helm non-nil and empty", rpc.RenderRequest{Source: testSource, Kind: model.RenderHelm, Path: "a", Helm: &model.HelmSource{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &testFake{}
			testRender(t, testPair(t, f), tt.req)
			got := f.lastRequest(t)
			if (got.Helm == nil) != (tt.req.Helm == nil) {
				t.Fatalf("Helm = %v, want nil-ness of %v", got.Helm, tt.req.Helm)
			}
			if got.Helm != nil && (got.Helm.ValueFiles != nil || got.Helm.Parameters != nil || got.Helm.ReleaseName != "") {
				t.Errorf("Helm = %+v, want empty with nil lists", got.Helm)
			}
			if got.Files != nil {
				t.Errorf("Files = %#v, want nil", got.Files)
			}
		})
	}

	t.Run("empty slices and content arrive nil", func(t *testing.T) {
		f := &testFake{}
		req := rpc.RenderRequest{
			Source: testSource, Kind: model.RenderHelm, Path: "a",
			Helm:  &model.HelmSource{ValueFiles: []string{}, Parameters: []model.HelmParameter{}},
			Files: []rpc.File{{Path: "e.yaml", Content: []byte{}}},
		}
		testRender(t, testPair(t, f), req)
		got := f.lastRequest(t)
		if got.Helm == nil || got.Helm.ValueFiles != nil || got.Helm.Parameters != nil {
			t.Errorf("Helm = %+v, want non-nil with nil lists", got.Helm)
		}
		if len(got.Files) != 1 || got.Files[0].Content != nil || got.Files[0].Path != "e.yaml" {
			t.Errorf("Files = %#v, want one file with nil Content", got.Files)
		}
	})
}

func TestKindMapping(t *testing.T) {
	for _, kind := range []model.RenderKind{"jsonnet", ""} {
		t.Run("model "+strconv.Quote(string(kind)), func(t *testing.T) {
			f := &testFake{}
			req := testPlainRequest()
			req.Kind = kind
			testRender(t, testPair(t, f), req)
			if got := f.lastRequest(t).Kind; got != "" {
				t.Errorf("Kind = %q, want empty", got)
			}
		})
	}
	for _, n := range []int32{0, 99} {
		t.Run("raw "+strconv.Itoa(int(n)), func(t *testing.T) {
			f := &testFake{}
			cc := testRawConn(t, testServe(t, f, testLimit))
			_, err := suirov1.NewRendererServiceClient(cc).Render(context.Background(),
				&suirov1.RenderRequest{SourceId: string(testSource), Kind: suirov1.RenderKind(n), Path: "a"})
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			if got := f.lastRequest(t).Kind; got != "" {
				t.Errorf("Kind = %q, want empty", got)
			}
		})
	}
}

func TestResultRoundTrip(t *testing.T) {
	want := rpc.RenderResult{
		Objects: []model.Object{
			{
				Kind: "NetworkPolicy", Key: "NetworkPolicy/shop/deny",
				Origin: model.Origin{Source: testSource, File: "a/np.yaml", Line: 3, Resource: "r-1", Locator: "spec.ingress[0]"},
				Body:   json.RawMessage("{\n \"a\": 1 }\n"),
			},
			{Kind: "Service", Key: "Service/shop/web", Body: json.RawMessage(`{"x":"y"}`)},
		},
		Problems: []model.Problem{
			{Reason: model.ReasonRenderFailed, Subject: "s", Message: "m"},
			{Reason: model.ReasonNamespaceMismatch, Subject: "t", Origin: &model.Origin{}},
			{Reason: model.ReasonRenderLimit, Subject: "u", Origin: &model.Origin{Source: "x", File: "f", Line: 9, Resource: "r", Locator: "l"}},
		},
	}
	f := &testFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) { return want, nil }}
	got := testRender(t, testPair(t, f), testPlainRequest())
	if !reflect.DeepEqual(got, want) {
		t.Errorf("result = %+v, want %+v", got, want)
	}
	if got.Problems[0].Origin != nil {
		t.Error("nil Problem.Origin arrived non-nil")
	}
	if got.Problems[1].Origin == nil {
		t.Error("zero Problem.Origin arrived nil")
	}
}

func TestEmptyResultListsArriveNil(t *testing.T) {
	f := &testFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
		return rpc.RenderResult{Objects: []model.Object{}, Problems: []model.Problem{}}, nil
	}}
	got := testRender(t, testPair(t, f), testPlainRequest())
	if got.Objects != nil || got.Problems != nil {
		t.Errorf("result = %#v, want nil lists", got)
	}
}

func TestOriginLine(t *testing.T) {
	tests := []struct{ in, want int }{
		{0, 0}, {1, 1}, {math.MaxInt32, math.MaxInt32},
		{math.MaxInt32 + 1, 0}, {-1, 0}, {math.MaxInt64, 0}, {math.MinInt64, 0},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.in), func(t *testing.T) {
			f := &testFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
				return rpc.RenderResult{
					Objects:  []model.Object{{Kind: "Service", Key: "Service/a/b", Origin: model.Origin{Line: tt.in}, Body: json.RawMessage(`{}`)}},
					Problems: []model.Problem{{Reason: model.ReasonRenderFailed, Origin: &model.Origin{Line: tt.in}}},
				}, nil
			}}
			got := testRender(t, testPair(t, f), testPlainRequest())
			if got.Objects[0].Origin.Line != tt.want || got.Problems[0].Origin.Line != tt.want {
				t.Errorf("lines = %d, %d, want %d", got.Objects[0].Origin.Line, got.Problems[0].Origin.Line, tt.want)
			}
		})
	}
}

func TestObjectOriginAlwaysSent(t *testing.T) {
	f := &testFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
		return rpc.RenderResult{Objects: []model.Object{{Kind: "Service", Key: "Service/a/b", Body: json.RawMessage(`{}`)}}}, nil
	}}
	cc := testRawConn(t, testServe(t, f, testLimit))
	resp, err := suirov1.NewRendererServiceClient(cc).Render(context.Background(), &suirov1.RenderRequest{Path: "a"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if len(resp.GetObjects()) != 1 || resp.GetObjects()[0].GetOrigin() == nil {
		t.Errorf("Object.Origin must always be sent, got %+v", resp.GetObjects())
	}
}

func TestRendererErrors(t *testing.T) {
	const marker = "planted-marker-4711"
	tests := []struct {
		name string
		err  error
		code codes.Code
		msg  string
	}{
		{"canceled", context.Canceled, codes.Canceled, "render canceled"},
		{"deadline", context.DeadlineExceeded, codes.DeadlineExceeded, "render deadline exceeded"},
		{"other", errors.New(marker), codes.Internal, "render failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &testFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
				return rpc.RenderResult{Problems: []model.Problem{{Reason: model.ReasonRenderFailed}}}, tt.err
			}}
			res, err := testPair(t, f).Render(context.Background(), testPlainRequest())
			if err == nil {
				t.Fatal("Render error = nil")
			}
			if !reflect.DeepEqual(res, rpc.RenderResult{}) {
				t.Errorf("result = %+v, want zero", res)
			}
			if got := status.Code(err); got != tt.code {
				t.Errorf("code = %v, want %v (%v)", got, tt.code, err)
			}
			if !strings.Contains(err.Error(), tt.msg) {
				t.Errorf("error = %q, want message %q", err, tt.msg)
			}
			if !strings.HasPrefix(err.Error(), "rpc: render: ") {
				t.Errorf("error = %q, want prefix \"rpc: render: \"", err)
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error %v must not match a context error", err)
			}
			if strings.Contains(err.Error(), marker) {
				t.Errorf("error %q leaks the renderer's text", err)
			}
		})
	}
}

func TestCallerContext(t *testing.T) {
	t.Run("canceled mid-call", func(t *testing.T) {
		started := make(chan struct{})
		done := make(chan struct{})
		f := &testFake{fn: func(ctx context.Context, _ rpc.RenderRequest) (rpc.RenderResult, error) {
			close(started)
			<-ctx.Done()
			close(done)
			return rpc.RenderResult{}, ctx.Err()
		}}
		c := testPair(t, f)
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-started; cancel() }()
		res, err := c.Render(ctx, testPlainRequest())
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want context.Canceled", err)
		}
		if !reflect.DeepEqual(res, rpc.RenderResult{}) {
			t.Errorf("result = %+v, want zero", res)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the renderer's ctx was not canceled")
		}
	})

	t.Run("deadline passes", func(t *testing.T) {
		f := &testFake{fn: func(ctx context.Context, _ rpc.RenderRequest) (rpc.RenderResult, error) {
			<-ctx.Done()
			return rpc.RenderResult{}, ctx.Err()
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := testPair(t, f).Render(ctx, testPlainRequest())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("already canceled", func(t *testing.T) {
		f := &testFake{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res, err := testPair(t, f).Render(ctx, testPlainRequest())
		if err != ctx.Err() { //nolint:errorlint // the contract says unwrapped
			t.Errorf("error = %v, want exactly %v", err, ctx.Err())
		}
		if !reflect.DeepEqual(res, rpc.RenderResult{}) {
			t.Errorf("result = %+v, want zero", res)
		}
		if n := f.callCount(); n != 0 {
			t.Errorf("renderer called %d times, want 0", n)
		}
	})

	t.Run("no deadline stays none", func(t *testing.T) {
		f := &testFake{}
		testRender(t, testPair(t, f), testPlainRequest())
		if _, ok := f.lastCtx(t).Deadline(); ok {
			t.Error("the renderer's ctx has a deadline the caller never set")
		}
	})
}

func TestNothingListening(t *testing.T) {
	c, err := rpc.NewRendererClient("127.0.0.1:1", testLimit)
	if err != nil {
		t.Fatalf("NewRendererClient: %v", err)
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	_, err = c.Render(ctx, testPlainRequest())
	if got := status.Code(err); got != codes.Unavailable {
		t.Errorf("code = %v (%v), want Unavailable", got, err)
	}
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Errorf("error %v is a ctx error", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Render took %v, want a fast failure", d)
	}
}

func wantOverLimit(t *testing.T, f *testFake, res rpc.RenderResult, err error) {
	t.Helper()
	wantSingleProblem(t, res, err, model.ReasonRenderLimit, "request over the message size limit")
	if n := f.callCount(); n != 0 {
		t.Errorf("renderer called %d times, want 0", n)
	}
}

func TestRequestSize(t *testing.T) {
	withFiles := func(files ...rpc.File) rpc.RenderRequest {
		req := testPlainRequest()
		req.Files = files
		return req
	}

	t.Run("exactly L arrives", func(t *testing.T) {
		f := &testFake{}
		content := bytes.Repeat([]byte{'x'}, testLimit-len("a/f.yaml"))
		in := withFiles(rpc.File{Path: "a/f.yaml", Content: content})
		testRender(t, testPair(t, f), in)
		if got := f.lastRequest(t); !reflect.DeepEqual(got, in) {
			t.Error("request did not arrive intact")
		}
	})

	t.Run("L plus one is refused", func(t *testing.T) {
		f := &testFake{}
		content := bytes.Repeat([]byte{'x'}, testLimit-len("a/f.yaml")+1)
		res, err := testPair(t, f).Render(context.Background(), withFiles(rpc.File{Path: "a/f.yaml", Content: content}))
		wantOverLimit(t, f, res, err)
	})

	t.Run("encoded over 2L is refused", func(t *testing.T) {
		f := &testFake{}
		files := make([]rpc.File, 500_000)
		for i := range files {
			files[i] = rpc.File{Path: "p"}
		}
		res, err := testPair(t, f).Render(context.Background(), withFiles(files...))
		wantOverLimit(t, f, res, err)
	})

	t.Run("server refuses more than 2L", func(t *testing.T) {
		f := &testFake{}
		cc := testRawConn(t, testServe(t, f, testLimit), grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(8*testLimit)))
		_, err := suirov1.NewRendererServiceClient(cc).Render(context.Background(), &suirov1.RenderRequest{
			Path:  "a",
			Files: []*suirov1.File{{Path: "f", Content: bytes.Repeat([]byte{'x'}, 2*testLimit+1)}},
		})
		if got := status.Code(err); got != codes.ResourceExhausted {
			t.Errorf("code = %v (%v), want ResourceExhausted", got, err)
		}
		if n := f.callCount(); n != 0 {
			t.Errorf("renderer called %d times, want 0", n)
		}
	})
}

func TestResultSize(t *testing.T) {
	t.Run("just under L arrives", func(t *testing.T) {
		body := json.RawMessage(`"` + strings.Repeat("x", testLimit-1024) + `"`)
		want := rpc.RenderResult{Objects: []model.Object{{Kind: "Service", Key: "Service/a/b", Body: body}}}
		if b, _ := json.Marshal(want); len(b) >= testLimit {
			t.Fatalf("fixture JSON is %d bytes, want under %d", len(b), testLimit)
		}
		f := &testFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) { return want, nil }}
		got := testRender(t, testPair(t, f), testPlainRequest())
		if !reflect.DeepEqual(got, want) {
			t.Error("result did not arrive intact")
		}
	})

	t.Run("2L plus one body is refused", func(t *testing.T) {
		body := json.RawMessage(bytes.Repeat([]byte{' '}, 2*testLimit+1))
		f := &testFake{fn: func(context.Context, rpc.RenderRequest) (rpc.RenderResult, error) {
			return rpc.RenderResult{Objects: []model.Object{{Kind: "Service", Key: "Service/a/b", Body: body}}}, nil
		}}
		res, err := testPair(t, f).Render(context.Background(), testPlainRequest())
		if got := status.Code(err); got != codes.ResourceExhausted {
			t.Errorf("code = %v (%v), want ResourceExhausted", got, err)
		}
		if !reflect.DeepEqual(res, rpc.RenderResult{}) {
			t.Errorf("result = %+v, want zero", res)
		}
	})
}

func TestInvalidUTF8(t *testing.T) {
	t.Run("file path", func(t *testing.T) {
		f := &testFake{}
		req := testPlainRequest()
		req.Files = []rpc.File{{Path: "a/ok.yaml"}, {Path: "a/\xff.yaml"}}
		res, err := testPair(t, f).Render(context.Background(), req)
		wantSingleProblem(t, res, err, model.ReasonRenderFailed, "invalid file path in the request")
		if n := f.callCount(); n != 0 {
			t.Errorf("renderer called %d times, want 0", n)
		}
	})

	t.Run("size check comes before the path check", func(t *testing.T) {
		const smallLimit = 10
		f := &testFake{}
		req := testPlainRequest()
		req.Files = []rpc.File{{Path: "\xff", Content: make([]byte, 20)}}
		c := testNewClient(t, testServe(t, f, smallLimit), smallLimit)
		res, err := c.Render(context.Background(), req)
		wantOverLimit(t, f, res, err)
	})

	t.Run("bad path with a request encoded over 2L", func(t *testing.T) {
		f := &testFake{}
		files := make([]rpc.File, 500_000)
		for i := range files {
			files[i] = rpc.File{Path: "p"}
		}
		files[len(files)-1].Path = "\xff"
		req := testPlainRequest()
		req.Files = files
		res, err := testPair(t, f).Render(context.Background(), req)
		wantSingleProblem(t, res, err, model.ReasonRenderFailed, "invalid file path in the request")
		if n := f.callCount(); n != 0 {
			t.Errorf("renderer called %d times, want 0", n)
		}
	})

	t.Run("namespace", func(t *testing.T) {
		f := &testFake{}
		req := testPlainRequest()
		req.Namespace = "sh\xffop"
		_, err := testPair(t, f).Render(context.Background(), req)
		if err == nil {
			t.Fatal("Render error = nil, want an error")
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error %v is a ctx error", err)
		}
		if n := f.callCount(); n != 0 {
			t.Errorf("renderer called %d times, want 0", n)
		}
	})
}

func TestHealthAndNoReflection(t *testing.T) {
	cc := testRawConn(t, testServe(t, &testFake{}, testLimit))
	for _, name := range []string{"", "suiro.v1.RendererService"} {
		resp, err := grpc_health_v1.NewHealthClient(cc).Check(context.Background(), &grpc_health_v1.HealthCheckRequest{Service: name})
		if err != nil {
			t.Errorf("Check(%q): %v", name, err)
			continue
		}
		if resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			t.Errorf("Check(%q) = %v, want SERVING", name, resp.GetStatus())
		}
	}
	for _, method := range []string{
		"/grpc.reflection.v1.ServerReflection/ServerReflectionInfo",
		"/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		desc := &grpc.StreamDesc{StreamName: "ServerReflectionInfo", ServerStreams: true, ClientStreams: true}
		stream, err := cc.NewStream(ctx, desc, method)
		if err == nil {
			// An unknown method's status arrives with the first receive.
			err = stream.RecvMsg(&grpc_health_v1.HealthCheckResponse{})
		}
		cancel()
		if got := status.Code(err); got != codes.Unimplemented {
			t.Errorf("%s: code = %v (%v), want Unimplemented", method, got, err)
		}
	}
}

func TestConstructorsAndClose(t *testing.T) {
	if _, err := rpc.NewRendererServer(nil, testLimit); err == nil {
		t.Error("NewRendererServer(nil, L) = nil error")
	}
	if _, err := rpc.NewRendererServer(&testFake{}, 0); err == nil {
		t.Error("NewRendererServer(r, 0) = nil error")
	}
	if _, err := rpc.NewRendererClient("127.0.0.1:1", 0); err == nil {
		t.Error("NewRendererClient(target, 0) = nil error")
	}

	f := &testFake{}
	c, err := rpc.NewRendererClient(testServe(t, f, testLimit), testLimit)
	if err != nil {
		t.Fatalf("NewRendererClient: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	res, err := c.Render(context.Background(), testPlainRequest())
	if err == nil {
		t.Error("Render after Close = nil error")
	}
	if !reflect.DeepEqual(res, rpc.RenderResult{}) {
		t.Errorf("result = %+v, want zero", res)
	}
	if n := f.callCount(); n != 0 {
		t.Errorf("renderer called %d times, want 0", n)
	}
}
