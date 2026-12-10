import react from "@vitejs/plugin-react";
import { readFileSync } from "node:fs";
import { defineConfig } from "vite";

/** The product version: SUIRO_VERSION when set, else the repository's VERSION file, else "dev". */
export function buildVersion(): string {
  const given = process.env.SUIRO_VERSION?.trim();
  if (given) return given;
  try {
    return readFileSync(new URL("../VERSION", import.meta.url), "utf8").trim() || "dev";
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
