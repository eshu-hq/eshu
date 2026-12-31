#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Static companion-test reachability for scripts/ under scripts/tests/.
# Reads only committed HEAD blobs via git ls-tree + batch_cat_file, joins
# backslash-continued shell lines, splits commands quote-awarely, extracts
# only genuine source/exec/import/path-join edges (ignoring comments, heredocs,
# diagnostic echo/printf/fail text, unexecuted path assignments, and non-path
# Python strings), resolves variable bindings in statement order, prevents
# cross-test bleed, and fails closed on git or parse errors.

import ast
import posixpath
import re

RE_EXACT_SCRIPT = re.compile(r"^(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+\.(?:sh|py)$")
RE_SH_HEREDOC = re.compile(r"(?<!<)<<-?\s*\\?(['\"]?)([A-Za-z_][A-Za-z0-9_-]*)\1(?=\s|[;&|)#<>]|$)")
RE_SH_INLINE_COMMENT = re.compile(r"(?:^|\s)#.*$")
RE_SH_SOURCE = re.compile(r"^(?:source|\.)\s+(['\"]?)([^\s'\"#;&|)]+)\1(?:\s|\)|$)")
RE_SH_SOURCE_DIRNAME = re.compile(r"^(?:source|\.)\s+\"\$\(dirname\s+[^)]+\)(/[^\s\"#;&|]+)\"(?:\s|\)|$)")
RE_SH_VAR_ONLY = re.compile(r"^\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$")
RE_SH_ENV_PREFIX = (
    r"(?:env\s+(?:-u\s+[A-Za-z_][A-Za-z0-9_]*\s+|-[A-TV-Za-tv-z][A-Za-z]*\s+|-u[A-Za-z_][A-Za-z0-9_]*\s+|[A-Za-z_][A-Za-z0-9_]*=\S+\s+)*|"
    r"(?:[A-Za-z_][A-Za-z0-9_]*=\S+\s+)+)?"
)
RE_SH_EXEC = re.compile(
    rf"^(?:exec\s+)?{RE_SH_ENV_PREFIX}(?:bash|sh|python3|python)\s+(?:-[A-Za-z]+\s+)*"
    r"(['\"]?)([^\s'\"#;&|)]+)\1(?:\s|\)|$)"
)
RE_SH_DELEGATE_EXEC = re.compile(
    rf"^exec\s+{RE_SH_ENV_PREFIX}(?:bash|sh|python3|python)\s+(?:-[A-Za-z]+\s+)*"
    r"(['\"]?)([^\s'\"#;&|)]+)\1(?:\s|\)|$)"
)
RE_SH_ASSIGN = re.compile(
    r"^(?:(?:local|readonly|export)\s+)?([A-Za-z_][A-Za-z0-9_]*)=(['\"]?)([^\s'\"#;&|)]+)\2$"
)
RE_SH_DIRECT = re.compile(
    rf"^(?:exec\s+)?{RE_SH_ENV_PREFIX}(['\"]?)((?:\$\{{?[A-Za-z_][A-Za-z0-9_]*\}}?/)*[A-Za-z0-9_./-]+\.(?:sh|py))\1(?:\s|\)|$)"
)
RE_SH_DIRECT_VAR = re.compile(
    rf"^(?:exec\s+)?{RE_SH_ENV_PREFIX}(['\"]?)\$\{{?([A-Za-z_][A-Za-z0-9_]*)\}}?\1(?:\s|\)|$)"
)
RE_SH_CMD_SUBST_PREFIX = re.compile(r"^(?:(?:local|readonly|export)\s+)?[A-Za-z_][A-Za-z0-9_]*=(?:\"|\')?\$\(")
RE_UNWRAP_DEFAULT = re.compile(r"^\$\{[A-Za-z_][A-Za-z0-9_]*:-(.+)\}$")
RE_LEADING_VAR = re.compile(
    r"^(?:\$\(dirname\s+[^)]+\)|\$\{[A-Za-z_][A-Za-z0-9_]*(?:\[0\][^}]*)?\}|\$[A-Za-z_][A-Za-z0-9_]*)(/.*)$"
)
SCRIPT_EXTS = (".sh", ".py", ".go")
PY_PATH_FUNCS = frozenset(
    {
        "join",
        "Path",
        "PurePath",
        "PurePosixPath",
        "spec_from_file_location",
        "run",
        "Popen",
        "check_call",
        "check_output",
        "call",
    }
)


def _clean_sh_token(raw):
    tok = raw.strip().strip("'\"")
    default_match = RE_UNWRAP_DEFAULT.match(tok)
    if default_match:
        tok = default_match.group(1)
    for _ in range(2):
        var_match = RE_LEADING_VAR.match(tok)
        if not var_match:
            break
        tok = var_match.group(1).lstrip("/")
    if "$" in tok or not RE_EXACT_SCRIPT.match(tok):
        return None
    return tok


