import path from "node:path";
import ts from "typescript";
import { describe, expect, it } from "vitest";

const root = path.resolve(__dirname, "..");

// Type-checks a virtual src/ file under the app project's tsconfig; returns the messages.
function diagnose(code: string): string[] {
  const cfg = ts.readConfigFile(path.join(root, "tsconfig.app.json"), ts.sys.readFile);
  const parsed = ts.parseJsonConfigFileContent(cfg.config, ts.sys, root);
  const virtual = path.join(root, "src/__virtual_env_probe.ts");
  const host = ts.createCompilerHost(parsed.options);
  const readFile = host.readFile.bind(host);
  const fileExists = host.fileExists.bind(host);
  const getSourceFile = host.getSourceFile.bind(host);
  host.readFile = (f) => (f === virtual ? code : readFile(f));
  host.fileExists = (f) => f === virtual || fileExists(f);
  host.getSourceFile = (f, opts, ...rest) =>
    f === virtual ? ts.createSourceFile(f, code, opts) : getSourceFile(f, opts, ...rest);
  const program = ts.createProgram([virtual], parsed.options, host);
  return ts
    .getPreEmitDiagnostics(program, program.getSourceFile(virtual))
    .map((d) => ts.flattenDiagnosticMessageText(d.messageText, "\n"));
}

describe("app project has no Node globals", () => {
  it("rejects process.env in src", () => {
    expect(diagnose("export const x = process.env.FOO;\n").join("\n")).toMatch(/process/);
  });

  it("accepts import.meta.env in src", () => {
    expect(diagnose("export const x = import.meta.env.MODE;\n")).toEqual([]);
  });
});
