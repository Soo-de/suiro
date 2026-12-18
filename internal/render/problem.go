package render

import (
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// Fixed problem texts. Message is built only from these, a repository
// path and a line, so no rendered content, tool error text or secret can
// reach a stored Problem.
const (
	msgInvalidPath         = "invalid file path in the request"
	msgUnsupportedKind     = "unsupported render kind"
	msgInvalidYAML         = "invalid YAML"
	msgAfterDocumentEnd    = "content after the end of a YAML document"
	msgNotObject           = "document is not an object"
	msgInvalidHead         = "object without a valid apiVersion, kind or name"
	msgDuplicateKey        = "two objects with the same key"
	msgDuplicateMappingKey = "two keys of one mapping read as the same key"
	msgRendererFailed      = "renderer failed"
	msgPathNotFound        = "source path not found"
	msgFileTruncated       = "file sent truncated"
	msgRequestTooBig       = "request over the message size limit"
	msgResultTooBig        = "result over the message size limit"
	msgTooManyObjects      = "more objects than the snapshot object limit"
	msgNumberTooLarge      = "number beyond 2^53 in a kept field"
	msgNamespaceOther      = "object uses a namespace other than the destination"

	msgNoKustomization = "no kustomization file"
	msgKustomizeBuild  = "kustomize build failed"
	msgRemoteResource  = "remote resource"
	msgKustomizePlugin = "kustomize plugin"
	msgKustomizeFunc   = "kustomize function"
	msgKustomizeHelm   = "Helm inflation in kustomize"

	msgNoChart           = "no Chart.yaml"
	msgChartLoad         = "chart does not load"
	msgLibraryChart      = "library chart"
	msgKubeVersion       = "chart's kubeVersion excludes the rendering Kubernetes version"
	msgReleaseName       = "invalid release name"
	msgValueFilePath     = "invalid value file path"
	msgValueFileMissing  = "value file not found"
	msgHelmParameter     = "invalid Helm parameter"
	msgDependencies      = "chart dependencies do not resolve"
	msgTemplate          = "template error"
	msgHelmTemplate      = "helm template failed"
	msgMissingDependency = "chart dependency not in the repository"
	msgRemoteValueFile   = "remote value file"
	msgDuplicateSubchart = "two subcharts with the same name"

	msgExpectationsParse     = "expectations file does not parse"
	msgExpectationsHeader    = "expectations file has another apiVersion or kind"
	msgExpectationsLimit     = "expectations file has more entries than the limit"
	msgExpectationsNoName    = "expectations entry without a name"
	msgExpectationsDuplicate = "two expectations entries with the same name"
)

// failure is a content problem: it ends the job with one input-level
// Problem, or makes the expectations file invalid. file is empty and line 0 when no location is known.
type failure struct {
	reason model.ReasonCode
	kind   string
	file   string
	line   int
}

func (f *failure) Error() string { return f.kind }

func fail(reason model.ReasonCode, kind, file string, line int) *failure {
	return &failure{reason: reason, kind: kind, file: file, line: line}
}

// message returns kind, "kind in file" or "kind in file:line".
func message(kind, file string, line int) string {
	switch {
	case file == "":
		return kind
	case line <= 0:
		return kind + " in " + file
	}
	return kind + " in " + file + ":" + strconv.Itoa(line)
}

// problem returns the input-level Problem for f on source.
func (f *failure) problem(source model.SourceID) model.Problem {
	p := model.Problem{Reason: f.reason, Subject: string(source), Message: message(f.kind, f.file, f.line)}
	if f.file != "" {
		p.Origin = &model.Origin{Source: source, File: f.file, Line: f.line}
	}
	return p
}

// failed is the result of a job that ended with f: one Problem, no objects.
func failed(source model.SourceID, f *failure) rpc.RenderResult {
	return rpc.RenderResult{Problems: []model.Problem{f.problem(source)}}
}
