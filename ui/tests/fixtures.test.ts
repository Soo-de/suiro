import Ajv2020 from "ajv/dist/2020";
import addFormats from "ajv-formats";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { parse } from "yaml";

const root = path.resolve(__dirname, "..");
const dir = path.join(root, "src/mocks/fixtures");
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Json = any;
const spec: Json = parse(readFileSync(path.resolve(root, "../internal/api/openapi.yaml"), "utf8"));
const index: { file: string; state: string }[] = JSON.parse(readFileSync(path.join(dir, "index.json"), "utf8"));

const ajv = new Ajv2020({ strict: false, allErrors: true });
addFormats(ajv);
ajv.addSchema(spec, "openapi");

function deref(node: Json): Json {
  let n = node;
  while (n && typeof n.$ref === "string" && n.$ref.startsWith("#/")) {
    n = n.$ref
      .slice(2)
      .split("/")
      .reduce((acc: Json, k: string) => acc[k.replace(/~1/g, "/").replace(/~0/g, "~")], spec);
  }
  return n;
}

const esc = (s: string) => s.replace(/~/g, "~0").replace(/\//g, "~1");

// Returns a $ref into the whole spec for the declared response schema, or undefined.
function schemaRef(method: string, urlPath: string, status: number, contentType: string): string | undefined {
  for (const [tpl, item] of Object.entries<Json>(spec.paths)) {
    const re = new RegExp("^" + tpl.split(/\{[^}]+\}/).map((s) => s.replace(/[.*+?^$()|[\]\\]/g, "\\$&")).join("[^/]+") + "$");
    if (!re.test(urlPath)) continue;
    const op = item[method.toLowerCase()];
    const res = op?.responses?.[String(status)];
    if (!res) return undefined;
    const resolved = deref(res);
    const media = resolved.content?.[contentType];
    if (!media?.schema) return undefined;
    if (typeof media.schema.$ref === "string") return "openapi" + media.schema.$ref;
    if (res.$ref) return "openapi" + res.$ref + "/content/" + esc(contentType) + "/schema";
    return `openapi#/paths/${esc(tpl)}/${method.toLowerCase()}/responses/${status}/content/${esc(contentType)}/schema`;
  }
  return undefined;
}

describe("fixtures", () => {
  it("index lists existing files and every fixture file is listed", () => {
    const listed = index.map((i) => i.file).sort();
    expect(new Set(listed).size).toBe(listed.length);
    const onDisk = readdirSync(dir).filter((f) => f.endsWith(".json") && f !== "index.json").sort();
    expect(listed).toEqual(onDisk);
    for (const i of index) expect(i.state.trim().length).toBeGreaterThan(0);
  });

  describe.each(index.map((i) => i.file))("%s", (file) => {
    const fx: Json = JSON.parse(readFileSync(path.join(dir, file), "utf8"));

    it("has the recorded shape", () => {
      expect(fx.request.method).toBe("GET");
      expect(fx.request.url).toMatch(/^\/api\/v1\//);
      expect(typeof fx.status).toBe("number");
      expect(typeof fx.content_type).toBe("string");
      expect(fx).toHaveProperty("body");
      if ("changes" in fx) expect(fx).toHaveProperty("derived_from");
    });

    it("body is valid against the declared response schema", () => {
      const urlPath = new URL(fx.request.url, "http://x").pathname;
      const ref = schemaRef(fx.request.method, urlPath, fx.status, fx.content_type);
      expect(ref, `no schema declared for ${fx.request.method} ${urlPath} ${fx.status} ${fx.content_type}`).toBeDefined();
      const validate = ajv.compile({ $ref: ref });
      const ok = validate(fx.body);
      expect(ok, JSON.stringify(validate.errors?.slice(0, 5))).toBe(true);
    });
  });
});
