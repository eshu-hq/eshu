// eslint-console-guard.mjs — local ESLint plugin enforcing console page/admin
// side-effect and timer discipline (#12038).
//
// Bans new raw useEffect(), setTimeout(), requestAnimationFrame(), and
// requestIdleCallback() calls inside apps/console/src/pages/** and
// apps/console/src/admin/**, while honoring a shrink-only per-file baseline
// for pre-existing callsites so existing files cannot add new raw calls.

import { relative, sep } from "node:path";

export const BANNED_PAGE_EFFECT_PRIMITIVES = Object.freeze([
  "useEffect",
  "setTimeout",
  "requestAnimationFrame",
  "requestIdleCallback",
]);

const BANNED_SET = new Set(BANNED_PAGE_EFFECT_PRIMITIVES);

const DIAGNOSTIC_GUIDANCE = Object.freeze({
  useEffect:
    "Extract side effects into a sanctioned hook under apps/console/src/hooks/ or helper under apps/console/src/lib/",
  setTimeout:
    "Use a sanctioned timer/debounce hook under apps/console/src/hooks/ or helper under apps/console/src/lib/",
  requestAnimationFrame:
    "Use a sanctioned scheduling hook under apps/console/src/hooks/ or helper under apps/console/src/lib/",
  requestIdleCallback:
    "Use a sanctioned idle-scheduling hook under apps/console/src/hooks/ or helper under apps/console/src/lib/",
});

export function extractBannedPrimitive(callee) {
  if (!callee || typeof callee !== "object") {
    return null;
  }
  if (callee.type === "Identifier" && BANNED_SET.has(callee.name)) {
    return callee.name;
  }
  if (callee.type === "MemberExpression") {
    if (!callee.computed && callee.property?.type === "Identifier") {
      if (BANNED_SET.has(callee.property.name)) {
        return callee.property.name;
      }
    }
    if (
      callee.computed &&
      callee.property?.type === "Literal" &&
      typeof callee.property.value === "string" &&
      BANNED_SET.has(callee.property.value)
    ) {
      return callee.property.value;
    }
  }
  return null;
}

export function normalizeRepoRelativePath(rootDir, filename) {
  const rel = relative(rootDir, filename);
  return sep === "/" ? rel : rel.split(sep).join("/");
}

const noRawPageEffectsRule = {
  meta: {
    type: "problem",
    docs: {
      description:
        "Ban new raw useEffect, setTimeout, requestAnimationFrame, and requestIdleCallback calls in console pages/admin.",
    },
    schema: [
      {
        type: "object",
        properties: {
          rootDir: { type: "string" },
          baseline: {
            type: "object",
            additionalProperties: {
              type: "object",
              additionalProperties: { type: "integer", minimum: 0 },
            },
          },
        },
        additionalProperties: false,
      },
    ],
    messages: {
      bannedPrimitive:
        "Avoid raw {{primitive}}() in console pages/admin (found {{actual}}, baseline allows {{allowed}}). {{guidance}} (#12038).",
    },
  },
  create(context) {
    const opts = context.options[0] ?? {};
    const rootDir = opts.rootDir ?? context.cwd ?? process.cwd();
    const baseline = opts.baseline ?? {};
    const relPath = normalizeRepoRelativePath(rootDir, context.filename);
    const fileBaseline = baseline[relPath] ?? {};

    const callsByKind = Object.fromEntries(BANNED_PAGE_EFFECT_PRIMITIVES.map((name) => [name, []]));

    return {
      CallExpression(node) {
        const primitive = extractBannedPrimitive(node.callee);
        if (primitive !== null) {
          callsByKind[primitive].push(node);
        }
      },
      "Program:exit"() {
        for (const primitive of BANNED_PAGE_EFFECT_PRIMITIVES) {
          const calls = callsByKind[primitive];
          const allowed = Number(fileBaseline[primitive] ?? 0);
          if (calls.length <= allowed) {
            continue;
          }
          for (const node of calls.slice(allowed)) {
            context.report({
              node,
              messageId: "bannedPrimitive",
              data: {
                primitive,
                actual: String(calls.length),
                allowed: String(allowed),
                guidance: DIAGNOSTIC_GUIDANCE[primitive],
              },
            });
          }
        }
      },
    };
  },
};

export const consoleGuardPlugin = {
  rules: {
    "no-raw-page-effects": noRawPageEffectsRule,
  },
};
