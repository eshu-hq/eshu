# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""The frozen exception pairs: exact imports a ban lets through, with evidence.

One line per (block id, importing package, imported package, scope, basis,
evidence "sha:file", issue). The ban stays enforced for every other pair. A new
line needs a new arbiter ruling, cited in its pull request.

The evidence commit must be an ancestor of the corpus revision: the list is
frozen at the removal, so an import committed later cannot excuse itself.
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
_ISSUE_RE = re.compile(r"#\d+")
_SHA_RE = re.compile(r"[0-9a-f]{7,40}")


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
    if grant.basis == "drift" and not _ISSUE_RE.fullmatch(grant.issue):
        return "a drift row needs an issue number"
    if grant.basis != "drift" and grant.issue != "-":
        return "only a drift row names an issue"
    return ""


def check(root: str, grants: list[Grant], used: set[tuple[str, str, str, str]],
          graph: graphlib.Graph, revision: str) -> list[str]:
    """Returns one message per grant that matches nothing or lacks evidence.

    Evidence must hold the import and come from a commit that is an ancestor
    of revision, the corpus commit.
    """
    errors = []
    ancestors: dict[str, bool] = {}
    for grant in grants:
        where = f"exception {grant.block} {grant.importer} -> {grant.imported} [{grant.scope}]"
        if grant.key not in used:
            errors.append(f"{where}: matches no import; remove it")
        sha, _, path = grant.evidence.partition(":")
        if sha not in ancestors:
            ancestors[sha] = _is_ancestor(root, sha, revision)
        if not ancestors[sha]:
            errors.append(f"{where}: evidence commit {sha} is not an ancestor of the corpus revision {revision}")
        needle = f'"{graph.import_path(grant.imported)}"'
        shown = subprocess.run(["git", "show", f"{sha}:{path}"], cwd=root, capture_output=True, check=False)
        if not _same_package_dir(os.path.dirname(path), grant.importer) or shown.returncode != 0 \
                or needle not in shown.stdout.decode("utf-8", "replace"):
            errors.append(f"{where}: {grant.evidence} does not hold the import {needle} in the importer")
    return errors


def _same_package_dir(evidence_dir: str, importer: str) -> bool:
    """Reports whether an evidence file's directory is the importer.

    The nested go/tools module move (#13507) relocated whole packages
    from go/<dir> to go/tools/<dir> after the corpus froze, so frozen
    evidence names the pre-move directory. Accept exactly that one
    sanctioned relocation, in either direction; the ancestry and
    import-needle checks above still prove the import predates the
    freeze in that file.
    """
    if evidence_dir == importer:
        return True
    if evidence_dir.startswith("go/") and importer == "go/tools/" + evidence_dir[3:]:
        return True
    return importer.startswith("go/") and evidence_dir == "go/tools/" + importer[3:]


def _is_ancestor(root: str, sha: str, revision: str) -> bool:
    """Reports whether sha names a commit reachable from revision.

    rev-list prints the commits reachable from sha but not from revision; it
    prints nothing exactly when sha is revision or one of its ancestors. A
    name that is not a commit id fails closed.
    """
    if not _SHA_RE.fullmatch(sha):
        return False
    listed = subprocess.run(["git", "rev-list", "-n", "1", f"{sha}^{{commit}}", "--not", revision, "--"],
                            cwd=root, capture_output=True, check=False)
    return listed.returncode == 0 and not listed.stdout.strip()
