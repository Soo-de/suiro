import { describe, expect, it } from "vitest";
import { parse, parseAllDocuments } from "yaml";
import { MAX_FILE_BYTES, fileSegment, registrationFiles, yamlString } from "../src/registrations/files";
import { EMPTY_VALUES, normalize, type RegisterValues } from "../src/registrations/values";
import cases from "./golden/registrations/cases.json";

type Case = { values: RegisterValues; files: { path: string; golden: string }[] };
const goldens = import.meta.glob<string>("./golden/registrations/*/*.yaml", { eager: true, query: "?raw", import: "default" });

const IDS = ["G1", "G2", "G3", "G4", "G5", "G6", "G7", "G8", "G9"];
const load = (id: string): Case => (cases as unknown as Record<string, Case>)[id]!;
const golden = (file: string): string => goldens[`./golden/registrations/${file}`]!;
const kindOf = (path: string) => (path.startsWith("environments/") ? "Environment" : "Application");

/** What the file of one kind must parse to, from the normalized values. */
function testRegExpected(kind: string, v: RegisterValues) {
  const n = normalize(v);
  if (kind === "Environment") return { apiVersion: "suiro/v1", kind, name: n.environment };
  return {
    apiVersion: "suiro/v1",
    kind,
    name: n.name,
    team: n.team,
    environment: n.environment,
    source: {
      repoURL: n.repoURL,
      path: n.path,
      targetRevision: n.targetRevision,
      render: n.render,
      ...(n.render === "helm" && n.valueFiles.length ? { helm: { valueFiles: n.valueFiles } } : {}),
    },
    destination: { namespace: n.namespace },
  };
}

describe("values", () => {
  it("EMPTY_VALUES starts as a new plain registration with empty strings", () => {
    expect(EMPTY_VALUES).toEqual({
      environmentMode: "new",
      newEnvironment: "",
      existingEnvironment: "",
      team: "",
      name: "",
      repoURL: "",
      path: "",
      targetRevision: "",
      render: "plain",
      valueFiles: "",
      namespace: "",
    });
  });

  it("normalize trims every value, splits value files and picks the environment by mode", () => {
    const v: RegisterValues = {
      ...EMPTY_VALUES,
      newEnvironment: " new-one ",
      existingEnvironment: " old-one ",
      team: " t ",
      name: "\tn ",
      render: "helm",
      valueFiles: " a.yaml , ,b.yaml, ",
    };
    expect(normalize(v)).toMatchObject({ environment: "new-one", team: "t", name: "n", valueFiles: ["a.yaml", "b.yaml"] });
    expect(normalize({ ...v, environmentMode: "existing" }).environment).toBe("old-one");
    expect(normalize({ ...v, valueFiles: "" }).valueFiles).toEqual([]);
  });
});

describe("generated files", () => {
  it.each(IDS)("%s gives the golden paths and bytes", (id) => {
    const c = load(id);
    const files = registrationFiles(c.values);
    expect(files.map((f) => f.path)).toEqual(c.files.map((f) => f.path));
    expect(files.map((f) => f.kind)).toEqual(c.files.map((f) => kindOf(f.path)));
    expect(files.map((f) => f.content)).toEqual(c.files.map((f) => golden(f.golden)));
  });

  it.each(IDS)("%s parses as YAML 1.1 into one document of strings equal to the values", (id) => {
    const c = load(id);
    const files = registrationFiles(c.values);
    expect(files.length).toBeGreaterThan(0);
    for (const f of files) {
      expect(parseAllDocuments(f.content, { version: "1.1" })).toHaveLength(1);
      expect(parse(f.content, { version: "1.1", uniqueKeys: true })).toStrictEqual(testRegExpected(f.kind, c.values));
    }
  });

  it("G9, G1 with surrounding spaces, is byte-identical to G1", () => {
    expect(registrationFiles(load("G9").values)).toEqual(registrationFiles(load("G1").values));
  });

  it("G1 stays within the size limit of 1 MiB", () => {
    expect(MAX_FILE_BYTES).toBe(1_048_576);
    for (const f of registrationFiles(load("G1").values)) {
      expect(new TextEncoder().encode(f.content).length).toBeLessThanOrEqual(MAX_FILE_BYTES);
    }
  });

  it("does not emit value files typed before the render was changed", () => {
    const v = { ...load("G1").values, render: "plain" as const };
    expect(registrationFiles(v)[1]!.content).not.toContain("helm");
  });
});

describe("yamlString", () => {
  it.each([
    ["", '""'],
    ["abc", '"abc"'],
    ['a"b', '"a\\"b"'],
    ["a\\b", '"a\\\\b"'],
    ["\u0000", '"\\u0000"'],
    ["a\tb", '"a\\u0009b"'],
    ["a\nb", '"a\\u000Ab"'],
    ["a\rb", '"a\\u000Db"'],
    ["\u001f", '"\\u001F"'],
    ["\u007f", '"\\u007F"'],
    ["\u0085", '"\\u0085"'],
    ["\u009f", '"\\u009F"'],
    [" ", '"\\u2028"'],
    [" ", '"\\u2029"'],
    ["﻿", '"\\uFEFF"'],
    ["￾", '"\\uFFFE"'],
    ["￿", '"\\uFFFF"'],
  ])("escapes %j", (input, want) => {
    expect(yamlString(input)).toBe(want);
  });

  it.each([" ~", " ", "ö ı", "😀", "'/:#{}[]", "‧‪", "�"])("keeps %j literal", (s) => {
    expect(yamlString(s)).toBe('"' + s + '"');
  });
});

describe("fileSegment", () => {
  it.each([
    ["payments-dev", "payments-dev"],
    ["Ab_1.2", "Ab_1.2"],
    ["ödeme ortamı", "ödeme-ortamı"],
    ["東京١", "東京١"],
    ['a"b\\c', "a-b-c"],
    ["x: y #z", "x--y--z"],
    ["a/b", "a-b"],
    ["a\tb", "a-b"],
    [".hidden", "_.hidden"],
    ["..", "_.."],
    [".", "_."],
    ["a.", "a."],
  ])("%j becomes %j", (input, want) => {
    expect(fileSegment(input)).toBe(want);
  });
});
