import js from "@eslint/js";
import reactHooks from "eslint-plugin-react-hooks";
import reactRefresh from "eslint-plugin-react-refresh";
import globals from "globals";
import tseslint from "typescript-eslint";
import noRawColor from "./eslint-rules/no-raw-color.js";

export default tseslint.config(
  { ignores: ["dist", "dist-mock", "node_modules", "src/api/schema.gen.ts", "src/mocks/recorded", "mock-public"] },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  {
    files: ["**/*.{ts,tsx}"],
    languageOptions: { globals: globals.browser },
    plugins: { "react-hooks": reactHooks, "react-refresh": reactRefresh },
    rules: {
      ...reactHooks.configs.recommended.rules,
      "react-refresh/only-export-components": ["warn", { allowConstantExport: true }],
    },
  },
  {
    files: ["*.{js,ts}", "eslint-rules/**/*.js", "tests/**/*.{ts,tsx}"],
    languageOptions: { globals: { ...globals.browser, ...globals.node } },
  },
  {
    files: ["src/**/*.{ts,tsx}"],
    plugins: { suiro: { rules: { "no-raw-color": noRawColor } } },
    rules: {
      "suiro/no-raw-color": "error",
    },
  },
);
