/**
 * The one catalog of source and read problems: what happened, the likely cause and the next step, with the
 * collector's message as detail. Levels come from the server's reason table, never from here.
 */
import type { AnalysisProblem, AnalysisSummary } from "../api/types";
import { originText } from "./origin";
import { sourceName } from "./source-name";

export type Explanation = { what: string; cause?: string; next?: string; detail?: string };
export type Levels = ReadonlyMap<string, string>;
export type SourceFacts = { state?: string; reason?: string; message?: string; revision?: string };

type Text = Omit<Explanation, "detail">;
/** One code's row: `label` for narrow columns; `what` explains it as a problem, `about` only titles the label. */
type Entry = Partial<Text> & { label: string; about?: string };

const NOTHING_YET = "Nothing to do yet; this updates on its own.";
const CONNECTING_CAUSE =
  "Suiro has not finished reading this repository since it was registered or changed, or since the server started.";
const ACCESS_NEXT =
  "Install the Suiro GitHub App on the repository, add the repository to the installation, or ask your GitHub admin to resume it.";

const CODES = new Map<string, Entry>(
  Object.entries<Entry>({
    "source-path-missing": {
      label: "Registered path missing",
      what: "The registered path does not exist at this commit.",
      cause: "The path is misspelled or was moved, or the branch is not the one meant.",
      next: "Fix the path or the branch in the registration.",
    },
    "render-failed": {
      label: "Render failed",
      what: "The manifests could not be rendered.",
      cause: "A file is not valid YAML, or Helm or Kustomize stopped with an error; the location below names it.",
      next: "Fix the file shown below.",
    },
    "render-timeout": {
      label: "Render timed out",
      what: "Rendering took too long.",
      cause: "The render did not finish within the renderer's time limit.",
      next: "Register a narrower path, or ask your Suiro admin about the limit.",
    },
    "render-limit": {
      label: "Source over a size limit",
      what: "The source is over a size limit.",
      cause: "The render, its output or the repository is larger than Suiro accepts.",
      next: "Register a narrower path, or ask your Suiro admin about the limits.",
    },
    "remote-resource": {
      label: "Remote resource needed",
      what: "Rendering needs something outside the repository.",
      cause:
        "A chart dependency not pinned in Chart.lock or outside the allowed repositories, a remote Kustomize base, a plugin or an exec function.",
      next: "Pin chart dependencies in Chart.lock; keep bases inside the repository.",
    },
    "chart-dependency-unavailable": {
      label: "Chart dependency unavailable",
      what: "A chart dependency could not be fetched.",
      cause: "The chart repository pinned in Chart.lock did not answer with that version.",
      next: "Check the version in Chart.lock still exists.",
    },
    "symlink-unresolved": {
      label: "Symbolic link unresolved",
      what: "A symbolic link under the path points outside the repository.",
      cause: "A manifest behind the link may be missing from the render.",
      next: "Replace the link with the file, or point it inside the repository.",
    },
    "submodule-unread": {
      label: "Submodule not read",
      what: "A submodule under the path was not read.",
      cause: "Manifests in the submodule are missing from the render.",
      next: "Keep the manifests in this repository.",
    },
    "conflicting-resource": {
      label: "Conflicting definitions",
      what: "Two sources define the same object differently.",
      cause: "This source and another produce the same object with different content.",
      next: "Keep the object in one source; the location below shows this source's copy.",
    },
    "ip-family-unsupported": {
      label: "IPv6 cluster unsupported",
      what: "The cluster is IPv6; Suiro models IPv4 only.",
      cause: "The cluster or VPC uses IPv6 addresses.",
      next: "Ask your Suiro admin; paths in this source's scope stay unknown while the network is IPv6.",
    },
    "number-too-large": {
      label: "Number too large",
      what: "A number in the manifests is too large to read exactly.",
      cause: "A field holds a number beyond ±2^53, so the whole read is unusable.",
      next: "Fix the value at the location below.",
    },
    "snapshot-limit": {
      label: "Read over a size limit",
      what: "The read holds more than Suiro accepts.",
      cause: "More objects than the snapshot limit, or larger than the message limit.",
      next: "Register a narrower path, or ask your Suiro admin about the limit.",
    },
    "object-invalid": {
      label: "Invalid object",
      what: "An object the API server would reject.",
      cause: "A field does not validate, such as a CIDR that does not parse or endPort below port; the location names it.",
      next: "Fix the field shown; paths in its namespace stay unknown until then.",
    },
    "analysis-timeout": {
      label: "Analysis timed out",
      what: "The analysis did not finish within its time budget.",
      cause: "The environment needs more work than the budget allows; the detail below gives the budget.",
      next: "Ask your Suiro admin about the analysis time budget.",
    },
    "analysis-limit": {
      label: "Analysis limit reached",
      what: "An analysis limit was reached; some pairs were not computed.",
      cause: "The detail below names the limit and what the input needed.",
      next: "Ask your Suiro admin about the limit; the cut pairs show as unknown.",
    },
    "digest-mismatch": {
      label: "Read checksum mismatch",
      what: "A read was rejected; the earlier read stays in use.",
      cause: "Its content did not match its checksum.",
      next: "If this repeats, tell your Suiro admin.",
    },
    "contract-version-unknown": {
      label: "Collector version unknown",
      what: "A read was ignored; the earlier read stays in use.",
      cause: "The collector that sent it is a version this server does not know.",
      next: "Ask your Suiro admin to run matching server and collector versions.",
    },
    "symlink-skipped": {
      label: "Symbolic link skipped",
      what: "A symbolic link outside the path was skipped.",
      cause: "It does not point to a file inside the repository.",
      next: "Nothing to do unless the render needs it; then it fails on its own.",
    },
    "namespace-mismatch": {
      label: "Namespace mismatch",
      what: "An object uses a namespace other than the registration's.",
      cause: "Its metadata.namespace differs from the registered destination namespace; it is kept in the one it uses.",
      next: "Fix the namespace in the manifest or in the registration.",
    },
    "registration-overlap": {
      label: "Registrations overlap",
      what: "Two registrations read the same path or target the same namespace.",
      cause: "The same application may be registered twice.",
      next: "Keep one registration per path and namespace.",
    },
    "registration-namespace-missing": {
      label: "Registered namespace missing",
      what: "The cluster has no namespace named in this registration.",
      cause: "The application may be deployed in another namespace than the analysis assumes.",
      next: "Check the destination namespace in the registration.",
    },
    "duplicate-resource": {
      label: "Duplicate definitions",
      what: "Two sources define the same object identically.",
      cause: "The object is copied in both repositories.",
      next: "Keep the object in one source.",
    },
    "kind-unrecognized": {
      label: "Unrecognized kind",
      what: "A Kubernetes kind Suiro does not know was skipped.",
      cause: "A custom resource without a pod template.",
      next: "Nothing to do unless it changes what the network allows.",
    },
    "cluster-read-stale": {
      label: "Cluster read too old",
      what: "The cluster read is too old, so its namespace labels are not used.",
      cause: "Suiro has not read the cluster's namespaces recently.",
      next: "Ask your Suiro admin to check the cluster collector.",
    },
    "expectations-invalid": {
      label: "Expectation rejected",
      what: "An expectation was rejected and is not checked.",
      cause: "The expectations file, or one entry in it, does not validate.",
      next: "Fix the entry at the location below.",
    },
    "aws-controller-effect": { label: "AWS controller rules unmodelled", what: "A kind that changes what the network allows is outside the model." },
    "workload-kind-unsupported": { label: "Workload kind unsupported", what: "A kind creates pods the model does not see." },
    "source-unread": { label: "Source not read yet", what: "This source has no complete read yet." },
    "source-stale": { label: "Earlier read in use", what: "The latest read failed; an earlier read is in use." },
    "access-denied": { label: "Repository access denied" },
    "policy-enforcement-unknown": { label: "Policy enforcement unknown", about: "The cluster profile does not say whether NetworkPolicies are enforced, so a policy that would block is undetermined.", next: "Ask your Suiro admin to set networkPolicyEnforcement in the cluster profile." },
    "host-network": { label: "Pod uses the host network", about: "The pod uses its node's network, so NetworkPolicy does not hold as written.", next: "Remove hostNetwork from the pod if it is not needed; Suiro cannot decide these paths while it is set." },
    "standalone-pod": { label: "Pod without a controller", about: "The pod has no controller, so Suiro leaves its paths undetermined.", next: "Run the pod through a controller such as a Deployment." },
    "policy-kind-unsupported": { label: "Policy kind unsupported", about: "A Calico, Cilium or cluster-wide policy object can override NetworkPolicy.", next: "Check the Calico, Cilium or cluster-wide policies that apply here; Suiro does not evaluate them." },
    "namespace-labels-unknown": { label: "Namespace labels unknown", about: "A namespaceSelector depends on labels of a namespace that nothing Suiro read provides.", next: "Declare the namespace with its labels in a registered repository, or ask your Suiro admin to add them to the cluster profile." },
    "namespace-labels-conflict": { label: "Namespace labels conflict", about: "Two sources declare one namespace with different labels, so which apply cannot be told.", next: "Declare the namespace in one source, or give it the same labels in both." },
    "service-port-mismatch": { label: "Service port differs from container port", about: "With the VPC CNI, a Service port unlike the container port makes NetworkPolicy unreliable.", next: "Give the Service the same port number as the container." },
    "route-out-of-scope": { label: "Route leaves the modelled network", about: "The route leads to a transit gateway, peering, VPN, local or carrier gateway." },
    "route-middlebox": { label: "Route through an appliance", about: "A route sends VPC traffic through a network appliance." },
    "prefix-list-unresolved": { label: "Prefix list not read", about: "A rule or route uses a managed prefix list, which is not read." },
    "security-group-unresolved": { label: "Security group not read", about: "A rule references a security group that no read holds." },
    "ephemeral-ports-partial": { label: "Reply ports partly blocked", about: "A stateless filter lets replies back on only part of the client's ephemeral port range." },
    "pod-security-groups": { label: "Security groups for pods are on", about: "Pods may not use their node's security groups, so those steps are undetermined." },
    "node-security-groups-mixed": { label: "Node security groups differ", about: "The nodes of one group carry different security groups, so a pod's groups cannot be told." },
    "custom-networking": { label: "VPC CNI custom networking", about: "Custom networking puts pods in other subnets and security groups than their nodes." },
    "placement-unknown": { label: "Pod placement unknown", about: "Where the workload's pods run cannot be told." },
    "no-placement": { label: "No node group fits", about: "The workload's constraints match no node group, so its pods would never run." },
    "aws-read-stale": { label: "AWS read too old", about: "The AWS read is older than the configured limit, so AWS steps are undetermined." },
    "pod-addresses-unknown": { label: "Pod addresses unknown", about: "The pod address ranges are unknown, so an ipBlock rule cannot be compared with pod addresses.", next: "Ask your Suiro admin to set podCIDRs in the cluster profile. If it is set, the ipBlock covers only part of the pod addresses; select the pods with a podSelector instead." },
    "ipblock-pod-match-unknown": { label: "ipBlock pod matching unknown", about: "The cluster profile does not say whether an ipBlock rule matches pod addresses.", next: "Ask your Suiro admin to set ipBlockAppliesToPods in the cluster profile, or select the pods with a podSelector." },
    "snat-unknown": { label: "SNAT setting unknown", about: "Whether pod traffic leaving the VPC takes its node's address cannot be told." },
    "pr-not-mergeable": { label: "Pull request not mergeable", about: "GitHub has no test merge commit for this pull request." },
    "reason-code-unknown": { label: "Unknown reason code", about: "A problem carries a reason code this server does not know." },
    "unowned": { label: "Resource without an owner", about: "No registration produced the resource and no ownership rule matches it." },
    "ownership-conflict": { label: "Ownership conflict", about: "An ownership rule names another owner than the registration, and the registration wins." },
    "named-port-unresolved": { label: "Named port not found", about: "A NetworkPolicy names a port that no destination container declares." },
    "host-port": { label: "Host port not followed", about: "A hostPort exposes the pod on its node's address, a path the model does not follow." },
    "node-port": { label: "Node port not followed", about: "A NodePort Service exposes its pods on every node's address, a path the model does not follow.", next: "Check what can reach the nodes on its node ports; Suiro does not follow that path." },
    "service-selects-no-pods": { label: "Service selects no pods", about: "A Service maps no pod ports." },
    "profile-conflict": { label: "Cluster profile conflict", about: "An entered cluster profile value differs from the one read from AWS, and the AWS value wins." },
    "service-port-unresolved": { label: "Service port not resolved", about: "An expectation names a Service port that cannot be translated to a container port." },
    "before-outdated": { label: "Earlier analysis not comparable", about: "The analysis before this one cannot be compared with it, so no changes are reported." },
    "rule-outside-model": { label: "Rule outside the model", about: "A rule was dropped because every peer or port it had is outside the model." },
  }),
);

