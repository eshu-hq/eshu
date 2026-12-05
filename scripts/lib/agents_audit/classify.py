# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Turns a ban annotation into (subject, target) pairs and classifies each.

Annotation tokens (space separated):
  go/x, internal/x, cmd/x, pkg/x, sdk/x   one package; add /... for its tree
  self, @parent, @parent2, @parent3       relative to the file's directory
  self/PATH, @parent/PATH, @children/PATH one package below that directory
  @up:NAME                                nearest ancestor directory NAME
  @siblings, @children                    the other packages beside or below
  repo, nonstd                            any repository / non-stdlib import
  ext:PATH, std:PATH                      an external or stdlib import tree
  ext:PATH/+                              only the packages below PATH
  !TOKEN                                  excluded from every target
  !@shared                                excludes the reducer shared tier
                                          (shared.py)
  from:TOKEN[,!TOKEN]                     the banned importer, when not self;
                                          repeat for several importers
  any                                     every import, stdlib included
  transitive                              the ban covers indirect imports
  tests                                   the ban covers test files too
  testonly                                the ban covers only test files
  ;                                       separates independent clauses
"""

from __future__ import annotations

import os
import posixpath
from typing import NamedTuple

from . import graph as graphlib
from . import shared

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
    if name in ("any", "repo", "nonstd") or name.startswith(("ext:", "std:")):
        return [name]
    if name == "self":
        return [directory + suffix]
    head, _, below = name.partition("/")
    if below and head == "@children":
        return [f"{directory}/{below}{suffix}"]
    if below and (head == "self" or head.startswith("@parent")):
        return [f"{pattern(head, directory)[0]}/{below}{suffix}"]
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
    if base == "any":
        return True
    if base == "repo":
        return not imported.startswith(("ext:", "std:"))
    if base == "nonstd":
        return not imported.startswith("std:")
    if base.endswith("/+"):
        return imported.startswith(base[:-1])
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


def parse(value: str, directory: str) -> list[tuple[str, str, tuple[str, ...]]]:
    """Returns (subject pattern, target, flags) for one annotation."""
    return [pair for clause in value.split(";") for pair in _parse_clause(clause, directory)]


def _parse_clause(value: str, directory: str) -> list[tuple[str, str, tuple[str, ...]]]:
    subjects: list[str] = []
    flags: set[str] = set()
    targets: list[list[str]] = []
    excluded: list[str] = []
    for token in value.split():
        if token in ("transitive", "tests", "testonly"):
            flags.add(token)
        elif token.startswith("from:"):
            subjects.append(_importer(token[5:], directory))
        elif token == "!@shared":
            excluded.extend(shared.directories())
        elif token.startswith("!"):
            excluded.extend(p.lstrip("!") for p in pattern(token[1:], directory))
        else:
            targets.append(pattern(token, directory))
    if not targets:
        raise ValueError(f"ban without a target: {value!r}")
    out = []
    for subject in subjects or [directory]:
        for parts in targets:
            implied = [p.lstrip("!") for p in parts[1:]]
            out.append((subject, "!".join([parts[0], *excluded, *implied]), tuple(sorted(flags))))
    return out


def _importer(value: str, directory: str) -> str:
    parts: list[str] = []
    for token in value.split(","):
        found = pattern(token.lstrip("!"), directory)
        if token.startswith("!"):
            found = ["!" + found[0], *found[1:]]
        parts.extend(p.lstrip("!") for p in found)
    return "!".join(parts)


def hits(subject: str, target: str, flags: tuple[str, ...], graph: graphlib.Graph) -> list[tuple[str, str, str]]:
    """Returns every (importer, imported, scope) that breaks a ban.

    The scope is "prod", "test" (same package) or "xtest" (external test
    package).
    """
    out = []
    for package in sorted(p for p in graph.production if selected(p, subject)):
        scoped = []
        if "testonly" not in flags:
            scoped.append(("prod", graph.closure(package) if "transitive" in flags else graph.production[package]))
        if "tests" in flags or "testonly" in flags:
            scoped.append(("test", graph.test.get(package, set())))
            scoped.append(("xtest", graph.xtest.get(package, set())))
        for scope, reach in scoped:
            out.extend((package, i, scope) for i in sorted(reach) if i != package and selected(i, target))
    return out


def evaluate(subject: str, target: str, flags: tuple[str, ...], graph: graphlib.Graph,
             rules: dict[str, dict[str, list[str]]],
             excepted: frozenset[tuple[str, str, str]] = frozenset()) -> Pair:
    """Classifies one pair against the head graph.

    Excepted hits do not violate the ban; the ban stays enforced for every
    other pair.
    """
    label = target + "".join(f" ({flag})" for flag in flags)
    subjects = sorted(p for p in graph.production if selected(p, subject))
    if not subjects:
        return Pair(subject, label, "-", "-", "gone", "subject package absent")
    base = target.split("!")[0]
    candidates = sorted(p for p in graph.production if selected(p, target))
    if base.startswith(("go/", "sdk/")) and not any(matches(p, base) for p in graph.production):
        return Pair(subject, label, "-", "-", "gone", "target package absent")
    found = hits(subject, target, flags, graph)
    remaining = [h for h in found if h not in excepted]
    if remaining:
        package, imported, scope = remaining[0]
        where = f"{graph.locate(package, imported, tests=scope != 'prod')} imports {imported}"
        if scope == "prod":
            return Pair(subject, label, "violated", "-", "violated", where)
        return Pair(subject, label, "clean", "violated", "violated", where)
    test = "clean"
    for package in subjects:
        tested = graph.test.get(package, set()) | graph.xtest.get(package, set())
        if any(i != package and selected(i, target) for i in tested):
            test = "imports"
    if found:
        scopes = {scope for _, _, scope in found}
        return Pair(subject, label, "excepted" if "prod" in scopes else "clean",
                    "excepted" if scopes - {"prod"} else test, GOTEST, f"{len(found)} excepted pair(s)")
    # The compiler rejects a production cycle; an external test package can
    # still import the target, so a ban covering tests needs a check.
    test_scoped = "tests" in flags or "testonly" in flags
    if candidates and base.startswith(("go/", "sdk/")) and not test_scoped:
        if all(s in graph.closure(c) for c in candidates for s in subjects):
            return Pair(subject, label, "clean", test, "compiler-cycle", "")
    if not flags:
        rule = covering_rule(subjects, target, graph, rules)
        if rule:
            return Pair(subject, label, "clean", test, f"depguard:{rule}", "")
    return Pair(subject, label, "clean", test, GOTEST, "")


def covering_rule(subjects: list[str], target: str, graph: graphlib.Graph,
                  rules: dict[str, dict[str, list[str]]]) -> str:
    """Returns the depguard rule that denies target to every subject file."""
    base = target.split("!")[0]
    if base in ("any", "repo", "nonstd"):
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
