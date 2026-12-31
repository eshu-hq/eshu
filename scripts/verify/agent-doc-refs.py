#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Fail an AGENTS.md or docs/internal/**/*.md that cites a missing path or Go test.

Agent rule and internal design docs rot quietly: a package moves, a test is
renamed, and the doc keeps sending agents to the old name. A sampled audit
found that 12% of the file paths cited in go/**/AGENTS.md resolved to nothing
and 36 of 742 cited Test names did not exist. This gate makes the citation a
checked fact instead of a sentence an agent has to trust.

It reads every tracked ``AGENTS.md`` and ``docs/internal/**/*.md``. Inside
inline code spans (fenced blocks are skipped) it checks two kinds of citation:

- path: a span shaped like a repo path (it contains ``/`` and ends in a known
  source extension, or starts with a top-level repo directory or ``.``/``..``;
  or it is a bare file name with a known extension). It resolves when it
  exists relative to the doc directory or any ancestor of it, or under
  ``go/``, ``go/internal/`` or ``go/cmd/``; a bare file name resolves when any
  tracked file has that name. A ``:NNN`` line suffix and a
  ``github.com/eshu-hq/eshu/`` import prefix are stripped first. Globs,
  placeholders (``<x>``, ``$X``), ``pkg.Symbol`` references, URLs, absolute
  and home paths, spans with spaces, bare or compound extensions (``.go``,
  ``.json.tmpl``), file-name spans that start with ``_`` (a suffix such as
  ``_test.go``; ``x_test.go`` is still checked) or with ``...`` (an elided
  name), package wildcards (``./...``), MCP method names (``tools/list``), and
  Go standard-library or toolchain paths (``go/ast``, ``cmd/go``) are not
  citations.