/** The text of a source whose latest read failed; undefined in any other state. */
function sourceError({ state, reason, revision }: SourceFacts): Required<Text> | undefined {
  let text: Required<Text>;
  if (state === "access-error") {
    text = {
      what: "Suiro cannot access this repository.",
      cause:
        reason === "access-denied"
          ? "The Suiro GitHub App is not installed on it, its installation does not cover this repository, or the installation is suspended."
          : "GitHub refused access to the repository.",
      next: ACCESS_NEXT,
    };
  } else if (state === "read-error") {
    text = {
      what: "The latest read failed.",
      cause: "The branch or tag may not exist, or the read stopped part way.",
      next: "Check the branch or tag in the registration; the detail below has the collector's message.",
    };
  } else {
    return undefined;
  }
  if (!revision) return text;
  return { ...text, next: `${text.next} The read from commit ${revision.slice(0, 7)} stays in use.` };
}

const withDetail = (text: Text, detail: string | undefined): Explanation => (detail ? { ...text, detail } : text);

/** A missing table or an unknown code counts as input level. */
export function levelOf(levels: Levels | undefined, code: string): string {
  return levels?.get(code) ?? "input";
}

/** Whether a problem with this code explains why a result is partial. */
export function isPartialCause(levels: Levels | undefined, code: string): boolean {
  const level = levelOf(levels, code);
  return level === "input" || level === "partial";
}

