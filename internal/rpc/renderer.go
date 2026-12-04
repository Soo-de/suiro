package rpc

import (
	"context"

	"github.com/Soo-de/suiro/internal/model"
)

// Renderer turns one source's files into Kubernetes objects and returns the
// entries of the source's expectations file with them. git-collector is its
// only caller. Its input is untrusted pull request content, so the
// renderer runs each job in a subprocess with its own temporary directory
// (removed afterwards), no credentials, no network, and time and memory
// limits; plugins, exec functions and remote resources are refused.
type Renderer interface {
	// Render returns the request's objects reduced to their kept fields
	// (model.KeptFields plus model.KubeIdentityFields, see
	// model.Object.Body), in output order, with any warnings
	// (model.ReasonNamespaceMismatch). After them come the entries of the
	// expectations file at the top of Path (model.ExpectationsFile), one
	// model.KindExpectation object each, when the file exists; a file that
	// does not validate adds a model.ReasonExpectationsInvalid warning
	// instead and never fails the job. A problem with the content itself (a
	// template error, a timeout, a limit, a refused remote resource, a bad
	// path, a kept number beyond ±2^53) ends the job with that one
	// input-level Problem alone: no objects, no expectation entries and no
	// warnings; half a render is never returned. Objects are unique by Key;
	// a render that yields one key twice ends with model.ReasonRenderFailed.
	// Its limits include a result over the snapshot
	// object limit or the message size limit both ends share
	// (model.ReasonRenderLimit).
	// The error is only for failures of the call itself, such as an
	// unreachable renderer or a canceled ctx.
	Render(ctx context.Context, req RenderRequest) (RenderResult, error)
}

// RenderRequest is one render job. It carries the files themselves because
// the renderer has no network and no repository access.
type RenderRequest struct {
	// Source names the registration, for origins and logs.
	Source model.SourceID
	Kind   model.RenderKind
	// Path is the directory inside Files to render; the expectations file
	// is read from its top. A Path that names no directory in Files ends
	// the job with model.ReasonSourcePathMissing.
	Path string
	// Namespace is the destination namespace: helm's --namespace, and the
	// namespace set on namespaced objects that name none. An object naming
	// another namespace keeps it and raises model.ReasonNamespaceMismatch.
	// A kind outside the Kubernetes built-in cluster-scoped kinds counts as
	// namespaced. An empty Namespace means "default".
	Namespace string
	// Helm is set for model.RenderHelm.
	Helm *model.HelmSource
	// Files is the repository tree at the revision: every regular file, so
	// that kustomize bases and chart dependencies elsewhere in the
	// repository resolve. A symbolic link to a regular file inside the
	// repository is sent as that file's content at the link's path; any
	// other link is left out, under Path with model.ReasonSymlinkUnresolved
	// and elsewhere with model.ReasonSymlinkSkipped. For model.RenderHelm,
	// the chart dependencies git-collector fetched (allowed repositories
	// only, at the versions Chart.lock pins) are added where helm dependency
	// build puts them. The .git directory is never sent. The whole request
	// must fit the message size limit both ends share; over it,
	// git-collector raises model.ReasonRenderLimit and sends nothing.
	Files []File
}

// File is one repository file.
type File struct {
	// Path is slash-separated and relative to the repository root. The
	// renderer rejects absolute paths, paths that are not clean and paths
	// with ".." segments, ending the job with model.ReasonRenderFailed.
	Path    string
	Content []byte
	// Truncated marks a file sent with empty Content because it is binary
	// (except a chart archive under the charts/ directory of a RenderHelm
	// source's Path, which is sent whole) or over the per-file size limit,
	// so paths still resolve. A render that would read a truncated file (one
	// under Path, or one a kustomization or chart refers to) ends with
	// model.ReasonRenderLimit rather than render without it.
	Truncated bool
}

// RenderResult is the outcome of one render job.
type RenderResult struct {
	Objects  []model.Object
	Problems []model.Problem
}
