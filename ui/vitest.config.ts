import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";
import { buildVersion } from "./vite.config";

export default defineConfig({
  plugins: [react()],
  // Tests see the same version as the build.
  define: { "import.meta.env.SUIRO_VERSION": JSON.stringify(buildVersion()) },
  test: {
    environment: "jsdom",
    globals: true,
    include: ["tests/**/*.test.{ts,tsx}"],
    setupFiles: ["./src/test-setup.ts"],
  },
});
