import { readdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

const srcDir = path.resolve(__dirname, "../src");
const css = readFileSync(path.join(srcDir, "theme/tokens.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

const norm = (s: string) => s.replace(/\s+/g, " ").trim();

type Block = { selector: string; decls: Record<string, string>; count: number };

function blocks(): Block[] {
  const out: Block[] = [];
  for (const m of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const decls: Record<string, string> = {};
    let count = 0;
    for (const d of m[2]!.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) {
      decls[d[1]!] = norm(d[2]!);
      count++;
    }
    out.push({ selector: norm(m[1]!), decls, count });
  }
  return out;
}

const all = blocks();
const mix = (status: string, pct: number) => "color-mix(in srgb, var(--" + status + ") " + pct + "%, var(--surface))";

const derivedRoot: Record<string, string> = {
  "--status-allow-bg": mix("status-allow", 13),
  "--status-allow-fg": "var(--status-allow)",
  "--status-deny-bg": mix("status-deny", 11),
  "--status-deny-fg": "var(--status-deny)",
  "--on-status-deny": "var(--text)",
  "--status-unknown-bg": mix("status-unknown", 14),
  "--status-unknown-fg": "var(--status-unknown)",
  "--status-placement-bg": mix("status-placement", 14),
  "--status-placement-fg": "var(--status-placement)",
  "--sel": "color-mix(in srgb, var(--raised) 60%, var(--surface))",
  "--strong": "var(--muted)",
  "--on-strong": "var(--bg)",
  "--bar": "var(--text)",
  "--on-bar": "var(--bg)",
};

const rootSel = ":root, [data-theme]";
const darkSel = '[data-theme^="sumi"], [data-theme^="gece"], [data-theme^="urushi"]';
const cbSel = '[data-theme$="-cb"]';

describe("derived roles", () => {
  it("has a `:root, [data-theme]` block with exactly the 14 derived declarations", () => {
    const b = all.find((x) => x.selector === rootSel);
    expect(b, "block with selector :root, [data-theme]").toBeDefined();
    expect(b!.count).toBe(14);
    expect(b!.decls).toEqual(derivedRoot);
  });

  it("follows with the dark-theme block and then the colorblind block", () => {
    const iRoot = all.findIndex((x) => x.selector === rootSel);
    const iDark = all.findIndex((x) => x.selector === darkSel);
    const iCb = all.findIndex((x) => x.selector === cbSel);
    expect(iDark).toBeGreaterThan(iRoot);
    expect(iCb).toBeGreaterThan(iDark);
    expect(all[iDark]!.decls).toEqual({ "--bar": "var(--raised)", "--on-bar": "var(--text)" });
  });

  it("the -cb block maps each status -bg to its status token, each -fg to #000 and on-status-deny to #000", () => {
    const b = all.find((x) => x.selector === cbSel)!;
    expect(b).toBeDefined();
    const expected: Record<string, string> = { "--on-status-deny": "#000" };
    for (const s of ["allow", "deny", "unknown", "placement"]) {
      expected["--status-" + s + "-bg"] = "var(--status-" + s + ")";
      expected["--status-" + s + "-fg"] = "#000";
    }
    for (const [k, v] of Object.entries(expected)) expect(b.decls[k]?.toLowerCase(), k).toBe(v);
  });

  it("no other css or tsx file under src/ declares these properties", () => {
    const names = Object.keys(derivedRoot).map((n) => n.slice(2));
    const re = new RegExp("[\"']?--(" + names.join("|") + ")[\"']?\\s*:");
    const walk = (dir: string): string[] =>
      readdirSync(dir).flatMap((f) => {
        const p = path.join(dir, f);
        return statSync(p).isDirectory() ? walk(p) : [p];
      });
    const offenders = walk(srcDir)
      .filter((f) => /\.(css|tsx)$/.test(f) && path.basename(f) !== "tokens.css")
      .filter((f) => re.test(readFileSync(f, "utf8")));
    expect(offenders).toEqual([]);
  });
});
