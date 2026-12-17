import { normalize, type RegisterValues } from "./values";

export const MAX_FILE_BYTES = 1_048_576;

export type RegistrationFile = { kind: "Environment" | "Application"; path: string; content: string };

// Characters that a YAML double-quoted scalar cannot hold literally (or that a reader would not see).
// eslint-disable-next-line no-control-regex
const ESCAPED = /["\\\u0000-\u001F\u007F-\u009F\u2028\u2029\uFEFF\uFFFE\uFFFF]/g;

/** `s` as a double-quoted YAML scalar, so that no value is ever read as anything but a string. */
export function yamlString(s: string): string {
  const body = s.replace(ESCAPED, (c) =>
    c === '"' || c === "\\" ? `\\${c}` : `\\u${c.charCodeAt(0).toString(16).toUpperCase().padStart(4, "0")}`,
  );
  return `"${body}"`;
}

/** A name as one path segment; never "." or "..", and never hidden from the server's folder scan. */
export function fileSegment(name: string): string {
  const safe = name.replace(/[^\p{L}\p{Nd}._-]/gu, "-");
  return safe.startsWith(".") ? `_${safe}` : safe;
}

const lines = (...l: string[]) => l.join("\n") + "\n";

/** The files to add to the registrations folder, paths relative to it; the Environment comes first. */
export function registrationFiles(v: RegisterValues): RegistrationFile[] {
  const n = normalize(v);
  const helm =
    n.render === "helm" && n.valueFiles.length > 0
      ? [`  helm: {valueFiles: [${n.valueFiles.map(yamlString).join(", ")}]}`]
      : [];
  const application: RegistrationFile = {
    kind: "Application",
    path: `applications/${fileSegment(n.environment)}/${fileSegment(n.team)}/${fileSegment(n.name)}.yaml`,
    content: lines(
      "apiVersion: suiro/v1",
      "kind: Application",
      `name: ${yamlString(n.name)}`,
      `team: ${yamlString(n.team)}`,
      `environment: ${yamlString(n.environment)}`,
      "source:",
      `  repoURL: ${yamlString(n.repoURL)}`,
      `  path: ${yamlString(n.path)}`,
      `  targetRevision: ${yamlString(n.targetRevision)}`,
      `  render: ${yamlString(n.render)}`,
      ...helm,
      `destination: {namespace: ${yamlString(n.namespace)}}`,
    ),
  };
  if (n.environmentMode === "existing") return [application];
  const environment: RegistrationFile = {
    kind: "Environment",
    path: `environments/${fileSegment(n.environment)}.yaml`,
    content: lines("apiVersion: suiro/v1", "kind: Environment", `name: ${yamlString(n.environment)}`),
  };
  return [environment, application];
}
