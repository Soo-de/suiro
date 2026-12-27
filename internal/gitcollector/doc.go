// Package gitcollector is git-collector: a Reader, the read path, and a
// Service that implements rpc.Collector over it. A Reader reads a git
// source's target branch through the GitHub REST API at one commit SHA with
// a read-only installation token (githubapp.TokenSource), sends the tree to
// the renderer through rpc.Renderer and returns a complete model.Snapshot,
// or an error and no snapshot. It renders nothing itself: the source's
// expectations file (model.ExpectationsFile) reaches the snapshot as the
// renderer returns it. It holds no database and is the only service that
// authenticates to GitHub.
//
// # What a read does
//
// The commit SHA, the recursive tree and the tarball are fetched by SHA, so
// the content cannot change during the read. The tree listing is the
// authority and the tarball only supplies content: an archived file is used
// only when its content, or its CRLF inverse, hashes to its tree blob ID.
// Every regular file in the tree is sent, with its content or, when the
// archive leaves it out or changes it (export-ignore, export-subst, ident, a
// Git LFS pointer), truncated at its path, so a render that reads it ends
// with model.ReasonRenderLimit instead of rendering without it. A file is
// also truncated when it is binary (except a chart archive below the charts/
// directory of a Helm source's Path), or over the file limit. Symbolic links
// to regular files in the repository are sent as that file's content at the
// link's path (see Files).
//
// The first step that finds input-level problems ends the read: the snapshot
// carries those problems with no objects and the renderer is not called.
// The steps, in order: tree listing truncated or over 64 MiB; submodules at
// or under Path; Path not a directory; blob total over the archive limit;
// regular-file path bytes over the message limit; the download (content over
// the archive limit, kept bytes over the message limit); links under Path
// that do not resolve; the request over the message limit once links are
// added; the render.
//
// Submodules are not read, and neither are chart dependencies that are not
// committed: those end at the renderer with model.ReasonRemoteResource.
//
// # Limits
//
// Nothing goes to disk and no process runs: no git binary, no os/exec. The
// package never logs. The token goes only in the Authorization header of
// requests to the configured API; the archive host GitHub redirects to is
// called without it, and no error holds a token, a request URL or a query.
// Memory per read is about the tree answer (at most 64 MiB, transient) plus
// the message limit plus three times the file limit at the peak of undoing a
// CRLF conversion; kept content holds exactly its own length. The read timeout covers the
// GitHub calls, not the render.
//
// # Local folders
//
// A Folder reads a source from a directory instead of GitHub, as one
// repository's working tree. It only reads, and never outside the directory.
// ".git" entries are skipped, a directory below the root that holds one is a
// gitlink whose contents are not listed, links are kept as links and followed
// by Files' rules, and special files, which git cannot hold, are left out.
// The stops that apply to a tree on disk and the render and snapshot step are
// the Reader's, so the same tree gives the same snapshot, except that Revision
// is empty. Files that git ignores are read, being part of the tree on disk.
//
// # Service
//
// A Service keeps the watch list in memory only, with at most one read per
// source and Workers reads at once. A new or changed source is read at once,
// every source on Refresh and PollInterval after each attempt ends. A poll
// whose commit and definition match the stored read stops after resolving;
// triggers that meet a queued or running read merge into it. GitHub access
// errors are access-error with ReasonAccessDenied and everything else is
// read-error; a rate limit pauses every source of the same account until its
// RetryAfter: no Resolve or ReadAt starts for the account before then, and a
// ReadAt already running is left to finish. Earlier complete reads stay
// published in every error state, and nothing is logged.
//
// A source with a complete read reports an error only on the third failed
// read in a row, with that read's error; until then its status does not
// change. A published read, or a poll that finds the stored read current,
// starts the count again. A source with no complete read reports its first
// failure. The count is kept in memory with the watched definition, so a
// changed definition or a restart starts without it.
package gitcollector
