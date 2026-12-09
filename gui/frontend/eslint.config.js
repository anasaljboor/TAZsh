import svelte from "eslint-plugin-svelte";
import ts from "typescript-eslint";

// Spec 008, Part 6: text from app/ is only ever text, nothing is embedded, nothing is evaluated.
const html = "Render app/ text as text (Svelte interpolation, textContent): spec 008 part 6.";
const embed = "No embedded content (iframe, frame, object, embed): spec 008 part 6.";

export default ts.config(
  { ignores: ["dist/", "src/gen/", "test-results/", "playwright-report/"] },
  ...ts.configs.recommended,
  ...svelte.configs.recommended,
  { files: ["**/*.svelte"], languageOptions: { parserOptions: { parser: ts.parser } } },
  {
    files: ["src/**"],
    rules: {
      "svelte/no-at-html-tags": "error",
      "no-eval": "error",
      "no-implied-eval": "error",
      "no-new-func": "error",
      "no-console": "error", // nothing is logged: a log could carry a secret
      "no-restricted-syntax": [
        "error",
        { selector: "MemberExpression[property.name=/^(innerHTML|outerHTML)$/]", message: html },
        { selector: "CallExpression[callee.property.name=/^(insertAdjacentHTML|createContextualFragment|parseFromString)$/]", message: html },
        { selector: "MemberExpression[object.name='document'][property.name=/^(write|writeln)$/]", message: html },
        { selector: "CallExpression[callee.property.name='createElement'][arguments.0.value=/^(iframe|frame|object|embed|script)$/i]", message: embed },
        { selector: "SvelteElement[name.name=/^(iframe|frame|frameset|object|embed)$/i]", message: embed },
      ],
    },
  },
);
