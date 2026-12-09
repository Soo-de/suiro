import js from "@eslint/js";
import reactHooks from "eslint-plugin-react-hooks";
import reactRefresh from "eslint-plugin-react-refresh";
import globals from "globals";
import tseslint from "typescript-eslint";

// A literal is a color only when its whole value is one: "Analysis #123" is not.
const COLOR =
  "^\\s*(?:#(?:[0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})\\s*$|(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\\()";
const colorMessage = "Colors live in src/theme/tokens.css; use var(--token).";

export default tseslint.config(
  { ignores: ["dist", "node_modules", "src/api/schema.gen.ts", "src/mocks/recorded", "mock-public"] },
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
    files: ["*.{js,ts}", "tests/**/*.{ts,tsx}"],
    languageOptions: { globals: { ...globals.browser, ...globals.node } },
  },
  {
    files: ["src/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-syntax": [
        "error",
        { selector: `Literal[value=/${COLOR}/i]`, message: colorMessage },
        { selector: `TemplateElement[value.raw=/${COLOR}/i]`, message: colorMessage },
      ],
    },
  },
);