- test: a span that is exactly a Go test, benchmark, fuzz, or example name. It
  resolves when some tracked ``*_test.go`` declares ``func <Name>(``.

An optional burn-down ledger, ``specs/baselines/agent-doc-refs-baseline.tsv``, lists
findings that predate the gate. Root ``AGENTS.md`` has zero ledger tolerance
and may never appear in the ledger. A finding outside the ledger fails; a
ledger row that no longer reproduces fails as STALE. ``--write-baseline``
derives the ledger from the tree; never hand-edit it, and on a rebase
re-derive it. ``--base REF`` also fails when the ledger holds a row the ledger
at the merge-base of REF and HEAD does not, so a re-derived ledger cannot
absorb a new broken citation. When the gate adds a new scope not declared in
the merge-base ledger's ``# scopes:`` header, rows in that newly added scope
are accepted only if they already reproduced at the merge-base commit.

Usage:
  python3 scripts/verify/agent-doc-refs.py [--root DIR] [--write-baseline] [--base REF]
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
BASELINE_REL = "specs/baselines/agent-doc-refs-baseline.tsv"
ROOT_AGENTS = "AGENTS.md"
SCOPE_AGENTS = "agents-md"
SCOPE_DOCS_INTERNAL = "docs-internal"
CURRENT_SCOPES = frozenset({SCOPE_AGENTS, SCOPE_DOCS_INTERNAL})
SCOPES_PREFIX = "# scopes:"
# Spans shaped like paths that name something other than a repo file: MCP
# method names and Go toolchain commands.
NON_PATHS = {"tools/list", "tools/call", "resources/list", "resources/read",
             "prompts/list", "prompts/get", "cmd/go", "cmd/vet", "cmd/gofmt"}
# Standard-library packages under go/ that prose names as imports.
GO_STDLIB = {"ast", "build", "constant", "doc", "format", "importer", "parser",
             "printer", "scanner", "token", "types", "packages"}
GO_RELATIVE_TOPS = {"internal", "cmd", "pkg"}
SYMBOL_RE = re.compile(r"\.[A-Z]\w*$")


def file_scope(path: str) -> str | None:
    """Returns the gate scope tag for path, or None when path is out of scope."""
    if os.path.basename(path) == "AGENTS.md":
        return SCOPE_AGENTS
    if path.startswith("docs/internal/") and path.endswith(".md"):
        return SCOPE_DOCS_INTERNAL
    return None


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
        # A dotfile such as .eshu.yaml is a file; a bare or compound extension (.go, .json.tmpl) is not.
        if s.startswith(".") and (s.count(".") < 2 or s.rsplit(".", 1)[0] in SOURCE_EXT):
            return None
        return s if s.endswith(SOURCE_EXT) else None
    if SYMBOL_RE.search(s) and not s.endswith(SOURCE_EXT):
        return None
    head = s.split("/", 1)[0]
    if s.endswith(SOURCE_EXT) or head in tops or head in GO_RELATIVE_TOPS or head in (".", ".."):
        return s
    return None


def build_index(files: list[str]) -> tuple[set[str], set[str], dict[str, list[str]], set[str]]:
    """Builds (file set, directory set, basename index, top-level dirs) from a file list."""
    paths = set(files)
    dirs: set[str] = set()
    for f in files:
        d = os.path.dirname(f)
        while d and d not in dirs:
            dirs.add(d)
            d = os.path.dirname(d)
    names: dict[str, list[str]] = {}
    for f in files:
        names.setdefault(os.path.basename(f), []).append(f)
    for d in dirs:
        names.setdefault(os.path.basename(d), []).append(d)
    tops = {f.split("/", 1)[0] for f in files if "/" in f}
    return paths, dirs, names, tops


def index(root: str) -> tuple[list[str], set[str], set[str], dict[str, list[str]], set[str], set[str]]:
    """Returns (files, file set, directory set, basename index, top dirs, declared Go test names)."""
    files = tracked(root)
    paths, dirs, names, tops = build_index(files)
    tests: set[str] = set()
    for f in files:
        if f.endswith("_test.go"):
            try:
                with open(os.path.join(root, f), encoding="utf-8", errors="replace") as fh:
                    tests.update(FUNC_RE.findall(fh.read()))
            except OSError:
                continue
    return files, paths, dirs, names, tops, tests


def ancestors(d: str) -> list[str]:
    """Returns d and every ancestor directory of it, ending with the repo root."""
    out = [d]
    while d:
        d = os.path.dirname(d)
        out.append(d)
    return out


def resolves(q: str, base: str, paths: set[str], dirs: set[str], names: dict[str, list[str]]) -> bool:
    """Reports whether a cited path q, written in base/<doc>, names a tracked file or directory.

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


def scan_doc(
    path: str,
    text: str,
    tops: set[str],
    paths: set[str],
    dirs: set[str],
    names: dict[str, list[str]],
    tests: set[str],
) -> set[tuple[str, str, str]]:
    """Returns unresolved (doc_file, kind, token) citations found in one document."""
    base = os.path.dirname(path)
    out: set[tuple[str, str, str]] = set()
    for span in spans(text):
        if TEST_RE.match(span):
            if span not in tests and span not in ("Test", "Benchmark", "Fuzz", "Example"):
                out.add((path, "test", span))
            continue
        p = path_candidate(span, tops)
        if p is None:
            continue
        if not resolves(p.rstrip("/"), base, paths, dirs, names):
            out.add((path, "path", p))
    return out


def findings(root: str) -> list[tuple[str, str, str]]:
    """Returns (doc_file, kind, token) for every citation that does not resolve."""
    files, paths, dirs, names, tops, tests = index(root)
    out: set[tuple[str, str, str]] = set()
    for f in files:
        if file_scope(f) is None or not os.path.exists(os.path.join(root, f)):
            continue
        with open(os.path.join(root, f), encoding="utf-8", errors="replace") as fh:
            out.update(scan_doc(f, fh.read(), tops, paths, dirs, names, tests))
    return sorted(out)


def parse_baseline(text: str) -> tuple[set[tuple[str, str, str]], frozenset[str]]:
    """Parses ledger rows and declared scopes from baseline TSV text.

    Ledgers written before scope headers existed covered only AGENTS.md.
    """
    rows: set[tuple[str, str, str]] = set()
    scopes: frozenset[str] | None = None
    for line in text.splitlines():
        if line.startswith(SCOPES_PREFIX):
            raw = line[len(SCOPES_PREFIX):].strip()
            scopes = frozenset(s.strip() for s in raw.split(",") if s.strip())
            continue
        parts = line.split("\t")
        if line.strip() and not line.startswith("#") and len(parts) == 3:
            rows.add((parts[0], parts[1], parts[2]))
    return rows, (scopes if scopes is not None else frozenset({SCOPE_AGENTS}))


def read_baseline(path: str) -> tuple[set[tuple[str, str, str]], frozenset[str] | None]:
    """Returns (ledger rows, declared scopes) at path, or (empty set, None) when missing."""
    if not os.path.exists(path):
        return set(), None
    with open(path, encoding="utf-8") as fh:
        return parse_baseline(fh.read())


def baseline_at(root: str, ref: str) -> tuple[str, set[tuple[str, str, str]], frozenset[str]] | None:
    """Returns (fork_sha, rows, scopes) at the merge-base of ref and HEAD, or None if no ledger existed.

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
    rows, scopes = parse_baseline(p.stdout)
    return fork, rows, scopes


def fork_findings(root: str, fork: str, candidate_rows: list[tuple[str, str, str]]) -> set[tuple[str, str, str]]:
    """Computes unresolved citations at commit fork for candidate_rows' files."""
    raw = subprocess.run(["git", "-C", root, "ls-tree", "-r", "-z", "--name-only", fork],
                         check=True, capture_output=True).stdout
    ffiles = [f for f in raw.decode("utf-8", "replace").split("\0") if f]
    fpaths, fdirs, fnames, ftops = build_index(ffiles)
    ftests: set[str] = set()
    if any(kind == "test" for _, kind, _ in candidate_rows):
        gp = subprocess.run(
            ["git", "-C", root, "grep", "-h", "-E", r"^func (Test|Benchmark|Fuzz|Example)[A-Za-z0-9_]*\(",
             fork, "--", "*_test.go"],
            capture_output=True,
            text=True,
        )
        if gp.returncode not in (0, 1):
            raise subprocess.CalledProcessError(gp.returncode, gp.args, gp.stdout, gp.stderr)
        ftests.update(FUNC_RE.findall(gp.stdout))
    out: set[tuple[str, str, str]] = set()
    for f in sorted({r[0] for r in candidate_rows}):
        if f not in fpaths:
            continue
        body = subprocess.run(["git", "-C", root, "show", f"{fork}:{f}"],
                              check=True, capture_output=True).stdout.decode("utf-8", "replace")
        out.update(scan_doc(f, body, ftops, fpaths, fdirs, fnames, ftests))
    return out


def main() -> int:
    """Runs the gate and returns its exit code."""
    ap = argparse.ArgumentParser(description="Fail an AGENTS.md or docs/internal doc that cites a missing path or Go test.")
    ap.add_argument("--root", default=os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..")))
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
        root_found = [r for r in found if r[0] == ROOT_AGENTS]
        if root_found:
            for f, _, tok in root_found:
                print(f"verify-agent-doc-refs: {f} cannot be baselined: fix broken citation `{tok}` directly.")
            return 1
        os.makedirs(os.path.dirname(bpath), exist_ok=True)
        with open(bpath, "w", encoding="utf-8") as fh:
            fh.write("# doc_file\tkind\ttoken -- derived by scripts/verify/agent-doc-refs.py --write-baseline; never hand-edit\n")
            fh.write(f"{SCOPES_PREFIX} {','.join(sorted(CURRENT_SCOPES))}\n")
            fh.writelines("\t".join(r) + "\n" for r in found)
        print(f"verify-agent-doc-refs: wrote {len(found)} rows to {BASELINE_REL}")
        return 0
    base, local_scopes = read_baseline(bpath)
    scope_mismatch = local_scopes is not None and local_scopes != CURRENT_SCOPES
    if scope_mismatch:
        want = ",".join(sorted(CURRENT_SCOPES))
        got = ",".join(sorted(local_scopes)) if local_scopes else "(none)"
        print(f"verify-agent-doc-refs: {BASELINE_REL} declares scopes `{got}` instead of `{want}`; "
              f"re-derive {BASELINE_REL} with --write-baseline.")
    forbidden = sorted(r for r in base if r[0] == ROOT_AGENTS)
    for f, _, tok in forbidden:
        print(f"verify-agent-doc-refs: {f} cannot be baselined: remove `{tok}` from {BASELINE_REL} and fix {f}.")
    grew: list[tuple[str, str, str]] = []
    if args.base:
        try:
            ref_info = baseline_at(args.root, args.base)
        except subprocess.CalledProcessError as exc:
            print(f"verify-agent-doc-refs: cannot read base ref {args.base}: {exc}", file=sys.stderr)
            return 2
        if ref_info is not None:
            fork, ref_rows, ref_scopes = ref_info
            added = sorted(base - ref_rows)
            added_scopes = CURRENT_SCOPES - ref_scopes
            new_scope_rows = [r for r in added if file_scope(r[0]) in added_scopes]
            grew = [r for r in added if file_scope(r[0]) not in added_scopes]
            if new_scope_rows:
                try:
                    preexisting = fork_findings(args.root, fork, new_scope_rows)
                except subprocess.CalledProcessError as exc:
                    print(f"verify-agent-doc-refs: cannot inspect merge-base {fork}: {exc}", file=sys.stderr)
                    return 2
                grew.extend(r for r in new_scope_rows if r not in preexisting)
                grew.sort()
    for f, kind, tok in grew:
        print(f"verify-agent-doc-refs: the ledger grew against {args.base}: {f} cites `{tok}`, which does not resolve. "
              "Fix the citation; the ledger only shrinks against the merge-base.")
    effective_base = {r for r in base if r[0] != ROOT_AGENTS}
    new = [r for r in found if r not in effective_base]
    stale = sorted(effective_base - set(found))
    for f, kind, tok in new:
        what = "a Go test that no tracked *_test.go declares" if kind == "test" else "a path that does not exist"
        print(f"verify-agent-doc-refs: {f} cites `{tok}`, {what}. Fix the citation or delete the line.")
    for f, kind, tok in stale:
        print(f"verify-agent-doc-refs: STALE ledger row {f}\t{kind}\t{tok} no longer reproduces; re-derive {BASELINE_REL} with --write-baseline.")
    if new or stale or grew or forbidden or scope_mismatch:
        print(f"verify-agent-doc-refs: FAIL ({len(new)} new, {len(stale)} stale, {len(grew)} grew, {len(forbidden)} forbidden, {len(base)} in the ledger)")
        return 1
    print(f"verify-agent-doc-refs: ok ({len(base)} ledger rows)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
