# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Builds the ledger rows from the corpus, the annotations, and the graph."""

from __future__ import annotations

import collections
from typing import NamedTuple

from . import classify, corpus
from . import graph as graphlib

DIRECTORY = "specs/agents-invariant-audit"
LEDGER = f"{DIRECTORY}/ledger.tsv"
IMPORT_NOTES = tuple(f"{DIRECTORY}/imports-{part}.tsv" for part in (1, 2, 3))
CLUSTER_NOTES = f"{DIRECTORY}/clusters.tsv"
# The registry gate that runs the Go checks added by this audit. Clusters it
# enforces also list their member files, which those checks read.
GATE_ID = "agents-invariants"
# Keeps the ledger under the repository's 1024 KiB limit for added files.
EXCERPT = 120
HEADER = ("# kind\tid\tfile\tline\tsubject\ttarget\tproduction\ttest\tdisposition\tdetail\texcerpt\n"
          "# derived by scripts/audit-agents-invariants.py --write; never hand-edit\n")

# The three assertions #12066 removed; each read a deleted file itself.
ASSERTIONS = (
    ("go/internal/cli/hookpreflight/AGENTS.md",
     "go/internal/cli/hookpreflight/doc_lockstep_behavior_test.go",
     "DefaultBudget pin; the value stays pinned in code and the contract doc"),
    ("go/internal/cli/hookpreflight/AGENTS.md",
     "go/internal/cli/hookpreflight/doc_lockstep_literal_test.go",
     "schema literal pin; README.md and doc.go stay pinned"),
    ("go/internal/reducer/AGENTS.md",
     "go/internal/reducer/rationale_evidence_documentation_test.go",
     "rationale-edge pin; README.md and doc.go stay pinned"),
)


class Row(NamedTuple):
    """One ledger line."""

    kind: str
    id: str
    file: str
    line: str
    subject: str
    target: str
    production: str
    test: str
    disposition: str
    detail: str
    excerpt: str

    def render(self) -> str:
        """Returns the row as a TSV line."""
        return "\t".join(v.replace("\t", " ") for v in self)


def excerpt(text: str) -> str:
    """Returns the leading part of a block text."""
    return text if len(text) <= EXCERPT else text[:EXCERPT].rstrip() + "..."


def read_notes(paths: list[str]) -> dict[str, tuple[str, str]]:
    """Returns id to (second, third column) of the annotation files.

    Raises:
        ValueError: an id appears twice or a line lacks a second column.
    """
    notes: dict[str, tuple[str, str]] = {}
    for path in paths:
        with open(path, encoding="utf-8") as handle:
            for number, line in enumerate(handle, 1):
                line = line.rstrip("\n")
                if not line or line.startswith("#"):
                    continue
                cols = line.split("\t")
                if len(cols) < 2 or cols[0] in notes:
                    raise ValueError(f"{path}:{number}: duplicate or short annotation")
                notes[cols[0]] = (cols[1], cols[2] if len(cols) > 2 else "")
    return notes


def import_rows(blocks: list[corpus.Block], notes: dict[str, tuple[str, str]], graph: graphlib.Graph,
                rules: dict) -> list[Row]:
    """Returns one row per (import block, banned pair).

    Raises:
        ValueError: an annotation is malformed or names no corpus block.
    """
    rows: list[Row] = []
    used: set[str] = set()
    cache: dict[tuple[str, str, tuple[str, ...]], classify.Pair] = {}
    for block in blocks:
        if not corpus.is_import_block(block.text):
            continue
        key = corpus.block_id(block.text)
        head = ("import", key, block.path, str(block.line))
        text = excerpt(block.text)
        kind, value = notes.get(key, ("", ""))
        used.add(key)
        if kind == "ban":
            try:
                pairs = classify.parse(value, block.directory)
            except ValueError as error:
                raise ValueError(f"{key} ({block.path}): {error}") from error
            for pair_key in pairs:
                if pair_key not in cache:
                    cache[pair_key] = classify.evaluate(*pair_key, graph, rules)
                rows.append(Row(*head, *cache[pair_key], text))
            continue
        if kind == "depguard":
            rows.append(Row(*head, block.directory, *_cited_rule(key, value, graph, rules), text))
            continue
        if kind == "not-a-ban":
            outcome = ("not-a-ban", value)
        elif kind == "none":
            outcome = ("no-enumerable-target", value)
        elif kind:
            raise ValueError(f"{key}: unknown annotation {kind!r}")
        elif not corpus.has_prohibition(block.text):
            outcome = ("no-prohibition-word", "")
        else:
            outcome = ("", "")
        rows.append(Row(*head, block.directory, "-", "-", "-", *outcome, text))
    stale = sorted(set(notes) - used)
    if stale:
        raise ValueError(f"annotations name no import block: {' '.join(stale[:5])}")
    return rows


