// Run from ui/ by `npm run build:mock`: fails when a recorded response is missing from the mock bundle.
import console from "node:console";
import { readdirSync, readFileSync } from "node:fs";
import process from "node:process";

const fixtures = "src/mocks/fixtures";
const assets = "dist-mock/assets";

const bundle = readdirSync(assets)
  .filter((name) => name.endsWith(".js"))
  .map((name) => readFileSync(`${assets}/${name}`, "utf8"))
  .join("\n");

// A recorded detail's request URL names its query, so app code alone cannot hold all of them.
const names = readdirSync(fixtures).filter((name) => name.endsWith(".json") && name !== "index.json");
const missing = names.filter((name) => {
  const { request } = JSON.parse(readFileSync(`${fixtures}/${name}`, "utf8"));
  return !bundle.includes(request.url);
});

if (names.length === 0 || missing.length > 0) {
  console.error(`mock build: ${missing.length} of ${names.length} fixtures are not in the bundle`);
  process.exit(1);
}
console.log(`mock build: ${names.length} fixtures bundled`);
