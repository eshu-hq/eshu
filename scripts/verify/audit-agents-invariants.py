#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Audit the invariants of the scoped AGENTS.md files removed for #12036.

The corpus is the go/ and sdk/ AGENTS.md files at the commit before they were
deleted. Rows are derived from it on every run; the only hand-authored inputs
are the annotation and exception files under specs/agents-invariant-audit/.
Needs full git
history and, unless --graph is given, a Go toolchain.

Modes:
  --check   (default) validate the committed ledger and compare it with a
            regeneration at this head
  --write   regenerate the ledger
  --summary print row counts by kind and disposition
  --todo    print the import blocks and clusters that have no disposition

Exit codes: 0 clean, 1 findings, 2 the audit could not run.
"""

from __future__ import annotations

import argparse
import collections
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "lib"))

from agents_audit import corpus, exceptions, graph, ledger, shared, validate  # noqa: E402


def main() -> int:
    """Runs one audit mode and returns its exit code."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    mode = parser.add_mutually_exclusive_group()
    for name in ("check", "write", "summary", "todo"):
        mode.add_argument(f"--{name}", dest="mode", action="store_const", const=name)
    parser.add_argument("--root", default=os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))))
    parser.add_argument("--rev", default=corpus.REVISION)
    parser.add_argument("--corpus-size", type=int, default=corpus.CORPUS_SIZE)
    parser.add_argument("--graph", help="fixture graph JSON instead of go list (tests)")
    parser.add_argument("--shared-tier", help="fixture shared tier JSON instead of the built-in one (tests)")
    parser.add_argument("--no-assertions", action="store_true", help="omit the assertion rows (tests)")
    args = parser.parse_args()
    try:
        return run(args)
    except (OSError, RuntimeError, ValueError) as error:
        print(f"audit-agents-invariants: {error}", file=sys.stderr)
        return 2


def run(args: argparse.Namespace) -> int:
    """Builds the rows and applies the selected mode."""
    root = os.path.abspath(args.root)
    blocks = corpus.load(root, args.rev, args.corpus_size)
    head = graph.load_json(root, args.graph) if args.graph else graph.load_go(root)
    rules = graph.depguard_rules(root)
    notes = ledger.read_notes([os.path.join(root, p) for p in ledger.IMPORT_NOTES
                               if os.path.exists(os.path.join(root, p))])
    grants, problems = exceptions.read(root)
    matched: set[tuple[str, str, str, str]] = set()
    imports = ledger.import_rows(blocks, notes, head, rules, tuple(grants), matched)
    problems += exceptions.check(root, grants, matched, head, args.rev)
    tier = shared.load(args.shared_tier) if args.shared_tier else (shared.REDUCER, shared.MEMBERS)
    problems += shared.check(root, args.rev, head, *tier)
    cluster_notes = ledger.read_notes([os.path.join(root, ledger.CLUSTER_NOTES)])
    rows = imports + ledger.cluster_rows(blocks, cluster_notes, imports)
    if not args.no_assertions:
        rows += ledger.assertion_rows()
    path = os.path.join(root, ledger.LEDGER)
    if args.mode == "write":
        with open(path, "w", encoding="utf-8", newline="") as handle:
            handle.write(ledger.render(rows))
        print(f"wrote {len(rows)} rows to {ledger.LEDGER}")
        for problem in problems:
            print(problem)
        return 1 if problems else 0
    if args.mode == "summary":
        summarize(blocks, rows)
        return 0
    if args.mode == "todo":
        return todo(blocks, rows)
    with open(path, "rb") as handle:
        raw = handle.read()
    committed, errors = ledger.parse(raw.decode("utf-8", "replace"))
    errors += problems + validate.validate(root, committed, blocks, rules)
    rendered = ledger.render(rows)
    current, _ = ledger.parse(rendered)
    errors += validate.diff(committed, current)
    # The row diff above is a multiset of parsed rows, so a CR, a comment
    # line, or a new order passes it while the Go reader sees other rows.
    errors += validate.byte_diff(raw, rendered.encode("utf-8"))
    # A regeneration can be invalid where the committed ledger is not: a new
    # violation, or a row whose annotation was removed.
    errors += [e for e in validate.validate(root, current, blocks, rules) if e not in errors]
    for line in errors[:60]:
        print(line)
    print(f"audit-agents-invariants: {len(committed)} rows, {len(errors)} finding(s)")
    return 1 if errors else 0


def summarize(blocks: list[corpus.Block], rows: list[ledger.Row]) -> None:
    """Prints the counts the pull request body reports."""
    print(f"files {len({b.path for b in blocks})} blocks {len(blocks)}")
    for kind in ("import", "cluster", "member", "assertion"):
        subset = [r for r in rows if r.kind == kind]
        print(f"{kind}: {len(subset)} rows, {len({r.id for r in subset})} distinct ids, "
              f"{len({(r.file, r.line) for r in subset})} blocks")
        counts = collections.Counter(
            r.disposition if r.disposition.startswith(("gate:", "gotest:", "depguard:", "describes-gate:"))
            else r.disposition.split(":")[0] for r in subset)
        for value, count in sorted(counts.items()):
            print(f"  {value or '(none)'}\t{count}")


def todo(blocks: list[corpus.Block], rows: list[ledger.Row]) -> int:
    """Prints undisposed rows grouped by id with their full text."""
    texts = {(b.path, str(b.line)): b.text for b in blocks}
    pending: dict[tuple[str, str], list[ledger.Row]] = {}
    for row in rows:
        if not row.disposition:
            pending.setdefault((row.kind, row.id), []).append(row)
    for (kind, key), group in sorted(pending.items(), key=lambda kv: kv[1][0].file):
        first = group[0]
        count = first.subject if kind == "cluster" else f"x{len(group)}"
        print(f"{kind} {key} {count} {os.path.dirname(first.file)[3:]} | {texts[(first.file, first.line)]}")
    print(f"{len(pending)} undisposed ids")
    return 0


if __name__ == "__main__":
    sys.exit(main())