/** A source record in words, chosen by its state; undefined when it is read and fine. */
export function explainSource(source: SourceFacts): Explanation | undefined {
  const { state, message, revision } = source;
  if (state === undefined || state === "connected") return undefined;
  const text =
    sourceError(source) ??
    (state === "connecting"
      ? { what: revision ? "Reading again." : "Not read yet.", cause: CONNECTING_CAUSE, next: NOTHING_YET }
      : { what: state });
  return withDetail(text, message);
}

function problemText(
  problem: AnalysisProblem,
  source: SourceFacts | undefined,
  where: "overview" | "elsewhere",
  environment: string,
): Text {
  const code: string = problem.reason;
  const failed = source && sourceError(source);
  const { what = code, cause, next } = CODES.get(code) ?? {};
  if (code === "source-unread") {
    if (failed) return { what, cause: failed.cause, next: failed.next };
    if (source?.state === "connecting") return { what, cause: "Its first read has not finished.", next: NOTHING_YET };
    return {
      what,
      cause: "Its first read has not finished, or every read so far failed.",
      next: `See ${sourceName(problem.subject, environment)} under What was read ${where === "overview" ? "below" : "on Overview"}.`,
    };
  }
  if (code === "source-stale") {
    return failed ? { what, cause: failed.cause, next: failed.next } : { what };
  }
  return { what, ...(cause && { cause }), ...(next && { next }) };
}

