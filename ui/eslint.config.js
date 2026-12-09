import js from "@eslint/js";
import reactHooks from "eslint-plugin-react-hooks";
import reactRefresh from "eslint-plugin-react-refresh";
import globals from "globals";
import tseslint from "typescript-eslint";

const HEX = "#(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{6}|[0-9a-fA-F]{3,4})(?![0-9a-zA-Z_-])";
const FN = "\\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\\(";
const colorMessage = "Colors live in src/theme/tokens.css; use var(--token).";

export default tseslint.config(
  { ignores: ["dist", "node_modules", "src/api/schema.gen.ts", "src/mocks/recorded", "public"] },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  {
    files: ["**/*.{ts,tsx}"],
    languageOptions: { globals: { ...globals.browser, ...globals.node } },
    plugins: { "react-hooks": reactHooks, "react-refresh": reactRefresh },
    rules: {
      ...reactHooks.configs.recommended.rules,
      "react-refresh/only-export-components": ["warn", { allowConstantExport: true }],
    },
  },
  {
    files: ["src/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-syntax": [
        "error",
        ...[HEX, FN].flatMap((re) => [
          { selector: `Literal[value=/${re.replaceAll("/", "\\/")}/i]`, message: colorMessage },
          { selector: `TemplateElement[value.raw=/${re.replaceAll("/", "\\/")}/i]`, message: colorMessage },
        ]),
      ],
    },
  },
);
