#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Static companion-test reachability for scripts/ under scripts/tests/.
# Reads only committed HEAD blobs via git ls-tree + batch_cat_file, ignores
# shell comments and Python standalone string/docstring statements, and fails
# closed on git or parse errors.

import ast
import posixpath
import re

RE_SCRIPT_REF = re.compile(r"[A-Za-z0-9_./-]+\.(?:sh|py|go)\b")
RE_SH_INLINE_COMMENT = re.compile(r"\s+#")
RE_SH_VAR = re.compile(r"\$(?:\{[A-Za-z_][A-Za-z0-9_]*\}|[A-Za-z_][A-Za-z0-9_]*)")
SCRIPT_EXTS = (".sh", ".py", ".go")


def _standalone_str_ids(tree):
    ids = set()
    for node in ast.walk(tree):
        if (
            isinstance(node, ast.Expr)
            and isinstance(node.value, ast.Constant)
            and isinstance(node.value.value, str)
        ):
            ids.add(id(node.value))
    return ids


def _py_refs(text):
    mods, files = set(), set()
    try:
        tree = ast.parse(text)
    except (SyntaxError, ValueError, RecursionError):
        return mods, files
    skip_ids = _standalone_str_ids(tree)
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                mods.add(alias.name)
                mods.add(alias.name.split(".")[0])
        elif isinstance(node, ast.ImportFrom):
            if node.module:
                mods.add(node.module)
                mods.add(node.module.split(".")[0])
                for alias in node.names:
                    mods.add(f"{node.module}.{alias.name}")
        elif isinstance(node, ast.Constant) and isinstance(node.value, str):
            if id(node) in skip_ids:
                continue
            for match in RE_SCRIPT_REF.findall(node.value):
                files.add(match)
    return mods, files


def _sh_refs(text):
    files = set()
    for raw in text.splitlines():
        stripped = raw.lstrip()
        if not stripped or stripped.startswith("#"):
            continue
        code = RE_SH_VAR.sub("", RE_SH_INLINE_COMMENT.split(stripped, maxsplit=1)[0])
        for match in RE_SCRIPT_REF.findall(code):
            files.add(match)
    return files


def filter_scripts_test_covered(repo_dir, uncovered, test_files, run_git, batch_cat_file, max_depth=3):
    """Drop uncovered scripts/ files statically referenced by changed scripts/tests/ files."""
    seed_tests = [t for t in test_files if t.startswith("scripts/tests/")]
    if not seed_tests or not any(u.startswith("scripts/") for u in uncovered):
        return uncovered
    ls_res = run_git(repo_dir, "-c", "core.quotepath=false", "ls-tree", "-r", "--name-only", "HEAD", "scripts/")
    if ls_res.returncode != 0:
        return uncovered
    script_paths = [p for p in ls_res.stdout.splitlines() if p.endswith(SCRIPT_EXTS)]
    if not script_paths:
        return uncovered
    blobs = batch_cat_file(repo_dir, [f"HEAD:{p}" for p in script_paths])
    all_scripts = {p: blobs.get(f"HEAD:{p}") or "" for p in script_paths}

    by_base, by_pymod = {}, {}
    for rel in script_paths:
        base = posixpath.basename(rel)
        by_base.setdefault(base, []).append(rel)
        if base.endswith(".py") and rel.startswith("scripts/lib/"):
            mod_rel = rel[len("scripts/lib/") : -3]
            dotted = mod_rel.replace("/", ".")
            by_pymod.setdefault(dotted, []).append(rel)
            if mod_rel.endswith("/__init__"):
                by_pymod.setdefault(dotted[: -len(".__init__")], []).append(rel)

    def resolve_token(tok, from_rel):
        if tok.startswith(("../", "/../")):
            rel_norm = posixpath.normpath(posixpath.join(posixpath.dirname(from_rel), tok.lstrip("/")))
            if rel_norm in all_scripts:
                return [rel_norm]
        cleaned = tok.lstrip("./")
        if cleaned in all_scripts:
            return [cleaned]
        cands = by_base.get(posixpath.basename(cleaned), [])
        if not cands:
            return []
        if "/" in cleaned:
            return [c for c in cands if c == cleaned or c.endswith("/" + cleaned)]
        if len(cands) == 1:
            return cands
        from_dir = posixpath.dirname(from_rel)
        return [c for c in cands if posixpath.dirname(c) == from_dir]

    reached = set(seed_tests)
    frontier = set(seed_tests)
    for _ in range(max_depth):
        if not frontier:
            break
        nxt = set()
        for rel in frontier:
            text = all_scripts.get(rel, "")
            if not text:
                continue
            if rel.endswith(".py"):
                mods, ftoks = _py_refs(text)
                for mod in mods:
                    for target in by_pymod.get(mod, ()):
                        if target not in reached:
                            reached.add(target)
                            nxt.add(target)
            else:
                ftoks = _sh_refs(text)
            for tok in ftoks:
                for target in resolve_token(tok, rel):
                    if target not in reached:
                        reached.add(target)
                        nxt.add(target)
        frontier = nxt

    return [u for u in uncovered if u not in reached]