/** A code's short label and, where it has one, a one-sentence title; an unknown code is its own label. */
export function reasonLabel(code: string): { label: string; title?: string; cause?: string; next?: string } {
  const entry = CODES.get(code);
  if (!entry) return { label: code };
  const title = entry.what ?? entry.about;
  return {
    label: entry.label,
    ...(title && { title }),
    ...(entry.cause && { cause: entry.cause }),
    ...(entry.next && { next: entry.next }),
  };
}

const LEVEL_ORDER = ["input", "partial", "gate"];

/** The codes by level (input, partial, gate, then any other), each level in the order given. */
export function orderByLevel(levels: Levels | undefined, codes: readonly string[]): string[] {
  const rank = (code: string) => {
    const at = LEVEL_ORDER.indexOf(levelOf(levels, code));
    return at < 0 ? LEVEL_ORDER.length : at;
  };
  return codes.map((code, i) => ({ code, i })).sort((a, b) => rank(a.code) - rank(b.code) || a.i - b.i).map((x) => x.code);
}

/**
 * An analysis problem in words; `source` is the record its subject names, `environment` the one whose page shows
 * it. An unknown code is shown as it is.
 */
export function explainProblem(
  problem: AnalysisProblem,
  source?: SourceFacts,
  where: "overview" | "elsewhere" = "elsewhere",
  environment = "",
): Explanation {
  const at = originText(problem.origin);
  const detail = [problem.message, at].filter(Boolean).join(" · ");
  return withDetail(problemText(problem, source, where, environment), detail);
}

/** Why an analysis failed: its first timeout or limit problem, else where to look. */
export function explainFailure(problems: readonly AnalysisProblem[]): Explanation {
  const known = problems.find((p) => p.reason === "analysis-timeout" || p.reason === "analysis-limit");
  return known ? explainProblem(known) : { what: "The cause is in the server log." };
}

/** The sources to name under "No workloads", each once; undefined when that is not what happened. */
export function noWorkloadSources(summary: AnalysisSummary, levels: Levels | undefined): string[] | undefined {
  if (summary.endpoints.some((e) => e.kind === "workload")) return undefined;
  if (summary.problems.some((p) => levelOf(levels, p.reason) === "input")) return undefined;
  const ids = new Set(
    summary.inputs.map((i) => i.key.source).filter((id) => !id.startsWith("cluster/") && !id.startsWith("aws/")),
  );
  return ids.size > 0 ? [...ids].map((id) => sourceName(id, summary.environment)) : undefined;
}

/** Names up to three sources ("a, b and c"), and counts more than that. */
export function explainNoWorkloads(ids: readonly string[]): Explanation {
  const named =
    ids.length > 3
      ? `the ${ids.length} sources read`
      : [ids.slice(0, -1).join(", "), ids.at(-1)].filter(Boolean).join(" and ");
  return {
    what: `No workloads were found in ${named}.`,
    cause: "The registered paths hold no workload manifests at this commit.",
    next: "Check the path and the branch in the registration.",
  };
}

/** Cause and next step as one line; undefined when there is neither. */
export function advice(e: Pick<Explanation, "cause" | "next"> & Partial<Explanation>): string | undefined {
  return [e.cause, e.next].filter(Boolean).join(" ") || undefined;
}
