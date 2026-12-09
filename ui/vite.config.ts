import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

export default defineConfig(({ mode }) => ({
  plugins: [react()],
  // The msw worker script is served only in mock mode; it must not reach the production build.
  publicDir: mode === "mock" ? "mock-public" : false,
  build: { outDir: "dist/app", emptyOutDir: true },
  server: {
    proxy: {
      "/api": { target: process.env.SUIRO_API_URL ?? "http://localhost:8080", changeOrigin: true },
    },
  },
}));
