import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

export default defineConfig({
  plugins: [react()],
  build: { outDir: "dist/app", emptyOutDir: true },
  server: {
    proxy: {
      "/api": { target: process.env.SUIRO_API_URL ?? "http://localhost:8080", changeOrigin: true },
    },
  },
});
