# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""The frozen exception pairs: exact imports a ban lets through, with evidence.

One line per (block id, importing package, imported package, scope, basis,
evidence "sha:file", issue). The ban stays enforced for every other pair. A new
line needs a new arbiter ruling, cited in its pull request.
"""

from __future__ import annotations

import os
import re
import subprocess
from typing import NamedTuple

from . import graph as graphlib

FILE = "specs/agents-invariant-audit/exceptions.tsv"
SCOPES = ("prod", "test", "xtest")
# birth: there when the sentence was written. split: the allowed package was
# split. later: added on purpose afterwards. drift: added against the rule with
# no recorded decision, so it names an issue.
BASES = ("birth", "split", "later", "drift")
# Issues the owner has not yet allowed to be filed. Replace before merge.
PLACEHOLDERS = ("ISSUE_TELEMETRY_LEAF", "ISSUE_QUERYCONTRACT_OTEL")
_ISSUE_RE = re.compile(r"#\d+")


class Grant(NamedTuple):
    """One exception line."""

    block: str
    importer: str
    imported: str
    scope: str
    basis: str
    evidence: str
    issue: str

    @property
    def key(self) -> tuple[str, str, str, str]:
        """Returns what the grant matches."""
        return (self.block, self.importer, self.imported, self.scope)


def read(root: str) -> tuple[list[Grant], list[str]]:
    """Returns the grants of the exception file and its malformed lines."""
    path = os.path.join(root, FILE)
    if not os.path.exists(path):
        return [], []
    grants: list[Grant] = []
    errors: list[str] = []
    seen: set[tuple[str, str, str, str]] = set()
    with open(path, encoding="utf-8") as handle:
        for number, line in enumerate(handle, 1):
            line = line.rstrip("\n")
            if not line or line.startswith("#"):
                continue
            where = f"{FILE}:{number}"
            cols = line.split("\t")
            if len(cols) != len(Grant._fields):
                errors.append(f"{where}: {len(cols)} columns, want {len(Grant._fields)}")
                continue
            grant = Grant(*cols)
            problem = _problem(grant)
            if grant.key in seen:
                problem = "duplicate exception"
            seen.add(grant.key)
            if problem:
                errors.append(f"{where}: {problem}")
                continue
            grants.append(grant)
    return grants, errors


def _problem(grant: Grant) -> str:
    if grant.scope not in SCOPES:
        return f"scope {grant.scope!r} is not one of {', '.join(SCOPES)}"
    if grant.basis not in BASES:
        return f"basis {grant.basis!r} is not one of {', '.join(BASES)}"
    named = _ISSUE_RE.fullmatch(grant.issue) or grant.issue in PLACEHOLDERS
    if grant.basis == "drift" and not named:
        return "a drift row needs an issue number"
    if grant.basis != "drift" and grant.issue != "-":
        return "only a drift row names an issue"
    return ""


def check(root: str, grants: list[Grant], used: set[tuple[str, str, str, str]],
          graph: graphlib.Graph) -> list[str]:
    """Returns one message per grant that matches nothing or lacks evidence."""
    errors = []
    for grant in grants:
        where = f"exception {grant.block} {grant.importer} -> {grant.imported} [{grant.scope}]"
        if grant.key not in used:
            errors.append(f"{where}: matches no import; remove it")
        sha, _, path = grant.evidence.partition(":")
        needle = f'"{graph.import_path(grant.imported)}"'
        shown = subprocess.run(["git", "show", f"{sha}:{path}"], cwd=root, capture_output=True, check=False)
        if os.path.dirname(path) != grant.importer or shown.returncode != 0 \
                or needle not in shown.stdout.decode("utf-8", "replace"):
            errors.append(f"{where}: {grant.evidence} does not hold the import {needle} in the importer")
    return errors


def placeholders(grants: list[Grant]) -> list[str]:
    """Returns one note per drift grant whose issue is not filed yet."""
    return [f"note: exception {g.block} {g.importer} -> {g.imported} carries placeholder {g.issue}; "
            "replace it with an issue number before merge" for g in grants if g.issue in PLACEHOLDERS]
