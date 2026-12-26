// verify-eslint-ratchet.mjs — shrink-only ratchet verifier for console ESLint
// suppressions and pre-existing raw page/admin side-effect calls (#12038).
//
// Why this runs alongside ESLint:
//   1. A top-of-file `/* eslint-disable */` silences ESLint rules inside that
//      file, so the eslint-disable ratchet MUST parse comments outside ESLint's
//      suppression machinery.
//   2. Checking raw page/admin useEffect/timer calls via the TypeScript AST
//      here closes the loophole where someone adds `eslint-disable` around a
//      banned call.
//
// Usage:
//   node scripts/verify-eslint-ratchet.mjs [--root DIR] [--baseline FILE]
//     [--check-shrink-against PREV_BASELINE] [--write-baseline]

import { existsSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { dirname, extname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import tseslint from "typescript-eslint";

import {
  BANNED_PAGE_EFFECT_PRIMITIVES,
  extractBannedPrimitive,
  normalizeRepoRelativePath,
} from "./lib/eslint-console-guard.mjs";

const SCRIPT_DIR = dirname(fileURLToPath(import.meta.url));
const DEFAULT_ROOT = resolve(SCRIPT_DIR, "..");
const SOURCE_EXTENSIONS = new Set([".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"]);
const ESLINT_DISABLE_RE = /^\s*eslint-disable(?:-next-line|-line)?(?:\s|$)/;
const ESLINT_INLINE_CONFIG_RE = /^\s*eslint(?:-env)?(?:\s|$)/;

function parseArgs(argv) {
  const args = {
    root: DEFAULT_ROOT,
    baseline: null,
    checkShrinkAgainst: null,
    writeBaseline: false,
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--root") {
      args.root = resolve(argv[++i]);
    } else if (arg === "--baseline") {
      args.baseline = resolve(argv[++i]);
    } else if (arg === "--check-shrink-against") {
      args.checkShrinkAgainst = resolve(argv[++i]);
    } else if (arg === "--write-baseline") {
      args.writeBaseline = true;
    } else {
      throw new Error(`unknown argument: ${arg}`);
    }
  }
  if (args.baseline === null) {
    args.baseline = join(args.root, "specs", "console-eslint-ratchet.v1.json");
  }
  return args;
}

function walkSourceFiles(dir, out = []) {
  if (!existsSync(dir)) {
    return out;
  }
  for (const entry of readdirSync(dir)) {
    if (entry === "node_modules" || entry === "dist") {
      continue;
    }
    const full = join(dir, entry);
    const st = statSync(full);
    if (st.isDirectory()) {
      walkSourceFiles(full, out);
    } else if (SOURCE_EXTENSIONS.has(extname(entry))) {
      out.push(full);
    }
  }
  return out;
}

function isConsolePageOrAdminSource(relPath) {
  if (/\.test\.(ts|tsx|js|jsx|mjs|cjs)$/.test(relPath)) {
    return false;
  }
  return (
    relPath.startsWith("apps/console/src/pages/") || relPath.startsWith("apps/console/src/admin/")
  );
}

function visitAst(node, onCall) {
  if (!node || typeof node !== "object") {
    return;
  }
  if (node.type === "CallExpression") {
    onCall(node);
  }
  for (const key of Object.keys(node)) {
    if (
      key === "parent" ||
      key === "tokens" ||
      key === "comments" ||
      key === "loc" ||
      key === "range"
    ) {
      continue;
    }
    const value = node[key];
    if (Array.isArray(value)) {
      for (const item of value) {
        if (item && typeof item.type === "string") {
          visitAst(item, onCall);
        }
      }
    } else if (value && typeof value.type === "string") {
      visitAst(value, onCall);
    }
  }
}

function scanTree(rootDir) {
  const dirs = [join(rootDir, "src"), join(rootDir, "apps", "console", "src")];
  const files = dirs.flatMap((dir) => walkSourceFiles(dir)).sort();

  const eslintDisableFiles = {};
  let eslintDisableTotal = 0;

  const pageEffectFiles = {};
  const pageEffectTotals = Object.fromEntries(
    BANNED_PAGE_EFFECT_PRIMITIVES.map((primitive) => [primitive, 0]),
  );

  for (const absPath of files) {
    const relPath = normalizeRepoRelativePath(rootDir, absPath);
    const code = readFileSync(absPath, "utf8");
    const ext = extname(absPath);
    const { ast } = tseslint.parser.parseForESLint(code, {
      filePath: absPath,
      jsx: ext === ".tsx" || ext === ".jsx",
      comment: true,
      loc: false,
      range: false,
    });

    let disableCount = 0;
    for (const comment of ast.comments ?? []) {
      if (
        ESLINT_DISABLE_RE.test(comment.value) ||
        (comment.type === "Block" && ESLINT_INLINE_CONFIG_RE.test(comment.value))
      ) {
        disableCount += 1;
      }
    }
    if (disableCount > 0) {
      eslintDisableFiles[relPath] = disableCount;
      eslintDisableTotal += disableCount;
    }

    if (isConsolePageOrAdminSource(relPath)) {
      const counts = {};
      visitAst(ast, (callNode) => {
        const primitive = extractBannedPrimitive(callNode.callee);
        if (primitive !== null) {
          counts[primitive] = (counts[primitive] ?? 0) + 1;
          pageEffectTotals[primitive] += 1;
        }
      });
      if (Object.keys(counts).length > 0) {
        const sortedCounts = Object.fromEntries(
          BANNED_PAGE_EFFECT_PRIMITIVES.filter((k) => counts[k] > 0).map((k) => [k, counts[k]]),
        );
        pageEffectFiles[relPath] = sortedCounts;
      }
    }
  }

  return {
    eslintDisable: {
      maxTotal: eslintDisableTotal,
      files: Object.fromEntries(
        Object.keys(eslintDisableFiles)
          .sort()
          .map((k) => [k, eslintDisableFiles[k]]),
      ),
    },
    pagesRawEffectTimer: {
      maxTotals: pageEffectTotals,
      files: Object.fromEntries(
        Object.keys(pageEffectFiles)
          .sort()
          .map((k) => [k, pageEffectFiles[k]]),
      ),
    },
  };
}

function validateBaselineShape(baseline, errors) {
  if (!baseline || typeof baseline !== "object" || baseline.version !== "v1") {
    errors.push("baseline must be a JSON object with version: 'v1'");
    return;
  }

  const ed = baseline.eslintDisable;
  if (!ed || typeof ed.maxTotal !== "number" || !Number.isInteger(ed.maxTotal) || ed.maxTotal < 0) {
    errors.push("baseline.eslintDisable.maxTotal must be a non-negative integer");
  } else {
    let sum = 0;
    for (const [file, count] of Object.entries(ed.files ?? {})) {
      if (!Number.isInteger(count) || count < 0) {
        errors.push(`baseline.eslintDisable.files[${file}] must be a non-negative integer`);
      } else {
        sum += count;
      }
    }
    if (sum > ed.maxTotal) {
      errors.push(`baseline.eslintDisable per-file sum (${sum}) exceeds maxTotal (${ed.maxTotal})`);
    }
  }

  const pr = baseline.pagesRawEffectTimer;
  if (!pr || typeof pr.maxTotals !== "object") {
    errors.push("baseline.pagesRawEffectTimer.maxTotals must be an object");
  } else {
    const sums = Object.fromEntries(BANNED_PAGE_EFFECT_PRIMITIVES.map((k) => [k, 0]));
    for (const [file, entry] of Object.entries(pr.files ?? {})) {
      for (const [primitive, count] of Object.entries(entry ?? {})) {
        if (!BANNED_PAGE_EFFECT_PRIMITIVES.includes(primitive)) {
          errors.push(
            `baseline.pagesRawEffectTimer.files[${file}] has unknown primitive ${primitive}`,
          );
        } else if (!Number.isInteger(count) || count < 0) {
          errors.push(
            `baseline.pagesRawEffectTimer.files[${file}].${primitive} must be a non-negative integer`,
          );
        } else {
          sums[primitive] += count;
        }
      }
    }
    for (const primitive of BANNED_PAGE_EFFECT_PRIMITIVES) {
      const cap = pr.maxTotals[primitive];
      if (!Number.isInteger(cap) || cap < 0) {
        errors.push(
          `baseline.pagesRawEffectTimer.maxTotals.${primitive} must be a non-negative integer`,
        );
      } else if (sums[primitive] > cap) {
        errors.push(
          `baseline.pagesRawEffectTimer per-file sum for ${primitive} (${sums[primitive]}) exceeds maxTotals (${cap})`,
        );
      }
    }
  }
}

function checkShrinkOnly(prev, curr, errors) {
  if (curr.eslintDisable.maxTotal > prev.eslintDisable.maxTotal) {
    errors.push(
      `eslint-disable maxTotal grew from ${prev.eslintDisable.maxTotal} to ${curr.eslintDisable.maxTotal} (ratchet is shrink-only)`,
    );
  }
  for (const [file, count] of Object.entries(curr.eslintDisable.files ?? {})) {
    const prevCount = prev.eslintDisable.files?.[file] ?? 0;
    if (count > prevCount) {
      errors.push(
        `eslint-disable baseline for ${file} grew from ${prevCount} to ${count} (ratchet is shrink-only)`,
      );
    }
  }
  for (const primitive of BANNED_PAGE_EFFECT_PRIMITIVES) {
    const prevCap = prev.pagesRawEffectTimer.maxTotals?.[primitive] ?? 0;
    const currCap = curr.pagesRawEffectTimer.maxTotals?.[primitive] ?? 0;
    if (currCap > prevCap) {
      errors.push(
        `pagesRawEffectTimer maxTotals.${primitive} grew from ${prevCap} to ${currCap} (ratchet is shrink-only)`,
      );
    }
  }
  for (const [file, entry] of Object.entries(curr.pagesRawEffectTimer.files ?? {})) {
    const prevEntry = prev.pagesRawEffectTimer.files?.[file] ?? {};
    for (const [primitive, count] of Object.entries(entry ?? {})) {
      const prevCount = prevEntry[primitive] ?? 0;
      if (count > prevCount) {
        errors.push(
          `pagesRawEffectTimer baseline for ${file} (${primitive}) grew from ${prevCount} to ${count} (ratchet is shrink-only)`,
        );
      }
    }
  }
}

function main() {
  const args = parseArgs(process.argv.slice(2));
  const actual = scanTree(args.root);

  if (args.writeBaseline) {
    const payload = {
      version: "v1",
      description:
        "Shrink-only ESLint ratchet baseline for console pages/admin raw side-effect primitives and eslint-disable comments (#12038). Counts may only decrease.",
      ...actual,
    };
    writeFileSync(args.baseline, `${JSON.stringify(payload, null, 2)}\n`, "utf8");
    console.warn(`verify-eslint-ratchet: wrote baseline to ${args.baseline}`);
    return;
  }

  if (!existsSync(args.baseline)) {
    console.error(`verify-eslint-ratchet: missing baseline file at ${args.baseline}`);
    process.exit(1);
  }

  const baseline = JSON.parse(readFileSync(args.baseline, "utf8"));
  const errors = [];
  validateBaselineShape(baseline, errors);

  if (args.checkShrinkAgainst !== null) {
    const prev = JSON.parse(readFileSync(args.checkShrinkAgainst, "utf8"));
    checkShrinkOnly(prev, baseline, errors);
  }

  if (errors.length === 0) {
    if (actual.eslintDisable.maxTotal > baseline.eslintDisable.maxTotal) {
      errors.push(
        `eslint-disable total (${actual.eslintDisable.maxTotal}) exceeds baseline cap (${baseline.eslintDisable.maxTotal}); fix the underlying rule violation instead of adding eslint-disable (#12038)`,
      );
    }
    for (const [file, count] of Object.entries(actual.eslintDisable.files)) {
      const allowed = baseline.eslintDisable.files[file] ?? 0;
      if (count > allowed) {
        errors.push(
          `${file}: found ${count} eslint-disable comment(s), baseline allows ${allowed}; fix the rule violation instead of suppressing it (#12038)`,
        );
      }
    }

    for (const primitive of BANNED_PAGE_EFFECT_PRIMITIVES) {
      const total = actual.pagesRawEffectTimer.maxTotals[primitive];
      const cap = baseline.pagesRawEffectTimer.maxTotals[primitive] ?? 0;
      if (total > cap) {
        errors.push(
          `console pages/admin raw ${primitive}() total (${total}) exceeds baseline cap (${cap}); extract to apps/console/src/hooks/ or apps/console/src/lib/ (#12038)`,
        );
      }
    }
    for (const [file, entry] of Object.entries(actual.pagesRawEffectTimer.files)) {
      const allowedEntry = baseline.pagesRawEffectTimer.files[file] ?? {};
      for (const [primitive, count] of Object.entries(entry)) {
        const allowed = allowedEntry[primitive] ?? 0;
        if (count > allowed) {
          errors.push(
            `${file}: found ${count} raw ${primitive}() call(s), baseline allows ${allowed}; extract to apps/console/src/hooks/ or apps/console/src/lib/ (#12038)`,
          );
        }
      }
    }
  }

  if (errors.length > 0) {
    console.error("verify-eslint-ratchet: FAILED:");
    for (const err of errors) {
      console.error(`  - ${err}`);
    }
    process.exit(1);
  }

  console.warn(
    `verify-eslint-ratchet: ok (eslint-disable=${actual.eslintDisable.maxTotal}/${baseline.eslintDisable.maxTotal}, ` +
      `useEffect=${actual.pagesRawEffectTimer.maxTotals.useEffect}/${baseline.pagesRawEffectTimer.maxTotals.useEffect}, ` +
      `setTimeout=${actual.pagesRawEffectTimer.maxTotals.setTimeout}/${baseline.pagesRawEffectTimer.maxTotals.setTimeout}, ` +
      `rAF=${actual.pagesRawEffectTimer.maxTotals.requestAnimationFrame}/${baseline.pagesRawEffectTimer.maxTotals.requestAnimationFrame}, ` +
      `rIC=${actual.pagesRawEffectTimer.maxTotals.requestIdleCallback}/${baseline.pagesRawEffectTimer.maxTotals.requestIdleCallback})`,
  );
}

main();
