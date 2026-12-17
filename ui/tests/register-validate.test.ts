import { describe, expect, it } from "vitest";
import { MAX_FILE_BYTES, registrationFiles } from "../src/registrations/files";
import { repoURLProblem, validate, type FieldName } from "../src/registrations/validate";
import { EMPTY_VALUES, type RegisterValues } from "../src/registrations/values";

const valid: RegisterValues = {
  ...EMPTY_VALUES,
  newEnvironment: "payments-dev",
  team: "payments",
  name: "api",
  repoURL: "https://github.com/acme/payments",
  path: "deploy/chart",
  targetRevision: "main",
  namespace: "payments",
};
const errorsOf = (patch: Partial<RegisterValues>, envs: string[] | undefined = ["lab"]) =>
  validate({ ...valid, ...patch }, envs).errors;

const SLASH = 'A name cannot contain "/".';
const CLONE = "Use the https clone address, e.g. https://github.com/acme/payments";
const USERINFO = "Remove the user name or token: Suiro reads the repository through its GitHub App.";
const FORBIDDEN = "Remove ?, #, %, \\ and spaces from the address.";
const HOST = "The host name is not valid.";
const PORT = "The port is not valid.";
const EMPTY_PART = 'The owner and repository name cannot be empty, "." or "..".';
const CHARS = 'The owner and repository name can hold only letters, digits, ".", "_" and "-".';
const LEADING = 'Use a path relative to the repository root, without a leading "/".';
const BACKSLASH = 'Use "/" between folders, not "\\".';
const DOTDOT = "Use a path inside the repository, without ..";

describe("validation", () => {
  it("accepts valid values", () => {
    expect(validate(valid, ["lab"])).toEqual({ errors: {}, nameTaken: false, tooLarge: false });
  });

  it("reports every required field of an empty form", () => {
    expect(validate(EMPTY_VALUES, []).errors).toEqual({
      environment: "Enter the environment name.",
      team: "Enter the team.",
      name: "Enter the application name.",
      repoURL: "Enter the repository URL.",
      targetRevision: "Enter the branch or tag.",
      namespace: "Enter the namespace.",
    });
  });

  it.each<[FieldName, Partial<RegisterValues>, string]>([
    ["environment", { newEnvironment: "  " }, "Enter the environment name."],
    ["environment", { newEnvironment: "a/b" }, SLASH],
    ["team", { team: "  " }, "Enter the team."],
    ["team", { team: "a/b" }, SLASH],
    ["environment", { newEnvironment: "aws" }, '"aws" is reserved for environment sources; choose another environment name.'],
    ["environment", { newEnvironment: " cluster " }, '"cluster" is reserved for environment sources; choose another environment name.'],
    ["name", { name: " " }, "Enter the application name."],
    ["name", { name: "a/b" }, SLASH],
    ["repoURL", { repoURL: " " }, "Enter the repository URL."],
    ["targetRevision", { targetRevision: " " }, "Enter the branch or tag."],
    ["namespace", { namespace: " " }, "Enter the namespace."],
  ])("%s: %j", (field, patch, message) => {
    expect(errorsOf(patch)).toEqual({ [field]: message });
  });

  it.each(["aws", "cluster", "AWS", "Cluster", "aws-team", "my team", "Ünïcode"])("accepts the team %j", (team) => {
    expect(errorsOf({ team })).toEqual({});
  });

  it("does not restrict names or namespace beyond the table", () => {
    expect(errorsOf({ newEnvironment: "Ödeme Ortamı", name: "My App", namespace: "Not A/Valid NS" })).toEqual({});
  });

  it("asks to choose an environment when the select has nothing chosen", () => {
    expect(errorsOf({ environmentMode: "existing", existingEnvironment: "" }, ["lab"])).toEqual({
      environment: "Choose an environment.",
    });
    expect(errorsOf({ environmentMode: "existing", existingEnvironment: "" }, [])).toEqual({
      environment: "Choose an environment.",
    });
  });

  it("treats the existing environment as typed text when the list is unavailable", () => {
    const v = { ...valid, environmentMode: "existing" as const };
    expect(validate({ ...v, existingEnvironment: "" }, undefined).errors).toEqual({ environment: "Enter the environment name." });
    expect(validate({ ...v, existingEnvironment: "a/b" }, undefined).errors).toEqual({ environment: SLASH });
    expect(validate({ ...v, existingEnvironment: "lab" }, undefined).errors).toEqual({});
  });
});

