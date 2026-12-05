#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Fail an AGENTS.md that cites a repo path or Go test that does not exist.

Agent rule files rot quietly: a package moves, a test is renamed, and the
scoped AGENTS.md keeps sending agents to the old name. A sampled audit found
that 12% of the file paths cited in go/**/AGENTS.md resolved to nothing and
36 of 742 cited Test names did not exist. This gate makes the citation a
checked fact instead of a sentence an agent has to trust.

It reads every tracked ``AGENTS.md``. Inside inline code spans (fenced blocks
are skipped) it checks two kinds of citation:

- path: a span shaped like a repo path (it contains ``/`` and ends in a known
  source extension, or starts with a top-level repo directory or ``.``/``..``;
  or it is a bare file name with a known extension). It resolves when it
  exists relative to the AGENTS.md directory or any ancestor of it, or under
  ``go/``, ``go/internal/`` or ``go/cmd/``; a bare file name resolves when any tracked
  file has that name. A
  ``:NNN`` line suffix and a ``github.com/eshu-hq/eshu/`` import prefix are
  stripped first. Globs, placeholders (``<x>``, ``$X``), ``pkg.Symbol``
  references, URLs, absolute and home paths, spans with spaces, file-name
  spans that start with ``_`` (a suffix such as ``_test.go``; ``x_test.go`` is
  still checked) or with ``...`` (an elided name), package wildcards (``./...``), MCP method names
  (``tools/list``), and Go standard-library or toolchain paths (``go/ast``,
  ``cmd/go``) are not citations.
