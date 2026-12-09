const colorRules = {
  "color-no-hex": true,
  "color-named": "never",
  "function-disallowed-list": ["rgb", "rgba", "hsl", "hsla", "hwb", "lab", "lch", "oklab", "oklch", "color"],
};

export default {
  extends: ["stylelint-config-standard"],
  rules: { ...colorRules, "color-hex-length": null },
  overrides: [
    {
      files: ["**/src/theme/tokens.css"],
      rules: { "color-no-hex": null, "color-named": null, "function-disallowed-list": null },
    },
  ],
};
