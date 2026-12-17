import { MAX_FILE_BYTES, registrationFiles } from "./files";
import { normalize, type RegisterValues } from "./values";

export type FieldName =
  | "environment"
  | "team"
  | "name"
  | "repoURL"
  | "path"
  | "targetRevision"
  | "valueFiles"
  | "namespace";

export type Validation = { errors: Partial<Record<FieldName, string>>; nameTaken: boolean; tooLarge: boolean };

const NO_SLASH = 'A name cannot contain "/".';
const CLONE_ADDRESS = "Use the https clone address, e.g. https://github.com/acme/payments";
const RESERVED_ENVIRONMENTS = new Set(["aws", "cluster"]);

function hostProblem(hostPort: string): string | null {
  const colon = hostPort.indexOf(":");
  const host = colon < 0 ? hostPort : hostPort.slice(0, colon);
  if (!/^[A-Za-z0-9.-]+$/.test(host)) return "The host name is not valid.";
  if (colon < 0) return null;
  const port = hostPort.slice(colon + 1);
  return /^[1-9][0-9]{0,4}$/.test(port) && Number(port) <= 65535 ? null : "The port is not valid.";
}

function segmentProblem(segment: string): string | null {
  if (segment === "" || segment === "." || segment === "..") {
    return 'The owner and repository name cannot be empty, "." or "..".';
  }
  return /^[A-Za-z0-9._-]+$/.test(segment)
    ? null
    : 'The owner and repository name can hold only letters, digits, ".", "_" and "-".';
}

/** Why the server would refuse this repository URL, in its order of checks; null when it accepts it. */
export function repoURLProblem(url: string): string | null {
  if (url === "") return "Enter the repository URL.";
  if (!/^https:\/\//i.test(url)) return CLONE_ADDRESS;
  const rest = url.slice("https://".length);
  if (rest.includes("@")) return "Remove the user name or token: Suiro reads the repository through its GitHub App.";
  if (/[?#%\\ ]/.test(rest)) return "Remove ?, #, %, \\ and spaces from the address.";
  const parts = rest.replace(/\/$/, "").split("/");
  if (parts.length !== 3) return CLONE_ADDRESS;
  const [host = "", owner = "", name = ""] = parts;
  return hostProblem(host) ?? segmentProblem(owner) ?? segmentProblem(name.replace(/\.git$/, ""));
}

const leavesFolder = (path: string) => path.startsWith("/") || path.includes("\\") || path.split("/").includes("..");

function pathProblem(path: string): string | null {
  if (path.startsWith("/")) return 'Use a path relative to the repository root, without a leading "/".';
  if (path.includes("\\")) return 'Use "/" between folders, not "\\".';
  return leavesFolder(path) ? "Use a path inside the repository, without .." : null;
}

function nameProblem(value: string, missing: string): string | null {
  if (value === "") return missing;
  return value.includes("/") ? NO_SLASH : null;
}

function reservedProblem(environment: string): string | null {
  return RESERVED_ENVIRONMENTS.has(environment)
    ? `"${environment}" is reserved for environment sources; choose another environment name.`
    : null;
}

/**
 * The server's rules for one registration, plus whether a new environment's name is already listed.
 * `environments` undefined means the list is unavailable, so an existing environment is typed.
 */
export function validate(v: RegisterValues, environments: string[] | undefined): Validation {
  const n = normalize(v);
  const errors: Validation["errors"] = {};
  const set = (field: FieldName, message: string | null) => {
    if (message !== null) errors[field] = message;
  };

  const selected = n.environmentMode === "existing" && environments !== undefined;
  set(
    "environment",
    selected
      ? n.environment === ""
        ? "Choose an environment."
        : null
      : (nameProblem(n.environment, "Enter the environment name.") ?? reservedProblem(n.environment)),
  );
  set("team", nameProblem(n.team, "Enter the team."));
  set("name", nameProblem(n.name, "Enter the application name."));
  set("repoURL", repoURLProblem(n.repoURL));
  set("path", pathProblem(n.path));
  set("targetRevision", n.targetRevision === "" ? "Enter the branch or tag." : null);
  if (n.render === "helm") {
    const bad = n.valueFiles.find(leavesFolder);
    set(
      "valueFiles",
      bad === undefined ? null : `"${bad}" must be relative to the path, without a leading "/", "\\" or "..".`,
    );
  }
  set("namespace", n.namespace === "" ? "Enter the namespace." : null);

  const encoder = new TextEncoder();
  return {
    errors,
    nameTaken: n.environmentMode === "new" && (environments?.includes(n.environment) ?? false),
    tooLarge: registrationFiles(v).some((f) => encoder.encode(f.content).length > MAX_FILE_BYTES),
  };
}
