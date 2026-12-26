# Console Bundle Budget

The console (`apps/console`) is a single-page operator UI built with Vite. To
keep first-load weight visible and prevent silent regressions, the build has a
documented per-chunk **bundle budget** that is checked after every build.

## How it works

1. `npm run console:build` builds the console into the generated apps/console/dist directory.
2. The same `console:build` script then runs `npm run console:bundle-budget`,
   which executes `scripts/console-bundle-budget.mjs`, reads the emitted
   JavaScript chunks under apps/console/dist/assets, classifies each chunk to
   a stable budget key, and fails (exit code `1`) if any chunk exceeds its
   documented threshold.
3. After the budget gate passes, `console:build` runs
   `npm run console:bundle-report`, which reads the same emitted assets and
   prints a markdown composition table in local and CI logs.

The gate also guards against a broken or restructured build that ships no usable
JavaScript: if no main entry chunk is present (empty `assets` dir, CSS-only
output, or a Rollup naming change so no `index-*.js` is emitted), it fails with
exit code `2` and an actionable message rather than silently reporting "0 chunks
within budget". Exit codes: `0` pass, `1` a chunk exceeded its budget, `2` the
build is broken or `dist/assets` is unreadable.

Run the required build path locally or in CI:

```bash
npm run console:build
```

Sizes are **raw, un-gzipped minified bytes** — the same number Vite prints in
its build summary — so the budget output and the Vite log line up.

## Composition report

Run the report after a successful console build:

```bash
npm run console:bundle-report
```

The report prints a stable markdown table with these columns:

| Column | Meaning |
| ------ | ------- |
| `chunk` | Emitted Vite asset filename, including the content hash. |
| `dependency` | Stable owner label for the chunk, such as `app/main`, `react/react-dom/react-router`, `d3`, `lucide-react`, or `app/async` when no package owner is known. |
| `KB` | Raw minified size in kibibytes, matching the budget gate's size basis. |
| `first-load?` | `yes` for the main entry and eager vendor chunks; `no` for route, diagram, and other async chunks. |

The command exits non-zero if the built apps/console/dist/assets directory is missing or if no
main `index-*.js` entry chunk is present, so CI does not publish a report for a
broken or CSS-only build.

## Chunk strategy

Heavy code is kept off the critical first-load path:

- **Diagram / graph libraries** (`mermaid`, `cytoscape`, `wardley`, `katex`, and `elk`) are
  lazy-loaded on demand. Mermaid is imported dynamically
  (`apps/console/src/components/ask/mermaid.ts`), so it and its transitive
  dependencies (cytoscape, wardley, katex, and the per-diagram chunks) only
  download when a user actually renders a diagram artifact. Mermaid 12 loads
  its ELK layout engine only when a diagram is rendered with ELK layout; the
  console renderer explicitly defaults to Dagre, so ordinary flowcharts and
  the other supported diagram types do not request ELK.
- **d3** (force simulation, scales, shapes) is used only by the workspace and
  service-relationship views. The `/workspace/:entityKind/:entityId` route is
  code-split with `React.lazy` + `Suspense` in `apps/console/src/App.tsx`, and
  d3 is given its own `manualChunk`, so d3 downloads with that route instead of
  in the main entry chunk. The Suspense fallback preserves the existing
  "Loading workspace" state.
- **Vendor code** (`react`, `react-dom`, `react-router`) is split into a
  `react-vendor` chunk and `lucide-react` into an `icons` chunk via
  `manualChunks` for stable, cache-friendly downloads.

The **main entry chunk** intentionally remains the largest first-load chunk: it
holds the app shell, the router, and the eagerly imported page set (~40 routed
pages of business logic). Most pages are reachable directly from the primary
nav, so eager loading keeps navigation instant. The heavy *dependencies* listed
above have been split out; what remains is application code.

## Budgets

Budgets live in `BUDGETS` and `DEFAULT_ASYNC_BUDGET_BYTES` in
`scripts/console-bundle-budget.mjs`. Each threshold has deliberate headroom over
the current measured size so ordinary churn does not trip the gate but a large
regression does. The ELK allowance is an aggregate cap, so duplicate ELK chunks
cannot each consume the full exception.

| Budget key     | Threshold | What it covers                                              |
| -------------- | --------- | ----------------------------------------------------------- |
| `main`         | 726 KiB   | Main entry chunk: app shell, router, eagerly loaded pages   |
| `react-vendor` | 120 KiB   | `react`, `react-dom`, `react-router`                    |
| `d3`           | 200 KiB   | d3 (lazy, loaded with the workspace route)                  |
| `icons`        | 80 KiB    | `lucide-react` icon set                                     |
| `mermaid`      | 900 KiB   | Mermaid core (lazy diagram chunk)                           |
| `cytoscape`    | 700 KiB   | Cytoscape (lazy, pulled in by Mermaid)                      |
| `wardley`      | 900 KiB   | Wardley map diagram (lazy)                                  |
| `katex`        | 400 KiB   | KaTeX math rendering (lazy, pulled in by Mermaid)           |
| `elk`          | 1,500 KiB | ELK layout engine (lazy, aggregate across ELK chunks)       |
| _(default)_    | 700 KiB   | Any other async chunk (e.g. an individual lazy diagram)     |

Vite's generic 500 kB chunk-size warning is raised to `726` (the main-chunk
budget) in `apps/console/vite.config.ts` so the build log is not noisy about the
intentionally eager main chunk and the lazy diagram libraries. The bundle budget
script is the authoritative gate, not the Vite warning. The ELK allowance is
limited to hashed `elk-*.js` assets; other async chunks still use the 700 KiB
default.

## Changing a threshold

When a chunk legitimately needs to grow:

1. Reduce it first if you can (lazy-load or split the offending code).
2. If the growth is justified, raise the threshold in
   `scripts/console-bundle-budget.mjs`, update the table above in the same PR,
   and explain why in the PR description.

Never raise a threshold just to make a red gate green without understanding why
the chunk grew.
