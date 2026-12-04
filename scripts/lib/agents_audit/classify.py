# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Turns a ban annotation into (subject, target) pairs and classifies each.

Annotation tokens (space separated):
  go/x, internal/x, cmd/x, pkg/x, sdk/x   one package; add /... for its tree
  self, @parent, @parent2, @parent3       relative to the file's directory
  @up:NAME                                nearest ancestor directory NAME
  @siblings, @children                    the other packages beside or below
  repo, nonstd                            any repository / non-stdlib import
  ext:PATH, std:PATH                      an external or stdlib import tree
  !TOKEN                                  excluded from every target
  from:TOKEN                              the banned importer, when not self
  transitive                              the ban covers indirect imports
"""

from __future__ import annotations

import os
import posixpath
from typing import NamedTuple

from . import graph as graphlib

GOTEST = "gotest:go/internal/invariants.TestImportBans"


class Pair(NamedTuple):
    """One classified (subject, target) pair."""

    subject: str
    target: str
    production: str
    test: str
    disposition: str
    detail: str


def pattern(token: str, directory: str) -> list[str]:
    """Returns the pattern and implied exclusions of one token.

    The first element is the pattern; any further elements are ``!`` exclusions.

    Raises:
        ValueError: the token is not part of the grammar.
    """
    tree = token.endswith("/...")
    name = token[:-4] if tree else token
    suffix = "/..." if tree else ""
    if name in ("repo", "nonstd") or name.startswith(("ext:", "std:")):
        return [name]
    if name == "self":
        return [directory + suffix]
    if name.startswith("@parent"):
        levels = int(name[7:] or 1)
        path = directory
        for _ in range(levels):
            path = posixpath.dirname(path)
        return [path + suffix]
    if name.startswith("@up:"):
        path = posixpath.dirname(directory)
        while path and posixpath.basename(path) != name[4:]:
            path = posixpath.dirname(path)
        if not path:
            raise ValueError(f"{token}: no such ancestor of {directory}")
        return [path + suffix]
    if name == "@siblings":
        parent = posixpath.dirname(directory)
        return [parent + "/...", "!" + parent, "!" + directory + "/..."]
    if name == "@children":
        return [directory + "/...", "!" + directory]
    if name.startswith(("internal/", "cmd/", "pkg/")) or name in ("internal", "cmd", "pkg"):
        name = "go/" + name
    if not name.startswith(("go/", "sdk/")):
        raise ValueError(f"unknown target token {token!r}")
    return [name + suffix]


def matches(imported: str, base: str) -> bool:
    """Reports whether an import falls under a pattern."""
    if base == "repo":
        return not imported.startswith(("ext:", "std:"))
    if base == "nonstd":
        return not imported.startswith("std:")
    if base.startswith(("ext:", "std:")):
        root = base[:-4] if base.endswith("/...") else base
        return imported == root or imported.startswith(root + "/")
    if base.endswith("/..."):
        root = base[:-4]
        return imported == root or imported.startswith(root + "/")
    return imported == base


def selected(imported: str, target: str) -> bool:
    """Reports whether an import falls under a target with its exclusions."""
    base, *excluded = target.split("!")
    return matches(imported, base) and not any(matches(imported, e) for e in excluded)


def parse(value: str, directory: str) -> list[tuple[str, str, bool]]:
    """Returns (subject pattern, target, transitive) for one annotation."""
    subject, transitive = directory, False
    targets: list[list[str]] = []
    excluded: list[str] = []
    for token in value.split():
        if token == "transitive":
            transitive = True
        elif token.startswith("from:"):
            subject = "!".join([p.lstrip("!") for p in pattern(token[5:], directory)])
        elif token.startswith("!"):
            excluded.extend(p.lstrip("!") for p in pattern(token[1:], directory))
        else:
            targets.append(pattern(token, directory))
    if not targets:
        raise ValueError(f"ban without a target: {value!r}")
    out = []
    for parts in targets:
        implied = [p.lstrip("!") for p in parts[1:]]
        out.append((subject, "!".join([parts[0], *excluded, *implied]), transitive))
    return out


def evaluate(subject: str, target: str, transitive: bool, graph: graphlib.Graph,
             rules: dict[str, dict[str, list[str]]]) -> Pair:
    """Classifies one pair against the head graph."""
    label = target + (" (transitive)" if transitive else "")
    subjects = sorted(p for p in graph.production if selected(p, subject))
    if not subjects:
        return Pair(subject, label, "-", "-", "gone", "subject package absent")
    base = target.split("!")[0]
    candidates = sorted(p for p in graph.production if selected(p, target))
    if base.startswith(("go/", "sdk/")) and not any(matches(p, base) for p in graph.production):
        return Pair(subject, label, "-", "-", "gone", "target package absent")
    test = "clean"
    for package in subjects:
        reach = graph.closure(package) if transitive else graph.production[package]
        for imported in sorted(reach):
            if imported != package and selected(imported, target):
                where = graph.locate(package, imported)
                return Pair(subject, label, "violated", "-", "violated", f"{where} imports {imported}")
        if any(selected(i, target) for i in graph.test.get(package, ()) if i != package):
            test = "imports"
    if candidates and base.startswith(("go/", "sdk/")):
        if all(s in graph.closure(c) for c in candidates for s in subjects):
            return Pair(subject, label, "clean", test, "compiler-cycle", "")
    if not transitive:
        rule = covering_rule(subjects, target, graph, rules)
        if rule:
            return Pair(subject, label, "clean", test, f"depguard:{rule}", "")
    return Pair(subject, label, "clean", test, GOTEST, "")


def covering_rule(subjects: list[str], target: str, graph: graphlib.Graph,
                  rules: dict[str, dict[str, list[str]]]) -> str:
    """Returns the depguard rule that denies target to every subject file."""
    base = target.split("!")[0]
    if base in ("repo", "nonstd"):
        return ""
    wanted = graph.import_path(base[:-4] if base.endswith("/...") else base)
    files = []
    for package in subjects:
        directory = os.path.join(graph.root, package)
        if os.path.isdir(directory):
            files.extend(f"{package}/{n}" for n in os.listdir(directory)
                         if n.endswith(".go") and not n.endswith("_test.go"))
    if not files:
        return ""
    for name, rule in sorted(rules.items()):
        if not any(wanted.startswith(denied) for denied in rule["deny"]):
            continue
        include = [graphlib.glob_regex(g) for g in rule["files"] if not g.startswith("!")]
        exclude = [graphlib.glob_regex(g[1:]) for g in rule["files"] if g.startswith("!")]
        if all(any(r.match(f) for r in include) and not any(r.match(f) for r in exclude) for f in files):
            return name
    return ""
