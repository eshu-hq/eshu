# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Fixture helpers for scripts/tests/test-audit-agents-invariants.py.

A fixture is a throwaway git repository holding a small AGENTS.md corpus, a
hand-written package graph, and annotation files. No Go build, database, or
network.
"""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
from typing import Callable

from . import corpus

SCRIPT = os.path.join(os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))),
                      "verify", "audit-agents-invariants.py")
FAILURES: list[str] = []
LEDGER = "specs/agents-invariant-audit/ledger.tsv"
TIER = "tier.json"
IMPORTS = "specs/agents-invariant-audit/imports-1.tsv"
CLUSTERS = "specs/agents-invariant-audit/clusters.tsv"
EXCEPTIONS = "specs/agents-invariant-audit/exceptions.tsv"

BAN_PARENT = "- Never import the parent `store` package from here."
BAN_SIBLING = "- Do not import `beta` from this package."
NO_BAN = "- This package imports the telemetry contract."
REPEATED = "- Do not register tools through `init` functions."
DOCUMENTED = "- Keep the labels bounded to service and region."

GRAPH = {
    "go/internal/store": {"imports": ["go/internal/store/alpha"]},
    "go/internal/store/alpha": {"imports": []},
    "go/internal/store/beta": {"imports": []},
    "go/internal/store/gamma": {"imports": []},
    "go/internal/store/delta": {"imports": []},
    "go/internal/store/epsilon": {"imports": []},
}


def check(name: str, cond: bool, out: str = "") -> None:
    """Records one case result and prints the output of a failure."""
    print(("ok   " if cond else "FAIL ") + name)
    if not cond:
        FAILURES.append(name)
        print(out[-3000:])


def write(root: str, rel: str, text: str) -> None:
    """Writes text to a fixture file, keeping its newlines as given."""
    path = os.path.join(root, rel)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8", newline="") as handle:
        handle.write(text)


def read(root: str, rel: str) -> str:
    """Returns the text of a fixture file, keeping its newlines as stored."""
    with open(os.path.join(root, rel), encoding="utf-8", newline="") as handle:
        return handle.read()


def git(root: str, *args: str) -> str:
    """Runs git in a fixture with no user or system configuration."""
    env = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_SYSTEM=os.devnull)
    out = subprocess.run(
        ["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *args],
        cwd=root, check=True, capture_output=True, text=True, env=env,
    )
    return out.stdout.strip()


def cluster(text: str) -> str:
    """Returns the cluster id of a block text."""
    return corpus.block_id(corpus.mask(text, "go/internal/store/alpha/AGENTS.md"))


def fixture() -> tuple[str, str]:
    """Builds a repo whose first commit holds the corpus; returns root and rev."""
    root = tempfile.mkdtemp(prefix="audit-fx-")
    git(root, "init", "-q")
    for name in ("alpha", "beta", "gamma", "delta", "epsilon"):
        body = [f"# {name}", "", "## Read First", "", "1. `README.md` - purpose.", "", "## Invariants", ""]
        body += [REPEATED, DOCUMENTED]
        if name == "alpha":
            body += [BAN_PARENT, BAN_SIBLING, NO_BAN]
        write(root, f"go/internal/store/{name}/AGENTS.md", "\n".join(body) + "\n")
    git(root, "add", "-A")
    git(root, "commit", "-qm", "corpus")
    rev = git(root, "rev-parse", "HEAD")
    write(root, "graph.json", json.dumps(GRAPH))
    write(root, TIER, json.dumps({"tree": "go/internal/store", "members": []}))
    write(root, "specs/ci/gates.d/gates-01.yaml", "gates:\n  - id: demo-gate\n")
    write(root, "go/.golangci.yml", "linters:\n  settings:\n    depguard:\n      rules: {}\n")
    write(root, "go/internal/store/README.md", "Intro.\nLabels stay bounded to service and region.\n")
    write(root, "go/internal/invariants/imports_test.go", "func TestImportBans(t *testing.T) {}\n")
    write(root, IMPORTS, "\n".join([
        f"{corpus.block_id(BAN_PARENT)}\tban\t@parent",
        f"{corpus.block_id(BAN_SIBLING)}\tban\tgo/internal/store/beta",
    ]) + "\n")
    write(root, CLUSTERS, "\n".join([
        f"{cluster(REPEATED)}\tgate:demo-gate\t",
        f"{cluster(DOCUMENTED)}\tdocumented:go/internal/store/README.md:2\tbounded to service and region",
    ]) + "\n")
    return root, rev


def run(root: str, rev: str, mode: str = "--check") -> tuple[int, str]:
    """Runs the audit on a fixture; returns the exit code and output."""
    proc = subprocess.run(
        [sys.executable, SCRIPT, mode, "--root", root, "--rev", rev,
         "--graph", os.path.join(root, "graph.json"), "--corpus-size", "5", "--no-assertions",
         "--shared-tier", os.path.join(root, TIER)],
        capture_output=True, text=True, timeout=60,
    )
    return proc.returncode, proc.stdout + proc.stderr


def mutate(root: str, rev: str, name: str, edit: Callable[[str], str], want: str) -> None:
    """Checks that check mode fails with want on an edited ledger."""
    before = read(root, LEDGER)
    write(root, LEDGER, edit(before))
    code, out = run(root, rev)
    write(root, LEDGER, before)
    check(name, code == 1 and want in out, out)


def rows(text: str) -> list[list[str]]:
    """Returns the columns of the ledger rows."""
    return [line.split("\t") for line in text.splitlines() if line and not line.startswith("#")]


def set_disposition(text: str, kind: str, value: str) -> str:
    """Sets the disposition of the first row of a kind."""
    lines = text.splitlines()
    for i, line in enumerate(lines):
        cols = line.split("\t")
        if cols[0] == kind:
            cols[8] = value
            lines[i] = "\t".join(cols)
            return "\n".join(lines) + "\n"
    raise AssertionError(f"no {kind} row")


def drop_first(text: str, kind: str) -> str:
    """Removes the first row of a kind."""
    lines = text.splitlines()
    for i, line in enumerate(lines):
        if line.split("\t")[0] == kind:
            del lines[i]
            return "\n".join(lines) + "\n"
    raise AssertionError(f"no {kind} row")


def prefix_first(text: str, kind: str, prefix: str) -> str:
    """Prepends prefix to the first row of a kind."""
    lines = text.split("\n")
    for i, line in enumerate(lines):
        if line.split("\t")[0] == kind:
            lines[i] = prefix + line
            return "\n".join(lines)
    raise AssertionError(f"no {kind} row")
