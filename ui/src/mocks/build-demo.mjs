// Run from ui/ by `npm run build:demo [-- --base=/path/]`: the mock build in the demo scenario, for a static host
// that serves 404.html for unknown paths (GitHub Pages), so every page address can be opened, reloaded and shared.
import console from "node:console";
import { spawnSync } from "node:child_process";
import { copyFileSync } from "node:fs";
import process from "node:process";

const outDir = "dist-mock";
const env = { ...process.env, VITE_MOCK_SCENARIO: "demo" };
const run = (command, args) => {
  const { status } = spawnSync(command, args, { stdio: "inherit", env });
  if (status !== 0) process.exit(status ?? 1);
};

run("npx", ["vite", "build", "--mode", "mock", "--outDir", outDir, ...process.argv.slice(2)]);
run(process.execPath, ["src/mocks/check-build.mjs"]);
copyFileSync(`${outDir}/index.html`, `${outDir}/404.html`);
console.log(`demo build: ${outDir}/404.html written`);