def _split_sh_segments(code):
    """Split shell command segments on ;, &&, ||, | outside quotes, descending into $(...)."""
    parts = []
    buf = []
    # Stack frames: ("q", "'" or '"') or ("cmd", paren_depth)
    stack = []
    i = 0
    n = len(code)
    while i < n:
        ch = code[i]
        top = stack[-1] if stack else None
        if top and top[0] == "q":
            quote = top[1]
            if quote == '"':
                if ch == "\\" and i + 1 < n:
                    buf.append(code[i : i + 2])
                    i += 2
                    continue
                if ch == "$" and i + 1 < n and code[i + 1] == "(":
                    stack.append(("cmd", 1))
                    buf.append("$(")
                    i += 2
                    continue
            if ch == quote:
                stack.pop()
            buf.append(ch)
            i += 1
            continue
        if ch == "\\" and i + 1 < n:
            buf.append(code[i : i + 2])
            i += 2
            continue
        if ch in ("'", '"'):
            stack.append(("q", ch))
            buf.append(ch)
            i += 1
            continue
        if ch == "$" and i + 1 < n and code[i + 1] == "(":
            stack.append(("cmd", 1))
            buf.append("$(")
            i += 2
            continue
        if top and top[0] == "cmd":
            if ch == "(":
                stack[-1] = ("cmd", top[1] + 1)
                buf.append(ch)
                i += 1
                continue
            if ch == ")":
                if top[1] == 1:
                    stack.pop()
                else:
                    stack[-1] = ("cmd", top[1] - 1)
                buf.append(ch)
                i += 1
                continue
        if ch == ";":
            parts.append("".join(buf))
            buf.clear()
            i += 1
            continue
        if ch == "&" and i + 1 < n and code[i + 1] == "&":
            parts.append("".join(buf))
            buf.clear()
            i += 2
            continue
        if ch == "|":
            parts.append("".join(buf))
            buf.clear()
            i += 2 if (i + 1 < n and code[i + 1] == "|") else 1
            continue
        buf.append(ch)
        i += 1
    if buf:
        parts.append("".join(buf))
    return parts


def _logical_sh_lines(text):
    heredoc_end = None
    buf = []
    for raw in text.splitlines():
        if heredoc_end is not None:
            if raw.strip() == heredoc_end:
                heredoc_end = None
            continue
        stripped = raw.lstrip()
        if not buf and (not stripped or stripped.startswith("#")):
            continue
        trimmed = raw.rstrip()
        if trimmed.endswith("\\") and not trimmed.endswith("\\\\"):
            buf.append(trimmed[:-1])
            continue
        buf.append(raw)
        line = " ".join(segment.strip() for segment in buf).strip()
        buf.clear()
        code = RE_SH_INLINE_COMMENT.sub("", line).strip()
        hm = RE_SH_HEREDOC.search(code)
        if hm:
            heredoc_end = hm.group(2)
            continue
        if code:
            yield code
    if buf:
        code = RE_SH_INLINE_COMMENT.sub("", " ".join(segment.strip() for segment in buf)).strip()
        if code:
            yield code


def _sh_refs(text, inherited_assigned=None):
    sourced, other = set(), set()
    assigned = dict(inherited_assigned or {})
    sourced_vars = {}

    def _record_sourced(tok):
        sourced.add(tok)
        sourced_vars.setdefault(tok, []).append(dict(assigned))

    for code in _logical_sh_lines(text):
        for raw_part in _split_sh_segments(code):
            part = RE_SH_CMD_SUBST_PREFIX.sub("", raw_part.strip()).strip()
            if not part:
                continue
            m = RE_SH_SOURCE_DIRNAME.match(part)
            if m:
                tok = _clean_sh_token(m.group(1).lstrip("/"))
                if tok:
                    _record_sourced(tok)
                continue
            m = RE_SH_SOURCE.match(part)
            if m:
                vm = RE_SH_VAR_ONLY.match(m.group(2))
                if vm:
                    var = vm.group(1)
                    if var in assigned:
                        _record_sourced(assigned[var])
                else:
                    tok = _clean_sh_token(m.group(2))
                    if tok:
                        _record_sourced(tok)
                continue
            m = RE_SH_DELEGATE_EXEC.match(part)
            if m:
                prefix = part.split(m.group(2), maxsplit=1)[0]
                if not re.search(r"\s-[A-Za-z]*n\b", prefix):
                    vm = RE_SH_VAR_ONLY.match(m.group(2))
                    if vm:
                        var = vm.group(1)
                        if var in assigned:
                            _record_sourced(assigned[var])
                    else:
                        tok = _clean_sh_token(m.group(2))
                        if tok:
                            _record_sourced(tok)
                continue
            m = RE_SH_EXEC.match(part)
            if m:
                prefix = part.split(m.group(2), maxsplit=1)[0]
                if re.search(r"\s-[A-Za-z]*n\b", prefix):
                    continue
                vm = RE_SH_VAR_ONLY.match(m.group(2))
                if vm:
                    var = vm.group(1)
                    if var in assigned:
                        other.add(assigned[var])
                else:
                    tok = _clean_sh_token(m.group(2))
                    if tok:
                        other.add(tok)
                continue
            m = RE_SH_ASSIGN.match(part)
            if m:
                tok = _clean_sh_token(m.group(3))
                if tok:
                    assigned[m.group(1)] = tok
                continue
            m = RE_SH_DIRECT.match(part)
            if m:
                tok = _clean_sh_token(m.group(2))
                if tok:
                    other.add(tok)
                continue
            m = RE_SH_DIRECT_VAR.match(part)
            if m:
                var = m.group(2)
                if var in assigned:
                    other.add(assigned[var])
    return sourced, other, sourced_vars


