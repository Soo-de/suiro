import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react()],
  // Tests see SUIRO_VERSION when it is set, else "dev"; never the git state of the checkout.
  define: { "import.meta.env.SUIRO_VERSION": JSON.stringify(process.env.SUIRO_VERSION?.trim() || "dev") },
  test: {
    environment: "jsdom",
    globals: true,
    include: ["tests/**/*.test.{ts,tsx}"],
    setupFiles: ["./src/test-setup.ts"],
  },
});
