import { ESLint } from "eslint";
import path from "node:path";
import stylelint from "stylelint";
import { describe, expect, it } from "vitest";

const root = path.resolve(__dirname, "..");
const tokens = path.join(root, "src/theme/tokens.css");
const other = path.join(root, "src/app/other.css");

async function style(code: string, file: string) {
  const r = await stylelint.lint({ code, codeFilename: file, cwd: root });
  return r.results[0]!.warnings;
}

async function script(code: string, file = path.join(root, "src/app/sample.tsx")) {
  const eslint = new ESLint({ cwd: root });
  const r = (await eslint.lintText(code, { filePath: file }))[0]!;
  return r.messages.filter((m) => m.severity === 2);
}

const bad = [
  "#fff",
  "#FF2A2A",
  "#1c1c1fcc",
  "red",
  "rebeccapurple",
  "rgb(0 0 0)",
  "rgba(0, 0, 0, 0.5)",
  "hsl(0 0% 0%)",
  "hsla(0, 0%, 0%, .5)",
  "hwb(0 0% 0%)",
  "lab(50% 0 0)",
  "lch(50% 0 0)",
  "oklab(50% 0 0)",
  "oklch(50% 0 0)",
  "color(srgb 1 0 0)",
];

describe("stylelint color rule", () => {
  it.each(bad)("rejects %s outside tokens.css", async (v) => {
    const w = await style(`.a {\n  color: ${v};\n}\n`, other);
    expect(w.length, `${v} should be rejected`).toBeGreaterThan(0);
  });

  it("rejects colors in other properties too", async () => {
    const w = await style(`.a {\n  border: 1px solid #fff;\n  background: linear-gradient(red, blue);\n}\n`, other);
    expect(w.length).toBeGreaterThan(0);
  });

  it.each(["#fff", "red", "rgb(0 0 0)", "oklch(50% 0 0deg)"])("accepts %s inside tokens.css", async (v) => {
    const w = await style(`[data-theme="x"] {\n  --bg: ${v};\n}\n`, tokens);
    expect(w).toEqual([]);
  });

  it("allows var() and color-mix over var()", async () => {
    const w = await style(
      `.a {\n  color: var(--text);\n  background: color-mix(in srgb, var(--accent) 20%, var(--bg));\n}\n`,
      other,
    );
    expect(w).toEqual([]);
  });
});

describe("eslint color rule", () => {
  it("rejects a hex string literal", async () => {
    expect((await script(`export const c = "#fff";\n`)).length).toBeGreaterThan(0);
  });

  it("rejects a template literal with a color function", async () => {
    expect((await script("export const c = `rgb(0 0 0)`;\n")).length).toBeGreaterThan(0);
  });

  it("rejects a color in JSX style", async () => {
    expect((await script(`export const A = () => <div style={{ color: "#FF2A2A" }} />;\n`)).length).toBeGreaterThan(0);
  });

  it("rejects hsl() in a string", async () => {
    expect((await script(`export const c = "hsl(0 0% 0%)";\n`)).length).toBeGreaterThan(0);
  });

  it.each(['"Analysis #123"', '"Rule #1234"', "`see #add above`"])("accepts non-color text %s", async (lit) => {
    expect(await script(`export const c = ${lit};\n`)).toEqual([]);
  });

  it.each(['"#fff"', '"#A1B2C3"', "`rgb(0 0 0)`", '"hsl(0 0% 0%)"'])("still rejects %s", async (lit) => {
    expect((await script(`export const c = ${lit};\n`)).length).toBeGreaterThan(0);
  });

  it("accepts var() and color-mix over var()", async () => {
    const m = await script(
      `export const a = "var(--text)";\nexport const b = "color-mix(in srgb, var(--accent) 20%, var(--bg))";\n`,
    );
    expect(m).toEqual([]);
  });
});
