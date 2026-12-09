import js from "@eslint/js";
import reactHooks from "eslint-plugin-react-hooks";
import reactRefresh from "eslint-plugin-react-refresh";
import globals from "globals";
import tseslint from "typescript-eslint";

const colorMessage = "Colors live in src/theme/tokens.css; use var(--token).";

const HEX = /(?<![\w&#])#(?:[0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})(?![\w-])/gi;
const COLOR_FN = /(?<![\w-])(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/i;
const BORDER_STYLES = new Set(["solid", "dashed", "dotted", "double", "groove", "ridge", "inset", "outset"]);

// "#" + decimal digits right after a letter word and a space reads as a number ("Analysis #123"),
// unless the word is a border style ("1px solid #000" is a color). The word must start the text or
// follow whitespace, so the unit of a length ("4px #000") is not a word.
function isNumberReference(text, match) {
  if (!/^#\d+$/.test(match[0])) return false;
  const word = /(?:^|\s)([A-Za-z]+) $/.exec(text.slice(0, match.index));
  return word !== null && !BORDER_STYLES.has(word[1].toLowerCase());
}

function hasColor(text) {
  if (COLOR_FN.test(text)) return true;
  return [...text.matchAll(HEX)].some((m) => !isNumberReference(text, m));
}

const noRawColor = {
  meta: { type: "problem", schema: [], messages: { color: colorMessage } },
  create(context) {
    return {
      Literal(node) {
        if (typeof node.value === "string" && hasColor(node.value)) context.report({ node, messageId: "color" });
      },
      TemplateLiteral(node) {
        // Each ${…} becomes a character that is neither a word nor whitespace: "${w}px solid #fff" keeps its
        // context, a color right after an expression ("${p}#fff") still stands as a token, and the unit in
        // "${w}px #000" does not read as a word.
        const text = node.quasis.map((q) => q.value.cooked ?? q.value.raw).join("\u0000");
        if (hasColor(text)) context.report({ node, messageId: "color" });
      },
    };
  },
};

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
    plugins: { suiro: { rules: { "no-raw-color": noRawColor } } },
    rules: {
      "suiro/no-raw-color": "error",
    },
  },
);