def _cited_rule(key: str, value: str, graph: graphlib.Graph, rules: dict) -> tuple[str, ...]:
    """Returns the row columns of a ban a depguard rule scopes by file.

    Raises:
        ValueError: the rule is unknown or does not deny the target.
    """
    name, _, target = value.partition(" ")
    if name not in rules:
        raise ValueError(f"{key}: unknown depguard rule {name!r}")
    wanted = graph.import_path(target)
    if not any(wanted.startswith(denied) for denied in rules[name]["deny"]):
        raise ValueError(f"{key}: depguard rule {name} does not deny {target!r}")
    return (target, "-", "-", f"depguard:{name}", "file-scoped ban; the rule lists the exempt files")


def cluster_rows(blocks: list[corpus.Block], notes: dict[str, tuple[str, str]],
                 imports: list[Row]) -> list[Row]:
    """Returns the cluster rows and the member rows of audit-gate clusters.

    The third annotation column of an audit-gate cluster may hold a phrase of
    the rule. Blocks holding it are members too, because the masked key misses
    wording variants (a parenthetical, or a directory name inside prose).

    Raises:
        ValueError: an annotation names no cluster that takes one, or its
            phrase is not part of the cluster's rule.
    """
    by_place: dict[tuple[str, str], set[str]] = collections.defaultdict(set)
    for row in imports:
        by_place[(row.file, row.line)].add(row.disposition)
    rows: list[Row] = []
    used: set[str] = set()
    for mask_key, members in corpus.clusters(blocks).items():
        key = corpus.block_id(mask_key)
        files = len({m.path for m in members})
        first = members[0]
        text = excerpt(first.text)

        def row(disposition: str, detail: str) -> Row:
            return Row("cluster", key, first.path, str(first.line), f"{files} files", "-", "-", "-",
                       disposition, detail, text)

        if any(corpus.is_import_block(m.text) for m in members):
            counts = collections.Counter(
                d for m in members for d in by_place.get((m.path, str(m.line)), ()))
            rows.extend(row(d, f"import-shaped: {n} blocks, see import rows")
                        for d, n in sorted(counts.items()))
            continue
        if key not in notes and all(corpus.is_nav(m) for m in members):
            rows.append(row("nav", ""))
            continue
        used.add(key)
        disposition, detail = notes.get(key, ("", ""))
        rows.append(row(disposition, detail))
        if disposition == f"gate:{GATE_ID}":
            if detail and detail not in first.text:
                raise ValueError(f"{key}: phrase {detail!r} is not part of the rule")
            listed = {(m.path, m.line): m for m in members}
            if detail:
                listed.update({(b.path, b.line): b for b in blocks if detail in b.text})
            rows.extend(Row("member", key, m.path, str(m.line), m.directory, "-", "-", "-",
                            disposition, "", "-") for m in listed.values())
    stale = sorted(set(notes) - used)
    if stale:
        raise ValueError(f"annotations name no annotatable cluster: {' '.join(stale[:5])}")
    return rows


def assertion_rows() -> list[Row]:
    """Returns the rows of the three removed test assertions."""
    return [Row("assertion", corpus.block_id(test + note), doc, "-", test, "-", "-", "-", "vacated", note,
                "removed assertion that read a deleted AGENTS.md") for doc, test, note in ASSERTIONS]


def render(rows: list[Row]) -> str:
    """Returns the ledger text, sorted for byte-identical reruns."""
    ordered = sorted(rows, key=lambda r: (r.kind, r.file, int(r.line) if r.line.isdigit() else 0,
                                          r.id, r.target, r.disposition, r.subject))
    return HEADER + "".join(sorted_row.render() + "\n" for sorted_row in ordered)


def parse(text: str) -> tuple[list[Row], list[str]]:
    """Returns the rows of ledger text and the lines that are not rows."""
    rows, errors = [], []
    for number, line in enumerate(text.splitlines(), 1):
        if not line or line.startswith("#"):
            continue
        cols = line.split("\t")
        if len(cols) != len(Row._fields):
            errors.append(f"ledger line {number}: {len(cols)} columns")
            continue
        rows.append(Row(*cols))
    return rows, errors
