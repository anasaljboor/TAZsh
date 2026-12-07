import svelte from "eslint-plugin-svelte";
import ts from "typescript-eslint";

export default ts.config(
  { ignores: ["dist/", "src/gen/", "test-results/", "playwright-report/"] },
  ...ts.configs.recommended,
  ...svelte.configs.recommended,
  { files: ["**/*.svelte"], languageOptions: { parserOptions: { parser: ts.parser } } },
);
