import react from "@vitejs/plugin-react";
import { execFileSync } from "node:child_process";
import { defineConfig } from "vite";

// The same string the server binary carries: SUIRO_VERSION, else `git describe`, else "dev".
function buildVersion(): string {
  const given = process.env.SUIRO_VERSION?.trim();
  if (given) return given;
  try {
    const described = execFileSync("git", ["describe", "--tags", "--always", "--dirty"], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
    return described || "dev";
  } catch {
    return "dev";
  }
}

export default defineConfig(({ mode }) => ({
  plugins: [react()],
  define: { "import.meta.env.SUIRO_VERSION": JSON.stringify(buildVersion()) },
  // The msw worker script is served only in mock mode; it must not reach the production build.
  publicDir: mode === "mock" ? "mock-public" : false,
  build: { outDir: "dist/app", emptyOutDir: true },
  server: {
    proxy: {
      "/api": { target: process.env.SUIRO_API_URL ?? "http://localhost:8080", changeOrigin: true },
    },
  },
}));
