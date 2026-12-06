// Test-only ESLint config used by scripts/test-eslint-config.sh.
//
// This file lives inside tests/lint-fixture so it sits next to the fixture
// files and can resolve the @eslint/js, typescript-eslint, and related
// packages from the project's node_modules tree (ESM resolution starts
// from the config file's directory).
//
// The main eslint.config.js at the repo root ignores everything under
// tests/lint-fixture/**, so this file is NEVER scanned by `npm run lint`.
// scripts/test-eslint-config.sh invokes eslint explicitly with
// `--config tests/lint-fixture/eslint.test.config.mjs` to drive seeded
// RED/GREEN cases for every enforced rule (#3763, #12038).

import js from "@eslint/js";
import importPlugin from "eslint-plugin-import";
import reactHooksPlugin from "eslint-plugin-react-hooks";
import tseslint from "typescript-eslint";

import { consoleGuardPlugin } from "../../scripts/lib/eslint-console-guard.mjs";

export default tseslint.config(
  { ignores: ["**/node_modules/**"] },
  js.configs.recommended,
  ...tseslint.configs.recommendedTypeChecked,
  {
    files: ["**/*.ts", "**/*.tsx"],
    plugins: {
      import: importPlugin,
      "react-hooks": reactHooksPlugin,
    },
    languageOptions: {
      parserOptions: {
        project: ["./tsconfig.test.json"],
        tsconfigRootDir: import.meta.dirname,
      },
    },
    settings: {
      "import/resolver": {
        node: { extensions: [".ts", ".tsx", ".js", ".jsx"] },
        typescript: {
          project: ["./tsconfig.test.json"],
        },
      },
    },
    rules: {
      "no-console": ["error", { allow: ["warn", "error"] }],
      "@typescript-eslint/no-unused-vars": [
        "error",
        { argsIgnorePattern: "^_", varsIgnorePattern: "^_", caughtErrorsIgnorePattern: "^_" },
      ],
      "@typescript-eslint/consistent-type-imports": [
        "error",
        { prefer: "type-imports", fixStyle: "separate-type-imports" },
      ],
      "import/order": [
        "error",
        {
          groups: ["builtin", "external", "internal", ["parent", "sibling", "index"]],
          "newlines-between": "always",
          alphabetize: { order: "asc", caseInsensitive: true },
        },
      ],
      "import/no-restricted-paths": [
        "error",
        {
          basePath: import.meta.dirname,
          zones: [
            {
              target: "./apps/console/src/api",
              from: "./apps/console/src/components",
              message:
                "apps/console/src/api/ is the transport/data layer and must not import UI components from apps/console/src/components/ (#12038).",
            },
            {
              target: "./apps/console/src/api",
              from: "./apps/console/src/pages",
              message:
                "apps/console/src/api/ is the transport/data layer and must not import page modules from apps/console/src/pages/ (#12038).",
            },
            {
              target: "./apps/console/src/components",
              from: "./apps/console/src/pages",
              message:
                "apps/console/src/components/ holds shared UI primitives and must not import page modules from apps/console/src/pages/ (#12038).",
            },
            {
              target: "./apps/console/src",
              from: "./src",
              message:
                "apps/console/src/ must not import from the root marketing site (./src) (#12038).",
            },
            {
              target: "./src",
              from: "./apps/console/src",
              message:
                "The root marketing site (./src) must not import from the console app (./apps/console/src) (#12038).",
            },
          ],
        },
      ],
      "react-hooks/rules-of-hooks": "error",
      "react-hooks/exhaustive-deps": "error",
      "@typescript-eslint/no-floating-promises": "error",
      "@typescript-eslint/no-misused-promises": "error",
    },
  },
  {
    files: ["**/apps/console/src/pages/**/*.{ts,tsx}", "**/apps/console/src/admin/**/*.{ts,tsx}"],
    ignores: ["**/*.test.ts", "**/*.test.tsx"],
    plugins: {
      "console-guard": consoleGuardPlugin,
    },
    rules: {
      "console-guard/no-raw-page-effects": [
        "error",
        {
          rootDir: import.meta.dirname,
          baseline: {
            "apps/console/src/pages/baselined-ok.tsx": { useEffect: 1 },
            "apps/console/src/pages/baselined-exceeded.tsx": { useEffect: 1 },
          },
        },
      ],
    },
  },
);
