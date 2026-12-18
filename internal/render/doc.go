// Package render is the renderer service; it implements rpc.Renderer. It
// turns Helm charts, Kustomize overlays and plain YAML into Kubernetes
// objects, and the application's expectations file (model.ExpectationsFile)
// into one object per entry, running each job in a subprocess with its own
// temporary directory, no credentials, no network, and time and memory
// limits, because its input is untrusted pull request content. Plugins and
// remote resources are disabled; a failed render becomes a reasoned error,
// not a dropped source, and so does a render that would need a file sent
// truncated (rpc.File.Truncated). An expectations file with more entries
// than the configured limit is invalid as a whole. Every object leaves
// reduced by model.ReduceBody to model.KeptFields plus
// model.KubeIdentityFields, so Secret data and environment variables never
// leave the renderer.
//
// Kustomize runs in the worker through the kustomize library, in memory over
// exactly the request's files under a directory with a fresh random name per
// job, so a path that leaves the repository, by ".." or as an absolute path,
// finds nothing, with the original load restriction. Before the build a scan
// of every reachable kustomization, decoded and resolved as the library does
// it but without the library's own path refusals (so it reads a superset of
// what the build reads), refuses remote resources, Helm inflation, plugins and
// functions; a build that still tries the network
// or a plugin fails the same way. Kustomize's own error text is never kept: a
// failed build is one fixed-template Problem naming the top kustomization.
//
// Helm runs in the worker through the Helm library as helm template without
// test hooks and values schema validation, for one fixed Kubernetes version.
// The library reads only a temporary copy of the chart directory and the
// request's value files, with no cluster, DNS or network. Refused are remote
// value files, dependencies the chart does not hold, library charts and a
// kubeVersion that excludes that version. Two subcharts rendered under one
// name, an alias equal to another loaded chart's name included, are refused as
// "two subcharts with the same name". Helm's error text is never kept.
//
// A name, namespace or apiVersion group holding a "/", a control or space
// character, or U+FFFD, is refused as "object without a valid apiVersion, kind
// or name": no object key can hold it.
//
// Mapping keys are read as sigs.k8s.io/yaml reads them (YAML 1.1). Two keys of
// one mapping that read as the same key, one brought in by a "<<" merge
// included, fail a manifest's job and make an expectations file invalid, so the
// conversion never picks one of them at random. In Helm's own files (values,
// value files, Chart.yaml) only keys the library would pick from at random
// fail, such as `on` beside "true"; `on` beside `yes`, or a key overridden by a
// merge, always reads the same and is accepted.
//
// Content after a "..." document end marker, or a second object that begins
// without a "---" line, is where YAML readers stop. It fails the job as
// "content after the end of a YAML document": in a manifest, Helm output, a
// value file, a chart's own values.yaml (a subchart's included) and a Kustomize
// resource file. Blank lines and comments are not content; a directive or a
// byte order mark is refused unless a "..." line precedes it. In Chart.yaml
// content after the first document is ignored, as Helm does.
//
// A job's worker is this program started again (WorkerMain), with only HOME
// and TMPDIR in its environment, both naming a 0700 directory that is removed
// with the job, and in a process group that is killed with it. Settings and
// request go in on stdin and one JSON result comes out on stdout; without
// one, the way the worker ended names the limit that ended it. Before reading
// the request the worker shuts off its network (on Linux also by a seccomp
// filter on every socket except Unix-domain ones, and on io_uring) and limits
// its memory and time. Of a crashed worker's output only stack frames are logged, so tool text, panic messages and file
// content reach neither a Problem nor a log line.
package render
