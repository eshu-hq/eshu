// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
//
// Tier 2 TypeScript AST + directive trivia equivalence checker for
// scripts/lib/prepush_proof_gate.py. Reads a JSON payload file path via
// argv[2] (never stdin) and prints {"results": {<path>: bool}} to stdout.

import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";

const DIRECTIVE_RE =
  /eslint-disable|eslint-enable|@ts-|\/\/\/\s*<reference|\b(?:istanbul|c8|v8)\s+ignore\b/;

function scriptKindFor(ts, filePath) {
  const lower = filePath.toLowerCase();
  if (lower.endsWith(".tsx")) return ts.ScriptKind.TSX;
  if (lower.endsWith(".jsx")) return ts.ScriptKind.JSX;
  if (lower.endsWith(".ts")) return ts.ScriptKind.TS;
  return ts.ScriptKind.JS;
}

function parseSource(ts, filePath, text) {
  const opts = ts.JSDocParsingMode
    ? {
        languageVersion: ts.ScriptTarget.Latest,
        jsDocParsingMode: ts.JSDocParsingMode.ParseNone,
      }
    : ts.ScriptTarget.Latest;
  return ts.createSourceFile(filePath, text, opts, true, scriptKindFor(ts, filePath));
}

function normalizeJsxText(raw) {
  const lines = raw.replace(/\r\n/g, "\n").split("\n");
  if (lines.length === 1) return lines[0];
  const kept = [];
  for (let i = 0; i < lines.length; i += 1) {
    let line = lines[i];
    if (i > 0) line = line.replace(/^[ \t]+/, "");
    if (i < lines.length - 1) line = line.replace(/[ \t]+$/, "");
    if (line.length > 0) kept.push(line);
  }
  return kept.join(" ");
}

function unwrapParens(ts, node) {
  let cur = node;
  while (
    cur &&
    (cur.kind === ts.SyntaxKind.ParenthesizedExpression ||
      cur.kind === ts.SyntaxKind.ParenthesizedType)
  ) {
    cur = cur.expression ?? cur.type;
  }
  return cur;
}

function serializeJsxContainer(ts, node) {
  const openNode =
    node.kind === ts.SyntaxKind.JsxElement ? node.openingElement : node.openingFragment;
  const closeNode =
    node.kind === ts.SyntaxKind.JsxElement ? node.closingElement : node.closingFragment;
  const childrenOut = [];
  let pendingText = "";
  const flushText = () => {
    if (pendingText.length > 0) {
      childrenOut.push(["JsxText", pendingText]);
      pendingText = "";
    }
  };
  for (const ch of node.children) {
    if (ch.kind === ts.SyntaxKind.JsxText) {
      pendingText += normalizeJsxText(ch.text);
    } else if (ch.kind === ts.SyntaxKind.JsxExpression && !ch.dotDotDotToken) {
      if (!ch.expression) continue;
      if (ch.expression.kind === ts.SyntaxKind.StringLiteral && ch.expression.text === " ") {
        pendingText += " ";
        continue;
      }
      flushText();
      childrenOut.push(serializeNode(ts, ch));
    } else {
      flushText();
      childrenOut.push(serializeNode(ts, ch));
    }
  }
  flushText();
  return [
    ts.SyntaxKind[node.kind],
    {},
    [serializeNode(ts, openNode), childrenOut, serializeNode(ts, closeNode)],
  ];
}

