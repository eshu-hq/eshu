import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

const consoleRoot = import.meta.dirname;

// The dev-server proxy forwards /eshu-api to the operator's API — the core
// or, after the console drain, a satellite exposing the same API surface.
// The target defaults to the documented local Compose API port and is
// overridable via ESHU_DEV_PROXY_TARGET so a gate (or an operator) can point
// the console at a stack bound to a non-default host port without editing
// this file.
const proxyTarget = process.env.ESHU_DEV_PROXY_TARGET?.trim() || "http://127.0.0.1:8080";

export default defineConfig({
  build: {
    outDir: "dist",
    // The authoritative size gate is scripts/console-bundle-budget.mjs
    // (npm run console:bundle-budget), which enforces per-chunk budgets after
    // the build. Vite's generic 500 kB warning would otherwise fire on the
    // intentionally eager main chunk and the lazy diagram libraries on every
    // build; align the warning limit with the documented main-chunk budget so
    // the build log stays signal, not noise. See
    // docs/internal/gates/console-bundle-budget.md.
    chunkSizeWarningLimit: 726,
    rollupOptions: {
      output: {
        // Split stable, cacheable vendor code out of the main entry chunk so
        // first-load weight stays low and these libraries are cached across
        // deploys. Heavy diagram/graph libraries (mermaid, cytoscape, wardley,
        // katex) are already lazy-loaded on demand, so they are intentionally
        // not listed here — Rollup keeps them in their own async chunks. The
        // bundle budget gate (scripts/console-bundle-budget.mjs) enforces the
        // documented size ceilings for these chunks.
        // Function form works in both Vite 7 (Rollup) and Vite 8 (Rolldown).
        // Keep react, react-router, and the react-dom base entry in react-vendor
        // while leaving react-dom/client and react-dom-client in the main entry
        // chunk so react-vendor stays within its 120 KiB budget.
        manualChunks(id) {
          if (
            /\/node_modules\/(?:react|react-router)\//.test(id) ||
            (/\/node_modules\/react-dom\//.test(id) && !/react-dom(?:-client|\/client)/.test(id))
          ) {
            return "react-vendor";
          }
          if (/\/node_modules\/d3(?:-[^/]+)?\//.test(id)) {
            return "d3";
          }
          if (/\/node_modules\/lucide-react\//.test(id)) {
            return "icons";
          }
          return undefined;
        }
      }
    }
  },
  plugins: [react()],
  root: consoleRoot,
  server: {
    proxy: {
      "/eshu-api": {
        rewrite: (path) => path.replace(/^\/eshu-api/, ""),
        target: proxyTarget
      }
    }
  },
  test: {
    environment: "jsdom",
    environmentOptions: {
      jsdom: {
        url: "http://localhost:5174/"
      }
    },
    include: ["src/**/*.test.{ts,tsx}", "e2e/**/*.test.ts", "vite.config.test.ts"],
    globals: true,
    setupFiles: "src/test/setup.ts",
    // Above Testing Library's 5s async budget (src/test/setup.ts) so a
    // missing element still fails with its own "Unable to find ..." error and
    // DOM dump instead of vitest's generic per-test timeout.
    testTimeout: 15_000
  }
});
