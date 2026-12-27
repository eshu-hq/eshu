// ESLint flat config for the Eshu TypeScript surfaces.
//
// Goals (per issue #3763):
//   * Catch unsafe / undisciplined TS before it lands.
//   * Keep formatting decisions out of ESLint — Prettier owns those.
//   * Extend the same rule set to the root marketing site (./src) and
//     the console package (./apps/console/src) without duplication.
//
// Audit command (local + CI): `npm run lint`.
// Acceptance contract: the `lint` job in `.github/workflows/frontend.yml`
// runs this configuration and fails on any reported violation.

import { readFileSync } from "node:fs";
import { join } from "node:path";

import js from "@eslint/js";
import tseslint from "typescript-eslint";
import reactPlugin from "eslint-plugin-react";
import reactHooksPlugin from "eslint-plugin-react-hooks";
import importPlugin from "eslint-plugin-import";
import prettierConfig from "eslint-config-prettier";
import globals from "globals";

import { consoleGuardPlugin } from "./scripts/lib/eslint-console-guard.mjs";

const consoleRatchetBaseline = JSON.parse(
  readFileSync(join(import.meta.dirname, "specs", "console-eslint-ratchet.v1.json"), "utf8"),
);

export default tseslint.config(
  {
    // Paths ESLint never touches. Build outputs, vendor, generated, and the
    // deliberate-violation fixture exercised by scripts/test-eslint-config.sh
    // (the fixture must remain reachable for that test but should never block
    // the regular `npm run lint` gate).
    ignores: [
      "**/node_modules/**",
      "**/dist/**",
      "site-dist/**",
      // docs/site/** is `mkdocs build`'s generated output: vendored,
      // minified mkdocs-material and lunr bundles that trip a great many
      // rules. It is gitignored (.gitignore:60) and absent from a fresh
      // checkout, so CI never sees it — this only matters for a local
      // `npm run lint` run after building the docs (#5800).
      "docs/site/**",
      "**/coverage/**",
      "**/*.d.ts",
      "**/*.d.mts",
      "**/*.d.cts",
      "apps/console/scripts/**",
      // apps/console/prototype is a frozen, hand-rolled React reference
      // implementation kept around for design comparison. It is plain
      // JS/JSX outside any tsconfig project, so type-aware rules cannot
      // load parser services against it. Leaving it untouched is the
      // whole point of the folder; lint only the shipped surface.
      "apps/console/prototype/**",
      // apps/console/e2e is its own sub-project with its own tsconfig and
      // typecheck gate (`npm run console:e2e:typecheck`). Adding it to the
      // type-aware ESLint pass would either require dragging that tsconfig
      // in as a parallel project (slow + brittle) or duplicating the rule
      // set; deferring it to its own typecheck keeps both gates honest.
      "apps/console/e2e/**",
      // tests/fixtures/ holds the parser test corpora — sample third-party
      // projects the Go ingesters exercise against. The code there is by
      // definition representative of every shape we want to parse, not
      // code we want to lint; its globals and patterns come from many
      // languages and runtimes, so the no-undef / no-console gates cannot
      // be made happy without lying about the test data.
      "tests/fixtures/**",
      // go/internal/replay/parserfixture/testdata/ and
      // go/internal/storage/localgraph/testdata/ are the same kind of parser
      // test corpora as tests/fixtures/ — sample source trees the Go replay
      // and localgraph parity suites exercise against (e.g. CommonJS
      // orderService.js and deliberate-negative sample.js strings). They are
      // parser INPUT, not code we ship or lint, so no-undef / no-unused-vars
      // cannot be satisfied without lying about the test data.
      "go/internal/replay/parserfixture/testdata/**",
      "go/internal/storage/localgraph/testdata/**",
      "examples/**",
      "tests/lint-fixture/**",
    ],
  },

  // Non-type-aware recommended rules applied to ALL JS/TS files (including
  // the eslint.config.js itself). These are safe to run without parser
  // services and catch the cheap-to-detect stuff (unused disable directives,
  // unreachable code, debugger statements, etc.) everywhere.
  js.configs.recommended,

  // Type-aware TypeScript rules applied ONLY to the shipped source trees
  // (./src and ./apps/console/src) — they require parser services, which
  // can only be created for files that live inside a tsconfig project.
  {
    files: ["src/**/*.ts", "src/**/*.tsx", "apps/console/src/**/*.ts", "apps/console/src/**/*.tsx"],
    extends: [...tseslint.configs.recommendedTypeChecked],
    languageOptions: {
      parserOptions: {
        projectService: true,
        tsconfigRootDir: import.meta.dirname,
      },
      globals: {
        ...globals.browser,
        ...globals.node,
      },
    },
    plugins: {
      react: reactPlugin,
      "react-hooks": reactHooksPlugin,
      import: importPlugin,
    },
    rules: {
      // Issue #3763 acceptance: no-console.
      //
      // console.log / console.info / console.debug are treated as a hard error
      // because they leak dev-time diagnostics into shipped bundles and have
      // no place in the runtime API path. console.warn and console.error are
      // explicitly allowed because the existing error-reporting code paths in
      // apps/console/src/api/*.ts use them in catch blocks; tightening that
      // surface belongs in a follow-up, not a first-pass gate.
      "no-console": ["error", { allow: ["warn", "error"] }],

      // Issue #5187: the native modal dialogs block the renderer main thread,
      // which freezes the tab under headless/CDP automation that does not
      // auto-dismiss them, and none of them can be styled, focus-managed, or
      // driven from a component test. Admin mutations use the in-app
      // useConfirm() hook instead.
      //
      // This rule is scope-aware, which is the point: a component that
      // destructures `confirm` from useConfirm() shadows the global, so the
      // local binding is fine while a genuine reference to the global is an
      // error — including in a second component in the same file that never
      // took the hook. The source scan in apps/console/src/noNativeConfirm.test.ts
      // covers what this cannot: the explicitly qualified globalThis.confirm
      // and window.confirm member expressions.
      "no-restricted-globals": [
        "error",
        { name: "confirm", message: "Use the in-app useConfirm() hook (#5187)." },
        { name: "alert", message: "Use an in-app notice; alert() blocks the renderer." },
        { name: "prompt", message: "Use an in-app form; prompt() blocks the renderer." },
      ],

      // Issue #3763 acceptance: no-unused-vars.
      // Underscore-prefixed bindings are intentional placeholders (callback
      // args, throwaway destructures) and stay allowed.
      "@typescript-eslint/no-unused-vars": [
        "error",
        {
          argsIgnorePattern: "^_",
          varsIgnorePattern: "^_",
          caughtErrorsIgnorePattern: "^_",
        },
      ],

      // Issue #3763 acceptance: import/order.
      // Groups run external-then-internal-then-parent/sibling/index with one
      // blank line between groups and ascending alphabetical order inside a
      // group. Strict-but-boring: catches both dropped blank lines and quietly
      // out-of-order imports that hide accidental import-cycle creep.
      "import/order": [
        "error",
        {
          groups: ["builtin", "external", "internal", ["parent", "sibling", "index"]],
          "newlines-between": "always",
          alphabetize: { order: "asc", caseInsensitive: true },
        },
      ],

      // Issue #12038: enforce layer boundaries across the console app and keep
      // the root marketing site (./src) isolated from apps/console/src.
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

      // Companion to import/order: type-only imports stay type-only so the
      // bundler can drop them at build time and reviewers can spot the
      // value/type distinction at a glance.
      "@typescript-eslint/consistent-type-imports": [
        "error",
        { prefer: "type-imports", fixStyle: "separate-type-imports" },
      ],

      // React 17+ JSX transform (set in tsconfig: "jsx": "react-jsx")
      // does not require importing React into scope. Disable the React 16-era
      // rules that would otherwise insist on it.
      "react/react-in-jsx-scope": "off",
      "react/jsx-uses-react": "off",

      // Hook rules — rules-of-hooks and exhaustive-deps are both hard errors
      // (#12038) so stale closures and missing hook dependencies fail CI.
      "react-hooks/rules-of-hooks": "error",
      "react-hooks/exhaustive-deps": "error",

      // Issue #12038: catch fire-and-forget promises and async callbacks passed
      // to void-returning attributes/handlers.
      "@typescript-eslint/no-floating-promises": "error",
      "@typescript-eslint/no-misused-promises": "error",
    },
    settings: {
      react: { version: "detect" },
      "import/resolver": {
        node: { extensions: [".ts", ".tsx", ".js", ".jsx"] },
        typescript: {
          project: [
            "./tsconfig.app.json",
            "./apps/console/tsconfig.app.json",
            "./apps/console/tsconfig.test.json",
            "./apps/console/tsconfig.node.json",
          ],
        },
      },
    },
  },

  // Issue #12038: ban new raw useEffect, setTimeout, requestAnimationFrame,
  // and requestIdleCallback calls in console pages and admin panels, with a
  // shrink-only per-file baseline for pre-existing callsites.
  {
    files: ["apps/console/src/pages/**/*.{ts,tsx}", "apps/console/src/admin/**/*.{ts,tsx}"],
    ignores: ["**/*.test.ts", "**/*.test.tsx"],
    plugins: {
      "console-guard": consoleGuardPlugin,
    },
    rules: {
      "console-guard/no-raw-page-effects": [
        "error",
        {
          rootDir: import.meta.dirname,
          baseline: consoleRatchetBaseline.pagesRawEffectTimer.files,
        },
      ],
    },
  },

  // Tests, fixtures, and config files intentionally relax a few rules so the
  // gate does not need to be exempted per-file. The deliberate-violation
  // fixture is ignored at the top of this file; this block only softens the
  // rules for legitimate test code (asserts, mocks, intentional throws).
  {
    files: [
      "**/*.test.ts",
      "**/*.test.tsx",
      "src/test/**",
      "apps/console/src/test/**",
      "**/*.config.ts",
      "**/*.config.js",
      "vite.config.ts",
      "apps/console/vite.config.ts",
    ],
    rules: {
      "@typescript-eslint/no-explicit-any": "off",
      "@typescript-eslint/no-non-null-assertion": "off",
      // Testing-library's getByPlaceholderText / getByLabelText return
      // HTMLElement by default; tests need `as HTMLInputElement` /
      // `as HTMLSelectElement` to access `.value`. The auto-fix would
      // strip those casts and break the tests even though the typecheck
      // stays green on the strict types — they are necessary at runtime
      // for the assertions. Disable in tests so the lint gate does not
      // require per-line eslint-disable comments on every input lookup.
      "@typescript-eslint/no-unnecessary-type-assertion": "off",
    },
  },

  // scripts/ is plain ESM Node tooling — process, console, Buffer, etc. are
  // all available as Node built-ins. Marketing-review scripts additionally
  // pass Playwright page.evaluate() callbacks that run inside a browser
  // context, so they need browser globals too. Add both to the language
  // options here so the type-aware rules do not flag the obvious tooling
  // calls. Test/configs/.mjs files (e.g. console-bundle-budget.mjs) live
  // here as well.
  {
    files: ["scripts/**/*.{js,mjs,cjs,ts,mts,cts}"],
    languageOptions: {
      globals: {
        ...globals.node,
        ...globals.browser,
      },
    },
  },

  // Vite config files run in Node (so URL, process, Buffer, etc. are
  // available as built-ins) but TypeScript treats them as plain scripts.
  // Add node globals so the type-aware rules do not flag them.
  {
    files: ["vite.config.ts", "apps/console/vite.config.ts"],
    languageOptions: {
      globals: {
        ...globals.node,
      },
    },
  },

  // Opinionated rules from typescript-eslint's recommendedTypeChecked that
  // conflict with the existing codebase shape but are NOT part of the O3
  // acceptance contract. Each one is intentionally disabled here with a
  // rationale so a future maintainer can re-enable it after the matching
  // audit-and-fix PR lands.
  {
    files: ["src/**/*.ts", "src/**/*.tsx", "apps/console/src/**/*.ts", "apps/console/src/**/*.tsx"],
    rules: {
      // require-await: the codebase has many async wrappers around
      // Promise-returning functions (e.g. HTTP helpers, fetch wrappers).
      // Dropping the `async` keyword is a behaviour change in some inferred
      // return-type cases; defer the cleanup to a follow-up that audits
      // each handler. Off here so the first lint pass does not turn a
      // clean refactor into a 466-file churn.
      "@typescript-eslint/require-await": "off",
      // unbound-method: vitest matchers (`expect(spy.method).toHaveBeenCalled()`)
      // and React refs routinely hand a method reference to another function.
      // The rule is correct in principle but produces hundreds of false
      // positives against the existing test suite; audit each callsite and
      // re-enable in a follow-up.
      "@typescript-eslint/unbound-method": "off",
    },
  },

  // Prettier must be the last entry so it can disable any stylistic rules
  // (e.g. indent, quotes, semi) that would otherwise fight Prettier's output.
  prettierConfig,
);