function serializeNode(ts, rawNode) {
  const node = unwrapParens(ts, rawNode);
  if (!node) return null;
  if (node.kind === ts.SyntaxKind.JsxElement || node.kind === ts.SyntaxKind.JsxFragment) {
    return serializeJsxContainer(ts, node);
  }
  const props = {};
  if (node.kind === ts.SyntaxKind.VariableDeclarationList) {
    props.varFlags =
      node.flags &
      (ts.NodeFlags.Let | ts.NodeFlags.Const | ts.NodeFlags.Using | ts.NodeFlags.AwaitUsing);
  }
  if ("operator" in node && typeof node.operator === "number") props.op = node.operator;
  if ("token" in node && typeof node.token === "number") props.token = node.token;
  if ("keywordToken" in node && typeof node.keywordToken === "number") {
    props.keywordToken = node.keywordToken;
  }
  if ("phaseModifier" in node && node.phaseModifier !== undefined) {
    props.phaseModifier = node.phaseModifier;
  }
  if ("isTypeOnly" in node) props.isTypeOnly = Boolean(node.isTypeOnly);
  if ("isExportEquals" in node) props.isExportEquals = Boolean(node.isExportEquals);
  if ("isTypeOf" in node) props.isTypeOf = Boolean(node.isTypeOf);
  if (node.kind !== ts.SyntaxKind.SourceFile) {
    if ("text" in node && typeof node.text === "string") props.text = node.text;
    if ("rawText" in node && typeof node.rawText === "string") props.rawText = node.rawText;
  }
  if (node.kind === ts.SyntaxKind.ForStatement) {
    return [
      "ForStatement",
      props,
      [
        node.initializer ? serializeNode(ts, node.initializer) : null,
        node.condition ? serializeNode(ts, node.condition) : null,
        node.incrementor ? serializeNode(ts, node.incrementor) : null,
        serializeNode(ts, node.statement),
      ],
    ];
  }
  const kids = [];
  ts.forEachChild(node, (child) => {
    kids.push(serializeNode(ts, child));
  });
  return [ts.SyntaxKind[node.kind], props, kids];
}

function scanTriviaDirectives(trivia, out) {
  let i = 0;
  while (i < trivia.length) {
    if (trivia[i] === "/" && trivia[i + 1] === "/") {
      let end = trivia.indexOf("\n", i + 2);
      if (end === -1) end = trivia.length;
      const comment = trivia.slice(i, end).trim();
      if (DIRECTIVE_RE.test(comment)) out.push(comment);
      i = end;
    } else if (trivia[i] === "/" && trivia[i + 1] === "*") {
      const end = trivia.indexOf("*/", i + 2);
      const comment = trivia.slice(i, end === -1 ? trivia.length : end + 2).trim();
      if (DIRECTIVE_RE.test(comment)) out.push(comment);
      i = end === -1 ? trivia.length : end + 2;
    } else {
      i += 1;
    }
  }
}

function extractDirectives(ts, sf) {
  const dirs = [];
  function walk(node) {
    if (node.kind === ts.SyntaxKind.JsxText) return;
    const children = node.getChildren(sf);
    if (children.length === 0) {
      if (node.kind !== ts.SyntaxKind.SyntaxList) {
        const start = node.getStart(sf);
        if (start > node.pos) {
          scanTriviaDirectives(sf.text.slice(node.pos, start), dirs);
        }
      }
      return;
    }
    for (const child of children) {
      walk(child);
    }
  }
  walk(sf);
  return dirs;
}

function isPairEquivalent(ts, filePath, oldText, newText) {
  const sfOld = parseSource(ts, filePath, oldText);
  const sfNew = parseSource(ts, filePath, newText);
  if ((sfOld.parseDiagnostics?.length ?? 0) > 0 || (sfNew.parseDiagnostics?.length ?? 0) > 0) {
    return false;
  }
  if (JSON.stringify(serializeNode(ts, sfOld)) !== JSON.stringify(serializeNode(ts, sfNew))) {
    return false;
  }
  return (
    JSON.stringify(extractDirectives(ts, sfOld)) === JSON.stringify(extractDirectives(ts, sfNew))
  );
}

function main() {
  const payloadPath = process.argv[2];
  if (!payloadPath) {
    process.stderr.write("prepush_proof_gate_ts: missing payload path\n");
    process.exit(2);
  }
  const payload = JSON.parse(readFileSync(payloadPath, "utf8"));
  const req = createRequire(import.meta.url);
  const ts = req(join(payload.repo_dir, "node_modules", "typescript"));
  const results = {};
  for (const pair of payload.pairs ?? []) {
    try {
      results[pair.path] = isPairEquivalent(ts, pair.path, pair.old, pair.new);
    } catch {
      results[pair.path] = false;
    }
  }
  process.stdout.write(`${JSON.stringify({ results })}\n`);
}

main();