describe("repository URL", () => {
  it.each([
    "https://github.com/acme/payments",
    "HTTPS://github.com/acme/payments",
    "HtTpS://GitHub.com/Acme/Pay.ments",
    "https://github.com/acme/payments/",
    "https://github.com/acme/payments.git",
    "https://github.com/acme/payments.git/",
    "https://github.com/acme/x.git",
    "https://github.com:443/acme/payments",
    "https://github.com:1/acme/payments",
    "https://github.com:65535/acme/payments",
    "https://git-hub.example.co/a_b/c-d.e",
  ])("accepts %s", (url) => {
    expect(repoURLProblem(url)).toBeNull();
    expect(errorsOf({ repoURL: url })).toEqual({});
  });

  it.each([
    ["git@github.com:acme/payments", CLONE],
    ["http://github.com/acme/payments", CLONE],
    ["github.com/acme/payments", CLONE],
    ["ssh://github.com/acme/payments", CLONE],
    ["https://user@github.com/acme/payments", USERINFO],
    ["https://x:token@github.com/acme/payments", USERINFO],
    ["https://github.com/acme/payments?ref=main", FORBIDDEN],
    ["https://github.com/acme/payments#readme", FORBIDDEN],
    ["https://github.com/acme/pay%20ments", FORBIDDEN],
    ["https://github.com\\acme\\payments", FORBIDDEN],
    ["https://github.com/acme/pay ments", FORBIDDEN],
    ["https://github.com", CLONE],
    ["https://github.com/acme", CLONE],
    ["https://github.com/acme/", CLONE],
    ["https://github.com/acme/payments/tree/main/deploy", CLONE],
    ["https://github.com/acme/payments//", CLONE],
    ["https:///acme/payments", HOST],
    ["https://git_hub.com/acme/payments", HOST],
    ["https://gïthub.com/acme/payments", HOST],
    ["https://:443/acme/payments", HOST],
    ["https://github.com:0/acme/payments", PORT],
    ["https://github.com:08/acme/payments", PORT],
    ["https://github.com:65536/acme/payments", PORT],
    ["https://github.com:/acme/payments", PORT],
    ["https://github.com:abc/acme/payments", PORT],
    ["https://github.com//payments", EMPTY_PART],
    ["https://github.com/./payments", EMPTY_PART],
    ["https://github.com/../payments", EMPTY_PART],
    ["https://github.com/acme/.", EMPTY_PART],
    ["https://github.com/acme/..", EMPTY_PART],
    ["https://github.com/acme/.git", EMPTY_PART],
    ["https://github.com/ac~me/payments", CHARS],
    ["https://github.com/acme/paymënts", CHARS],
    ["https://github.com/acme/pay😀", CHARS],
  ])("refuses %s", (url, message) => {
    expect(repoURLProblem(url)).toBe(message);
    expect(errorsOf({ repoURL: url })).toEqual({ repoURL: message });
  });
});

describe("paths", () => {
  it.each(["", ".", "./deploy", "deploy/..x", "deploy/x..", "deploy/my chart/", "..."])("accepts the path %j", (path) => {
    expect(errorsOf({ path })).toEqual({});
  });

  it.each([
    ["/deploy", LEADING],
    ["/", LEADING],
    ["deploy\\chart", BACKSLASH],
    ["..", DOTDOT],
    ["a/../b", DOTDOT],
    ["a/..", DOTDOT],
    ["../a", DOTDOT],
  ])("refuses the path %j", (path, message) => {
    expect(errorsOf({ path })).toEqual({ path: message });
  });

  it.each(["/values.yaml", "a\\b.yaml", "../values.yaml", "a/../b.yaml"])("refuses the Helm value file %j, naming it", (piece) => {
    expect(errorsOf({ render: "helm", valueFiles: `ok.yaml, ${piece} ` })).toEqual({
      valueFiles: `"${piece}" must be relative to the path, without a leading "/", "\\" or "..".`,
    });
  });

  it("accepts relative value files and empty pieces", () => {
    expect(errorsOf({ render: "helm", valueFiles: " ./a.yaml, ,sub/b.yaml, " })).toEqual({});
  });

  it.each(["plain", "kustomize"] as const)("ignores value files with render %s", (render) => {
    expect(errorsOf({ render, valueFiles: "/etc/x" })).toEqual({});
  });
});

describe("name taken", () => {
  it("matches the trimmed name exactly and is not a field error", () => {
    for (const newEnvironment of ["lab", "  lab  "]) {
      const r = validate({ ...valid, newEnvironment }, ["lab"]);
      expect(r.nameTaken).toBe(true);
      expect(r.errors).toEqual({});
    }
  });

  it.each(["Lab", "lab2", "la"])("does not treat %j as taken", (newEnvironment) => {
    expect(validate({ ...valid, newEnvironment }, ["lab"]).nameTaken).toBe(false);
  });

  it("is not checked when the list is unavailable or the mode is existing", () => {
    expect(validate({ ...valid, newEnvironment: "lab" }, undefined).nameTaken).toBe(false);
    expect(
      validate({ ...valid, environmentMode: "existing", existingEnvironment: "lab", newEnvironment: "lab" }, ["lab"]).nameTaken,
    ).toBe(false);
  });
});

describe("file size", () => {
  const bytes = (v: RegisterValues) => new TextEncoder().encode(registrationFiles(v)[1]!.content).length;

  it("allows a file of exactly 1 MiB and flags one byte more", () => {
    const room = MAX_FILE_BYTES - bytes({ ...valid, namespace: "x" }) + 1;
    const exact = { ...valid, namespace: "x".repeat(room) };
    expect(bytes(exact)).toBe(MAX_FILE_BYTES);
    expect(validate(exact, []).tooLarge).toBe(false);
    expect(validate({ ...valid, namespace: "x".repeat(room + 1) }, []).tooLarge).toBe(true);
  });

  it("counts UTF-8 bytes, not characters", () => {
    expect(validate({ ...valid, namespace: "é".repeat(600_000) }, []).tooLarge).toBe(true);
  });
});
