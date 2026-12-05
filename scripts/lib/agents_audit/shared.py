# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""The one reducer shared tier that every family ban excludes.

A "family" ban means the reducer packages that are neither the root nor part of
this tier. Each member carries the corpus file and sentence that put it there,
and its production imports must stay inside the tier, so excluding it from a
family ban cannot open a path to a family or to the root.
"""

from __future__ import annotations

import json
import subprocess
from typing import NamedTuple

from . import graph as graphlib

REDUCER = "go/internal/reducer"
_CORE = "supplychain/core"
_CORE_QUOTE = ("never let the shared tier (`contract`, `factload`, `factdecode`, `factwrite`, "
               "`schemadecode`, `crossscope`, `payloadcore`")


class Member(NamedTuple):
    """One shared-tier package and the evidence for it."""

    directory: str
    path: str
    quote: str


def _member(name: str, source: str, quote: str) -> Member:
    return Member(f"{REDUCER}/{name}", f"{REDUCER}/{source}/AGENTS.md", quote)


MEMBERS = (
    *(_member(name, _CORE, _CORE_QUOTE) for name in
      ("contract", "factload", "factdecode", "factwrite", "schemadecode", "crossscope", "payloadcore")),
    _member("cloudjoin", "cloudjoin", "This package is a shared-core tier."),
    _member("admissiondecision", "admissiondecision",
            "This package is a shared leaf, the same tier as `payloadcore` or `cloudjoin`."),
    _member("gpphase", "gpphase",
            "It exists so a domain family can gate a graph write on readiness without importing the reducer root."),
    _member("sharedintent", "sharedintent",
            "It exists so a domain family can construct and read an intent without importing the reducer root."),
)


def directories() -> list[str]:
    """Returns the package directories a ``!@shared`` token excludes."""
    return [member.directory for member in MEMBERS]


def load(path: str) -> tuple[str, tuple[Member, ...]]:
    """Returns the tree and members of a fixture file, for tests."""
    with open(path, encoding="utf-8") as handle:
        data = json.load(handle)
    return data["tree"], tuple(Member(*entry) for entry in data["members"])


def check(root: str, rev: str, graph: graphlib.Graph, tree: str = REDUCER,
          members: tuple[Member, ...] = MEMBERS) -> list[str]:
    """Returns one message per member without its quote or with a closure leak.

    Args:
        root: repository root.
        rev: corpus revision the quotes are read from.
        graph: head package graph.
        tree: directory whose packages are the tier, the families, or the root.
        members: the tier.
    """
    errors = []
    tier = {member.directory for member in members}
    for member in members:
        where = f"shared tier {member.directory}"
        shown = subprocess.run(["git", "show", f"{rev}:{member.path}"], cwd=root, capture_output=True, check=False)
        text = " ".join(shown.stdout.decode("utf-8", "replace").split())
        if shown.returncode != 0 or " ".join(member.quote.split()) not in text:
            errors.append(f"{where}: quote not found in {member.path}: {member.quote!r}")
        if member.directory not in graph.production:
            errors.append(f"{where}: is not a package")
            continue
        for reached in sorted(graph.closure(member.directory) - tier):
            if reached == tree or reached.startswith(tree + "/"):
                errors.append(f"{where}: reaches {reached}, outside the tier")
    return errors
