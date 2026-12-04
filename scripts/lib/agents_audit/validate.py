# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Validates committed ledger rows: closed disposition lists and references."""

from __future__ import annotations

import collections
import glob
import os
import re

from . import corpus
from .ledger import Row

IMPORT_EXACT = {"compiler-cycle", "gone", "not-a-ban", "no-enumerable-target", "no-prohibition-word"}
IMPORT_PREFIX = ("depguard:", "gotest:")
CLUSTER_EXACT = {"compiler", "nav", "vacated", "not-checkable"}
CLUSTER_PREFIX = ("gate:", "describes-gate:", "documented:")
# A not-a-ban quote must carry the sentence that makes the block no ban; a
# letter is a substring of every block. The shortest real quote has 24.
MIN_QUOTE = 20


def validate(root: str, rows: list[Row], blocks: list[corpus.Block],
             depguard: dict[str, dict[str, list[str]]]) -> list[str]:
    """Returns one message per invalid row."""
    texts = {(b.path, str(b.line)): b.text for b in blocks}
    gates = _gate_ids(root)
    errors = []
    for row in rows:
        where = f"{row.kind} {row.id} {row.file}:{row.line}"
        value = row.disposition
        if not value:
            errors.append(f"{where}: empty disposition")
            continue
        import_shaped = row.kind == "import" or row.detail.startswith("import-shaped:")
        exact, prefix = (IMPORT_EXACT, IMPORT_PREFIX) if import_shaped else (CLUSTER_EXACT, CLUSTER_PREFIX)
        if value not in exact and not value.startswith(prefix):
            extra = f" ({row.detail})" if value == "violated" else ""
            errors.append(f"{where}: disposition {value!r} is outside the closed list{extra}")
            continue
        error = _reference(root, row, texts.get((row.file, row.line), ""), gates, depguard)
        if error:
            errors.append(f"{where}: {error}")
    return errors


def diff(committed: list[Row], current: list[Row]) -> list[str]:
    """Returns the rows missing from or unexpected in the committed ledger."""
    have = collections.Counter(r.render() for r in committed)
    want = collections.Counter(r.render() for r in current)
    errors = [f"missing row (rerun --write): {line}" for line in sorted((want - have).elements())]
    errors += [f"unexpected row (rerun --write): {line}" for line in sorted((have - want).elements())]
    return errors


def byte_diff(committed: bytes, rendered: bytes) -> list[str]:
    """Returns one message when the committed ledger is not the rendered one.

    The message names the first differing line, counted on b"\\n" as the Go
    reader counts it.
    """
    if committed == rendered:
        return []
    have, want = committed.split(b"\n"), rendered.split(b"\n")
    number = next((i for i, (a, b) in enumerate(zip(have, want)) if a != b), min(len(have), len(want)))
    shown = have[number][:80] if number < len(have) else b"<end of file>"
    return [f"ledger line {number + 1} differs from --write output (hand edit?): {shown!r}"]


def _reference(root: str, row: Row, text: str, gates: set[str], depguard: dict) -> str:
    kind, _, argument = row.disposition.partition(":")
    # A summary row's quote or reason lives on the import rows it counts.
    summary = row.kind == "cluster" and row.detail.startswith("import-shaped:")
    if summary and row.disposition in ("not-a-ban", "no-enumerable-target"):
        return ""
    if row.disposition == "not-a-ban":
        if len(row.detail.strip()) < MIN_QUOTE or row.detail not in text:
            return f"not-a-ban needs a quote of at least {MIN_QUOTE} characters that appears in the block"
    elif row.disposition == "vacated" and row.kind != "assertion":
        return "vacated is only for the removed test assertions"
    elif row.disposition in ("no-enumerable-target", "not-checkable", "compiler", "vacated"):
        if len(row.detail) < 15:
            return f"{row.disposition} needs a reason"
    elif kind == "depguard" and argument not in depguard:
        return f"unknown depguard rule {argument!r}"
    elif kind == "gotest":
        package, _, test = argument.rpartition(".")
        if not any(f"func {test}(" in _read(path)
                   for path in glob.glob(os.path.join(root, package, "*_test.go"))):
            return f"no test {test} in {package}"
    elif kind in ("gate", "describes-gate") and argument not in gates:
        return f"unknown gate {argument!r}"
    elif kind == "documented":
        path, _, number = argument.rpartition(":")
        lines = _read(os.path.join(root, path)).split("\n")
        line = lines[int(number) - 1] if number.isdigit() and 0 < int(number) <= len(lines) else ""
        if len(row.detail) < 8 or row.detail not in line:
            return f"phrase {row.detail!r} is not on {path}:{number}"
    return ""


def _gate_ids(root: str) -> set[str]:
    ids: set[str] = set()
    for path in glob.glob(os.path.join(root, "specs/ci-gates.d/*.yaml")):
        ids.update(re.findall(r"^  - id:\s*([\w-]+)\s*$", _read(path), re.M))
    return ids


def _read(path: str) -> str:
    try:
        with open(path, encoding="utf-8") as handle:
            return handle.read()
    except OSError:
        return ""
