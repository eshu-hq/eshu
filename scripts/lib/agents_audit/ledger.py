# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Builds the ledger rows from the corpus, the annotations, and the graph."""

from __future__ import annotations

import collections
import os
from typing import NamedTuple

from . import classify, corpus, exceptions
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
          "# derived by scripts/verify/audit-agents-invariants.py --write; never hand-edit\n")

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
                rules: dict, grants: tuple[exceptions.Grant, ...] = (),
                matched: set[tuple[str, str, str, str]] | None = None) -> list[Row]:
    """Returns one row per (import block, banned pair).

    The keys of the grants that excused an import are added to matched.

    Raises:
        ValueError: an annotation is malformed or names no corpus block.
    """
    rows: list[Row] = []
    used: set[str] = set()
    cache: dict[tuple, classify.Pair] = {}
    granted: dict[str, set[tuple[str, str, str]]] = collections.defaultdict(set)
    for grant in grants:
        granted[grant.block].add((grant.importer, grant.imported, grant.scope))
    matched = set() if matched is None else matched
    for block in blocks:
        if not corpus.is_import_block(block.text):
            continue
        key = corpus.block_id(block.text)
        head = ("import", key, block.path, str(block.line))
        text = excerpt(block.text)
        kind, value = notes.get(key, ("", ""))
        used.add(key)
        if kind in ("ban", "depguard"):
            if kind == "depguard":
                # "rule target", then optionally "; bans" for the other targets.
                cited, _, value = value.partition(" ; ")
                rows.append(Row(*head, block.directory, *_cited_rule(key, block.directory, cited, graph, rules),
                                text))
                if not value:
                    continue
            try:
                pairs = classify.parse(value, block.directory)
            except ValueError as error:
                raise ValueError(f"{key} ({block.path}): {error}") from error
            excepted = frozenset(granted.get(key, ()))
            for pair_key in pairs:
                if (pair_key, excepted) not in cache:
                    cache[pair_key, excepted] = classify.evaluate(*pair_key, graph, rules, excepted)
                if excepted:
                    matched.update((key, *hit) for hit in classify.hits(*pair_key, graph) if hit in excepted)
                rows.append(Row(*head, *cache[pair_key, excepted], text))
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


def _cited_rule(key: str, directory: str, value: str, graph: graphlib.Graph, rules: dict) -> tuple[str, ...]:
    """Returns the row columns of a ban a depguard rule scopes by file.

    The files of the package that import the target must be exactly the files
    the rule exempts there; the row records them.

    Raises:
        ValueError: the rule is unknown, does not deny the target, or its
            exempt files differ from the importing files.
    """
    name, _, target = value.partition(" ")
    if name not in rules:
        raise ValueError(f"{key}: unknown depguard rule {name!r}")
    wanted = graph.import_path(target)
    if not any(wanted.startswith(denied) for denied in rules[name]["deny"]):
        raise ValueError(f"{key}: depguard rule {name} does not deny {target!r}")
    importing, exempt = _file_scope(os.path.join(graph.root, directory), directory, wanted, rules[name]["files"])
    if importing != exempt:
        raise ValueError(f"{key}: files of {directory} importing {target} are {importing}, "
                         f"but {name} exempts {exempt}")
    detail = "file-scoped ban; exempt: " + (" ".join(exempt) or "none")
    return (target, "-", "-", f"depguard:{name}", detail)


def _file_scope(path: str, directory: str, wanted: str, globs: list[str]) -> tuple[list[str], list[str]]:
    """Returns the non-test files of a package that import wanted, and those a
    rule's negated globs exempt."""
    names = sorted(os.listdir(path)) if os.path.isdir(path) else []
    sources = [n for n in names if n.endswith(".go") and not n.endswith("_test.go")]
    excluded = [graphlib.glob_regex(g[1:]) for g in globs if g.startswith("!")]
    importing = [n for n in sources
                 if any(i == wanted or i.startswith(wanted + "/")
                        for i in graphlib.file_imports(os.path.join(path, n)))]
    return importing, [n for n in sources if any(r.match(f"{directory}/{n}") for r in excluded)]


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