- test: a span that is exactly a Go test, benchmark, fuzz, or example name. It
  resolves when some tracked ``*_test.go`` declares ``func <Name>(``.

An optional burn-down ledger, ``specs/agent-doc-refs-baseline.tsv``, lists
findings that predate the gate. A finding outside it fails; a ledger row that
no longer reproduces fails as STALE. ``--write-baseline`` derives the ledger
from the tree; never hand-edit it, and on a rebase re-derive it. ``--base REF``
also fails when the ledger holds a row the ledger at the merge-base of REF
and HEAD does not, so a
re-derived ledger cannot absorb a new broken citation.

Usage:
  python3 scripts/verify-agent-doc-refs.py [--root DIR] [--write-baseline] [--base REF]
Exit codes: 0 clean, 1 findings, 2 the repo could not be read.
"""

from __future__ import annotations

import argparse
import os
import re
import subprocess
import sys

SOURCE_EXT = (".go", ".md", ".sh", ".py", ".yaml", ".yml", ".sql", ".json", ".tsv", ".awk", ".cypher", ".tmpl")
PATH_RE = re.compile(r"^(\.{1,2}/)*[A-Za-z0-9_.@+-][A-Za-z0-9_.@+-]*(/[A-Za-z0-9_.@+-]+)*/?$")
TEST_RE = re.compile(r"^(Test|Benchmark|Fuzz|Example)([A-Z0-9_]\w*)?$")
FUNC_RE = re.compile(r"^func ((?:Test|Benchmark|Fuzz|Example)\w*)\(", re.M)
SPAN_RE = re.compile(r"(?<!`)`([^`\n]+)`(?!`)")
LINE_SUFFIX_RE = re.compile(r":\d+(-\d+)?$")
IMPORT_PREFIX = "github.com/eshu-hq/eshu/"
BASELINE_REL = "specs/agent-doc-refs-baseline.tsv"
# Spans shaped like paths that name something other than a repo file: MCP
# method names and Go toolchain commands.
NON_PATHS = {"tools/list", "tools/call", "resources/list", "resources/read",
             "prompts/list", "prompts/get", "cmd/go", "cmd/vet", "cmd/gofmt"}
# Standard-library packages under go/ that prose names as imports.
GO_STDLIB = {"ast", "build", "constant", "doc", "format", "importer", "parser",
             "printer", "scanner", "token", "types", "packages"}
GO_RELATIVE_TOPS = {"internal", "cmd", "pkg"}
SYMBOL_RE = re.compile(r"\.[A-Z]\w*$")


def tracked(root: str) -> list[str]:
    """Returns the tracked and staged file list of the repo at root."""
    out = subprocess.run(["git", "ls-files", "-z", "--cached"], cwd=root, capture_output=True, check=True)
    return [f for f in out.stdout.decode("utf-8", "replace").split("\0") if f]


def spans(text: str) -> set[str]:
    """Returns the inline code spans of a Markdown text, outside fenced blocks."""
    keep, fenced = [], False
    for line in text.splitlines():
        if line.lstrip().startswith(("```", "~~~")):
            fenced = not fenced
            continue
        if not fenced:
            keep.append(line)
    return {s.strip() for s in SPAN_RE.findall("\n".join(keep))}


def path_candidate(span: str, tops: set[str]) -> str | None:
    """Returns the repo path a span cites, or None when the span is not a path."""
    s = span
    if s.startswith(IMPORT_PREFIX):
        s = s[len(IMPORT_PREFIX):]
    s = LINE_SUFFIX_RE.sub("", s)
    if not PATH_RE.match(s) or s.startswith(("_", "...")) or s.endswith("..."):
        return None
    if s.rstrip("/") in NON_PATHS or s.split("/")[:2] in (["go", x] for x in GO_STDLIB):
        return None
    if "/" not in s:
        # A dotfile such as .eshu.yaml is a file; a bare extension such as .go is not.
        if s.startswith(".") and s.count(".") < 2:
            return None
        return s if s.endswith(SOURCE_EXT) else None
    if SYMBOL_RE.search(s) and not s.endswith(SOURCE_EXT):
        return None
    head = s.split("/", 1)[0]
    if s.endswith(SOURCE_EXT) or head in tops or head in GO_RELATIVE_TOPS or head in (".", ".."):
        return s
    return None


def index(root: str) -> tuple[list[str], set[str], set[str], set[str]]:
    """Returns (files, file set, directory set, declared Go test names)."""
    files = tracked(root)
    paths = set(files)
    dirs: set[str] = set()
    for f in files:
        d = os.path.dirname(f)
        while d and d not in dirs:
            dirs.add(d)
            d = os.path.dirname(d)
    tests: set[str] = set()
    for f in files:
        if f.endswith("_test.go"):
            try:
                with open(os.path.join(root, f), encoding="utf-8", errors="replace") as fh:
                    tests.update(FUNC_RE.findall(fh.read()))
            except OSError:
                continue
    return files, paths, dirs, tests


def ancestors(d: str) -> list[str]:
    """Returns d and every ancestor directory of it, ending with the repo root."""
    out = [d]
    while d:
        d = os.path.dirname(d)
        out.append(d)
    return out


def resolves(q: str, base: str, paths: set[str], dirs: set[str], names: dict[str, list[str]]) -> bool:
    """Reports whether a cited path q, written in base/AGENTS.md, names a tracked file or directory.

    A path resolves relative to base or any ancestor of it, or under go/ or
    go/internal/ or go/cmd/. Prose also names files relative to a directory it
    mentions nearby, so a bare name resolves when any tracked file has that
    name, and a multi-segment path resolves when a tracked file or directory
    path ends with it.
    """
    roots = ancestors(base) + ["go", "go/internal", "go/cmd"]
    if any(os.path.normpath(os.path.join(r, q)) in paths or os.path.normpath(os.path.join(r, q)) in dirs for r in roots):
        return True
    if "/" not in q:
        return bool(names.get(q))
    qn = os.path.normpath(q)
    if qn.startswith(".."):
        return False
    tail = "/" + qn
    return any(c.endswith(tail) for c in names.get(os.path.basename(qn), []))


def findings(root: str) -> list[tuple[str, str, str]]:
    """Returns (agents_file, kind, token) for every citation that does not resolve."""
    files, paths, dirs, tests = index(root)
    names: dict[str, list[str]] = {}
    for f in files:
        names.setdefault(os.path.basename(f), []).append(f)
    for d in dirs:
        names.setdefault(os.path.basename(d), []).append(d)
    tops = {f.split("/", 1)[0] for f in files if "/" in f}
    out: set[tuple[str, str, str]] = set()
    for f in files:
        if os.path.basename(f) != "AGENTS.md" or not os.path.exists(os.path.join(root, f)):
            continue
        base = os.path.dirname(f)
        with open(os.path.join(root, f), encoding="utf-8", errors="replace") as fh:
            cited = spans(fh.read())
        for span in cited:
            if TEST_RE.match(span):
                if span not in tests and span not in ("Test", "Benchmark", "Fuzz", "Example"):
                    out.add((f, "test", span))
                continue
            p = path_candidate(span, tops)
            if p is None:
                continue
            if not resolves(p.rstrip("/"), base, paths, dirs, names):
                out.add((f, "path", p))
    return sorted(out)


def read_baseline(path: str) -> set[tuple[str, str, str]]:
    """Returns the ledger rows at path, or an empty set when it does not exist."""
    rows: set[tuple[str, str, str]] = set()
    if not os.path.exists(path):
        return rows
    with open(path, encoding="utf-8") as fh:
        for line in fh:
            parts = line.rstrip("\n").split("\t")
            if line.strip() and not line.startswith("#") and len(parts) == 3:
                rows.add((parts[0], parts[1], parts[2]))
    return rows


def baseline_at(root: str, ref: str) -> set[tuple[str, str, str]] | None:
    """Returns the ledger rows where HEAD forked from ref, or None when no ledger exists there.

    The comparison point is the merge-base, so rows that ref removed after the
    fork do not count as growth on a branch that has not rebased.

    Raises subprocess.CalledProcessError when ref does not name a commit or
    shares no history with HEAD.
    """
    subprocess.run(["git", "-C", root, "rev-parse", "--verify", "--quiet", ref + "^{commit}"],
                   check=True, capture_output=True)
    fork = subprocess.run(["git", "-C", root, "merge-base", ref, "HEAD"], check=True,
                          capture_output=True, text=True).stdout.strip()
    p = subprocess.run(["git", "-C", root, "show", f"{fork}:{BASELINE_REL}"], capture_output=True, text=True)
    if p.returncode != 0:
        return None
    rows: set[tuple[str, str, str]] = set()
    for line in p.stdout.splitlines():
        parts = line.split("\t")
        if line.strip() and not line.startswith("#") and len(parts) == 3:
            rows.add((parts[0], parts[1], parts[2]))
    return rows


def main() -> int:
    """Runs the gate and returns its exit code."""
    ap = argparse.ArgumentParser(description="Fail an AGENTS.md that cites a missing path or Go test.")
    ap.add_argument("--root", default=os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))
    ap.add_argument("--write-baseline", action="store_true", help="derive the burn-down ledger from the tree")
    ap.add_argument("--base", help="fail when the ledger holds a row the ledger at this git ref does not")
    args = ap.parse_args()
    try:
        found = findings(args.root)
    except (subprocess.CalledProcessError, OSError) as exc:
        print(f"verify-agent-doc-refs: cannot read the repo at {args.root}: {exc}", file=sys.stderr)
        return 2
    bpath = os.path.join(args.root, BASELINE_REL)
    if args.write_baseline:
        os.makedirs(os.path.dirname(bpath), exist_ok=True)
        with open(bpath, "w", encoding="utf-8") as fh:
            fh.write("# agents_file\tkind\ttoken -- derived by scripts/verify-agent-doc-refs.py --write-baseline; never hand-edit\n")
            fh.writelines("\t".join(r) + "\n" for r in found)
        print(f"verify-agent-doc-refs: wrote {len(found)} rows to {BASELINE_REL}")
        return 0
    base = read_baseline(bpath)
    grew: list[tuple[str, str, str]] = []
    if args.base:
        try:
            ref_rows = baseline_at(args.root, args.base)
        except subprocess.CalledProcessError as exc:
            print(f"verify-agent-doc-refs: cannot read base ref {args.base}: {exc}", file=sys.stderr)
            return 2
        if ref_rows is not None:
            grew = sorted(base - ref_rows)
    for f, kind, tok in grew:
        print(f"verify-agent-doc-refs: the ledger grew against {args.base}: {f} cites `{tok}`, which does not resolve. "
              "Fix the citation; the ledger only shrinks against the merge-base.")
    new = [r for r in found if r not in base]
    stale = sorted(base - set(found))
    for f, kind, tok in new:
        what = "a Go test that no tracked *_test.go declares" if kind == "test" else "a path that does not exist"
        print(f"verify-agent-doc-refs: {f} cites `{tok}`, {what}. Fix the citation or delete the line.")
    for f, kind, tok in stale:
        print(f"verify-agent-doc-refs: STALE ledger row {f}\t{kind}\t{tok} no longer reproduces; re-derive {BASELINE_REL} with --write-baseline.")
    if new or stale or grew:
        print(f"verify-agent-doc-refs: FAIL ({len(new)} new, {len(stale)} stale, {len(grew)} grew, {len(base)} in the ledger)")
        return 1
    print(f"verify-agent-doc-refs: ok ({len(base)} ledger rows)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