def _iter_str_args(node):
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        yield node.value
    elif isinstance(node, (ast.List, ast.Tuple)):
        for elt in node.elts:
            if isinstance(elt, ast.Constant) and isinstance(elt.value, str):
                yield elt.value


def _py_refs(text, imports_only=False):
    mods, files = set(), set()
    try:
        tree = ast.parse(text)
    except (SyntaxError, ValueError, RecursionError):
        return mods, files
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
        elif not imports_only and isinstance(node, ast.BinOp) and isinstance(node.op, ast.Div):
            if isinstance(node.right, ast.Constant) and isinstance(node.right.value, str):
                if RE_EXACT_SCRIPT.match(node.right.value):
                    files.add(node.right.value)
        elif not imports_only and isinstance(node, ast.Call):
            fn = node.func
            name = fn.id if isinstance(fn, ast.Name) else (fn.attr if isinstance(fn, ast.Attribute) else "")
            if name in PY_PATH_FUNCS:
                for arg in node.args:
                    for val in _iter_str_args(arg):
                        if RE_EXACT_SCRIPT.match(val):
                            files.add(val)
    if not imports_only:
        for node in tree.body:
            if (
                isinstance(node, ast.Assign)
                and isinstance(node.value, ast.Constant)
                and isinstance(node.value.value, str)
                and RE_EXACT_SCRIPT.match(node.value.value)
            ):
                files.add(node.value.value)
    return mods, files


def filter_scripts_test_covered(repo_dir, uncovered, test_files, run_git, batch_cat_file, max_depth=4):
    """Drop uncovered scripts/ files statically referenced by changed scripts/tests/ files.

    Traverses up to ``max_depth`` hops (default 4): seed tests follow genuine
    source/exec/import/path-join edges (and share variable bindings with directly
    sourced companion test files at depth 0), while non-test production scripts
    only expand pure shell ``source``/``.``/``exec`` delegation and pure Python
    AST ``import``/``from`` edges (no string literals, no unexecuted assignments,
    no cross-test hopping).
    """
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
        norm_tok = tok
        while norm_tok.startswith("./"):
            norm_tok = norm_tok[2:]
        if norm_tok.startswith(("../", "/../")):
            rel_norm = posixpath.normpath(posixpath.join(posixpath.dirname(from_rel), norm_tok.lstrip("/")))
            return [rel_norm] if rel_norm in all_scripts else []
        cleaned = norm_tok.lstrip("/")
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
    inherited_snapshots = {}
    seen_sh_runs = set()
    for depth in range(max_depth):
        if not frontier:
            break
        nxt = set()
        for rel in sorted(frontier):
            text = all_scripts.get(rel, "")
            if not text:
                continue
            is_test = rel.startswith("scripts/tests/")
            if rel.endswith(".py"):
                mods, ftoks = _py_refs(text, imports_only=(not is_test))
                for mod in mods:
                    for target in by_pymod.get(mod, ()):
                        if not target.startswith("scripts/tests/") and target not in reached:
                            reached.add(target)
                            nxt.add(target)
                for tok in ftoks:
                    for target in resolve_token(tok, rel):
                        if not target.startswith("scripts/tests/") and target not in reached:
                            reached.add(target)
                            nxt.add(target)
            else:
                snapshots = inherited_snapshots.get(rel) or [{}]
                for snap in snapshots:
                    run_key = (rel, tuple(sorted(snap.items())))
                    if run_key in seen_sh_runs:
                        continue
                    seen_sh_runs.add(run_key)
                    sourced, other, sourced_vars = _sh_refs(text, snap)
                    for tok in sorted(sourced):
                        tok_snaps = sourced_vars.get(tok) or [{}]
                        for target in resolve_token(tok, rel):
                            if target.startswith("scripts/tests/"):
                                if not (is_test and depth == 0):
                                    continue
                                target_snaps = inherited_snapshots.setdefault(target, [])
                                added_snap = False
                                for s in tok_snaps:
                                    if s not in target_snaps:
                                        target_snaps.append(s)
                                        added_snap = True
                                if target not in reached or added_snap:
                                    reached.add(target)
                                    nxt.add(target)
                            elif target not in reached:
                                reached.add(target)
                                nxt.add(target)
                    if is_test:
                        for tok in sorted(other):
                            for target in resolve_token(tok, rel):
                                if target.startswith("scripts/tests/"):
                                    continue
                                if target not in reached:
                                    reached.add(target)
                                    nxt.add(target)
        frontier = nxt

    return [u for u in uncovered if u not in reached]
