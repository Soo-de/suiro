import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

const css = readFileSync(path.resolve(__dirname, "../src/theme/tokens.css"), "utf8");

function parseThemes(src: string): Record<string, Record<string, string>> {
  const out: Record<string, Record<string, string>> = {};
  for (const m of src.matchAll(/\[data-theme="([^"]+)"\]\s*\{([^}]*)\}/g)) {
    const props: Record<string, string> = (out[m[1]!] ??= {});
    for (const d of m[2]!.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) props[d[1]!] = d[2]!.trim().toUpperCase();
  }
  return out;
}

const themes = parseThemes(css);
const keys = ["bg", "surface", "raised", "line", "text", "muted", "accent", "link", "allow", "deny", "cond", "unk"] as const;
const cssName: Record<string, string> = {
  bg: "--bg", surface: "--surface", raised: "--raised", line: "--line", text: "--text", muted: "--muted",
  accent: "--accent", link: "--link", allow: "--status-allow", deny: "--status-deny", cond: "--status-placement", unk: "--status-unknown",
};

const table: Record<string, string> = {
  washi: "F2EDE4 FAF7F1 E9E2D6 DBD2C3 1C1C1F 6B655C C8291F 2F4E8F 2A7349 C8291F 8A5A06 636773",
  kami: "FFFFFF F7F7F6 EDEDEB E0E0DD 0E0E10 5A5A60 E01414 1F47B8 0A8045 E01414 A36100 4B5563",
  kiri: "E8EDF0 F4F7F9 DAE2E7 C9D3DA 13202C 525F6B C21F24 1D4C9C 1C7049 C21F24 855400 5A6270",
  sumi: "1F1E23 27262C 302F36 3B3A41 ECE6DA A39D91 FF6A5C 93AEEA 6CC795 FF6A5C E8B85C 9EA3B0",
  gece: "16161A 1D1D22 25252B 2F2F36 FAF8F5 9C9BA4 FF2A2A 6F9BFF 22D47E FF2A2A FFB020 8D94A8",
  urushi: "08080A 101013 18181C 3A3A42 FFFFFF B6B5BE FF2A2A 7FAEFF 00E27C FF2A2A FFC61A A9B1C6",
};
const cb = { allow: "009E73", deny: "D55E00", cond: "F0E442", unk: "C4C4C4" };
const brand = { "--brand-ink": "#16161A", "--brand-paper": "#FAF8F5", "--brand-red": "#FF2A2A" };
const ids = Object.keys(table).flatMap((t) => [t, `${t}-cb`]);

function expected(id: string): Record<string, string> {
  const v = table[id.replace(/-cb$/, "")]!.split(" ");
  const e: Record<string, string> = {};
  keys.forEach((k, i) => (e[cssName[k]!] = "#" + v[i]));
  if (id.endsWith("-cb")) for (const [k, c] of Object.entries(cb)) e[cssName[k]!] = "#" + c;
  return e;
}

describe("tokens.css", () => {
  it("defines exactly the 12 themes", () => {
    expect(Object.keys(themes).sort()).toEqual([...ids].sort());
  });

  describe.each(ids)("%s", (id) => {
    it("has the design values", () => {
      for (const [k, v] of Object.entries(expected(id))) expect(themes[id]?.[k], `${id} ${k}`).toBe(v);
    });
    it("has the brand colors", () => {
      for (const [k, v] of Object.entries(brand)) expect(themes[id]?.[k], `${id} ${k}`).toBe(v);
    });
  });
});

function lum(hex: string): number {
  const c = [1, 3, 5]
    .map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map((x) => (x <= 0.03928 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4));
  return 0.2126 * c[0]! + 0.7152 * c[1]! + 0.0722 * c[2]!;
}
function contrast(a: string, b: string): number {
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x);
  return (hi! + 0.05) / (lo! + 0.05);
}

describe("contrast", () => {
  it("washi text and muted on bg and surface are at least 4.5:1", () => {
    const t = themes["washi"]!;
    for (const fg of ["--text", "--muted"])
      for (const bg of ["--bg", "--surface"]) expect(contrast(t[fg]!, t[bg]!), `${fg} on ${bg}`).toBeGreaterThanOrEqual(4.5);
  });

  it("reports the other themes without enforcing", () => {
    const lines: string[] = [];
    for (const id of Object.keys(themes).filter((i) => i !== "washi")) {
      const t = themes[id]!;
      for (const fg of ["--text", "--muted"])
        for (const bg of ["--bg", "--surface"]) {
          const r = contrast(t[fg]!, t[bg]!);
          lines.push(`${id.padEnd(10)} ${fg} on ${bg}: ${r.toFixed(2)}${r < 4.5 ? "  LOW" : ""}`);
        }
    }
    console.log(lines.join("\n"));
    expect(lines.length).toBeGreaterThan(0);
  });
});
