// Reason codes as the Overview words them, from the level table in internal/model/reason.go: the input-level
// codes a baseline can carry and the partial-level ones.
const REASONS = new Map<string, { text: string; next?: string }>([
  [
    "access-denied",
    {
      text: "The Suiro GitHub App cannot access this repository",
      next: "Install the Suiro GitHub App on the repository.",
    },
  ],
  [
    "source-unread",
    { text: "No complete read of this source yet", next: "Check the repository address, the branch and the path." },
  ],
  [
    "source-path-missing",
    { text: "The registered path does not exist at this commit", next: "Check the path in the registration." },
  ],
  ["render-failed", { text: "The manifests could not be rendered", next: "Check that the manifests render." }],
  ["render-timeout", { text: "Rendering the manifests took too long" }],
  ["render-limit", { text: "The source is over a size limit" }],
  [
    "remote-resource",
    {
      text: "Rendering needs something outside the repository",
      next: "Pin chart dependencies in Chart.lock; remote bases and plugins are not fetched.",
    },
  ],
  ["chart-dependency-unavailable", { text: "A chart dependency could not be fetched" }],
  ["symlink-unresolved", { text: "A symbolic link under the path points outside the repository" }],
  ["submodule-unread", { text: "A submodule under the path is not read" }],
  ["conflicting-resource", { text: "Two sources define the same object differently" }],
  ["ip-family-unsupported", { text: "The cluster is IPv6; only IPv4 is modelled" }],
  ["object-invalid", { text: "An object the API server would reject" }],
  ["number-too-large", { text: "A number in the manifests is too large to read exactly" }],
  ["snapshot-limit", { text: "The read holds more objects than the limit" }],
  ["analysis-limit", { text: "An analysis limit was reached; some pairs were not computed" }],
  ["analysis-timeout", { text: "The analysis did not finish within its time budget" }],
  ["aws-controller-effect", { text: "A kind that changes what the network allows is outside the model" }],
  ["workload-kind-unsupported", { text: "A kind creates pods the model does not see" }],
]);

/** Whether a problem with this code explains why a result is partial. */
export const isPartialCause = (code: string): boolean => REASONS.has(code);

/** The cause in words; a code without words of its own falls back to the server's message, then the code. */
export function causeText(code: string | undefined, message?: string): string {
  return REASONS.get(code ?? "")?.text ?? (message || code || "No cause given");
}

/** What the user can do about a cause, where there is something to do. */
export const nextStep = (code: string | undefined): string | undefined => REASONS.get(code ?? "")?.next;
