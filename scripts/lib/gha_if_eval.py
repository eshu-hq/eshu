#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""GitHub Actions job `if:` expression parser and evaluator.

Split from scripts/test-build-release-transitive-skip.py by responsibility to
keep both files under the 500-line tooling cap.

Evaluates job `if:` expressions with GitHub Actions' real
implicit-`success()` semantics: any `if:` expression without an explicit
status-check function (`success()`, `failure()`, `cancelled()`, `always()`)
is implicitly wrapped with `success()`, which returns false whenever ANY
transitive upstream job in `needs` was skipped.
"""

import json
import re

_TOKEN_RE = re.compile(
    r"\s*(?:('(?:[^']|'')*')|(==|!=|&&|\|\||!|\(|\)|,)|([A-Za-z_][A-Za-z0-9_.-]*))"
)


def normalize_needs(raw) -> list[str]:
    if raw is None:
        return []
    if isinstance(raw, str):
        return [raw]
    if isinstance(raw, list):
        return [str(x) for x in raw]
    raise AssertionError(f"unexpected needs shape: {raw!r}")


def strip_expr_wrapper(expr: str) -> str:
    s = expr.strip()
    if s.startswith("${{") and s.endswith("}}"):
        return s[3:-2].strip()
    return s


def has_status_function(expr: str) -> bool:
    return bool(re.search(r"\b(?:success|failure|cancelled|always)\s*\(", expr))


def tokenize(expr: str) -> list[tuple[str, str]]:
    tokens: list[tuple[str, str]] = []
    pos = 0
    while pos < len(expr):
        m = _TOKEN_RE.match(expr, pos)
        if not m:
            raise ValueError(f"unexpected token at {pos}: {expr[pos:pos+30]!r}")
        if m.group(1) is not None:
            tokens.append(("STR", m.group(1)[1:-1].replace("''", "'")))
        elif m.group(2) is not None:
            tokens.append(("OP", m.group(2)))
        else:
            tokens.append(("ID", m.group(3)))
        pos = m.end()
    return tokens


class _Parser:
    def __init__(self, tokens: list[tuple[str, str]], env: dict):
        self.tokens = tokens
        self.pos = 0
        self.env = env

    def peek(self):
        return self.tokens[self.pos] if self.pos < len(self.tokens) else None

    def take(self, kind=None, val=None):
        tok = self.peek()
        if tok is None or (kind and tok[0] != kind) or (val and tok[1] != val):
            raise ValueError(f"expected {(kind, val)}, got {tok}")
        self.pos += 1
        return tok

    def parse(self):
        val = self.parse_or()
        if self.peek() is not None:
            raise ValueError(f"trailing token: {self.peek()}")
        return val

    def parse_or(self):
        left = self.parse_and()
        while self.peek() == ("OP", "||"):
            self.take("OP", "||")
            right = self.parse_and()
            left = left if bool(left) else right
        return left

    def parse_and(self):
        left = self.parse_eq()
        while self.peek() == ("OP", "&&"):
            self.take("OP", "&&")
            right = self.parse_eq()
            left = right if bool(left) else left
        return left

    def parse_eq(self):
        left = self.parse_unary()
        while self.peek() in (("OP", "=="), ("OP", "!=")):
            _, op = self.take("OP")
            right = self.parse_unary()
            left = (left == right) if op == "==" else (left != right)
        return left

    def parse_unary(self):
        if self.peek() == ("OP", "!"):
            self.take("OP", "!")
            return not bool(self.parse_unary())
        return self.parse_primary()

    def parse_primary(self):
        tok = self.peek()
        if tok == ("OP", "("):
            self.take("OP", "(")
            val = self.parse_or()
            self.take("OP", ")")
            return val
        if tok and tok[0] == "STR":
            return self.take("STR")[1]
        if tok and tok[0] == "ID":
            ident = self.take("ID")[1]
            if self.peek() == ("OP", "("):
                self.take("OP", "(")
                args = []
                if self.peek() != ("OP", ")"):
                    args.append(self.parse_or())
                    while self.peek() == ("OP", ","):
                        self.take("OP", ",")
                        args.append(self.parse_or())
                self.take("OP", ")")
                return self.call(ident, args)
            if ident == "true":
                return True
            if ident == "false":
                return False
            if ident == "null":
                return None
            return self.lookup(ident)
        raise ValueError(f"unexpected primary: {tok}")

    def lookup(self, dotted: str):
        cur = self.env
        for part in dotted.split("."):
            if isinstance(cur, dict) and part in cur:
                cur = cur[part]
            else:
                return ""
        return cur

    def call(self, name: str, args: list):
        fn = name.lower()
        if fn == "cancelled":
            return bool(self.env["_cancelled"])
        if fn == "always":
            return True
        if fn == "success":
            return bool(self.env["_implicit_success"])
        if fn == "failure":
            return bool(self.env["_any_failed"])
        if fn == "startswith":
            return str(args[0]).startswith(str(args[1]))
        if fn == "fromjson":
            return json.loads(str(args[0]))
        if fn == "contains":
            hay, needle = args[0], args[1]
            if isinstance(hay, list):
                return needle in hay
            return str(needle).lower() in str(hay).lower()
        raise ValueError(f"unsupported function: {name}")


def eval_job_if(
    jobs: dict,
    job_name: str,
    github: dict,
    inputs: dict,
    prior_results: dict[str, str],
    outputs: dict[str, dict] | None = None,
    cancelled: bool = False,
) -> bool:
    """Evaluate a job's `if:` using GitHub Actions implicit-success semantics."""
    cfg = jobs[job_name]
    # Collect all transitive upstream ancestors in the needs graph.
    ancestors = set()
    stack = list(normalize_needs(cfg.get("needs")))
    while stack:
        cur = stack.pop()
        if cur in ancestors or cur not in jobs:
            continue
        ancestors.add(cur)
        stack.extend(normalize_needs(jobs[cur].get("needs")))

    ancestor_results = [prior_results[a] for a in ancestors]
    implicit_success = (not cancelled) and all(r == "success" for r in ancestor_results)
    any_failed = any(r == "failure" for r in ancestor_results)

    raw_if = cfg.get("if")
    if raw_if is None:
        return implicit_success
    expr = strip_expr_wrapper(str(raw_if))
    if not has_status_function(expr) and not implicit_success:
        return False

    needs_ctx = {}
    for dep in normalize_needs(cfg.get("needs")):
        needs_ctx[dep] = {
            "result": prior_results[dep],
            "outputs": (outputs or {}).get(dep, {}),
        }
    env = {
        "github": github,
        "inputs": inputs,
        "needs": needs_ctx,
        "_cancelled": cancelled,
        "_implicit_success": implicit_success,
        "_any_failed": any_failed,
    }
    return bool(_Parser(tokenize(expr), env).parse())
