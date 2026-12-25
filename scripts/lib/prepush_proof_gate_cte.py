# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Removed-SQL-CTE comment stripping and single-word test reference matching."""

import posixpath
import re

_RE_BLOCK_COMMENT = re.compile(r"/\*.*?\*/", re.DOTALL)
_RE_SQL_LINE_COMMENT = re.compile(r"--[^\n]*")
_RE_GO_LINE_COMMENT = re.compile(r"(?<!:)//[^\n]*")
_RE_CTE_COMMENTS = re.compile(r"/\*.*?\*/|(?<!:)//[^\n]*|--[^\n]*", re.DOTALL)
_RE_CONTAINS_CALL = re.compile(r"\b(?:Not)?Contains\(")
_RE_WINDOW_STOP = re.compile(r"^\s*func\b")
_RE_GO_STMT_BEFORE_QUOTE = re.compile(r"(?:=|:=|\breturn\b|\()")
_RE_FROM_OR_JOIN = re.compile(r"(?<!\.)(?i:\b(?:from|join)\b)")
_RE_SQL_STATEMENT_CUE = re.compile(
    r"(?i:\b(?:select|delete|with|insert|update|returning|where|join|group\s+by|order\s+by|limit)\b)"
)


def _matches_direct_sql_clause(probe, sql_probe, esc):
    """Match `<clause> <ident>` while ignoring Go `.Join(...)`, filenames, and mid-line lowercase prose `from <ident>`."""
    if re.search(rf'(?m)^\s*from\s+(?:only\s+)?"?{esc}\b(?![.])', probe):
        return True
    clause_re = re.compile(
        rf'(?<!\.)(?i:\b((?:from|update)(?:\s+only)?|join(?:\s+lateral)?|into|table|using))(?:\s+(?:["`]\s*\+\s*["`]\s*)?|["`]\s*\+\s*["`]\s+)"?{esc}\b(?![.])'
    )
    for m in clause_re.finditer(sql_probe):
        kw = m.group(1)
        if kw == "from":
            prefix = sql_probe[: m.start()]
            starts_literal = bool(re.search(r'[`"]\s*$', prefix))
            if not starts_literal and not _RE_SQL_STATEMENT_CUE.search(sql_probe):
                continue
        return True
    return False


def strip_cte_comments(text):
    """Strip /* ... */ block comments and Go // or SQL -- line comments in one left-to-right pass."""
    return _RE_CTE_COMMENTS.sub(" ", text)


def _has_contains_ref(probe, hit_clean, esc):
    """Return True iff a matching/open (Not)Contains(...) passes esc as a quoted arg on hit_clean."""
    if not re.search(rf'[`"]\s*{esc}\s*[`"]', hit_clean):
        return False
    arg_re = re.compile(rf',\s*[`"]\s*{esc}\s*[`"]\s*(?:,|\)|$)')
    hit_start = len(probe) - len(hit_clean)
    for m in _RE_CONTAINS_CALL.finditer(probe):
        i, depth, in_q = m.end(), 1, ""
        while i < len(probe) and depth > 0:
            ch = probe[i]
            if in_q:
                if in_q in ('"', "'") and ch == "\\" and i + 1 < len(probe):
                    i += 2
                    continue
                if ch == in_q:
                    in_q = ""
            elif ch in ('"', "`", "'"):
                in_q = ch
            elif ch == "(":
                depth += 1
            elif ch == ")":
                depth -= 1
            i += 1
        if i <= hit_start:
            continue
        span = probe[m.end() : i]
        for am in arg_re.finditer(span):
            if m.end() + am.end() > hit_start:
                return True
    return False


def matches_removed_cte_ref(ident, content, context=""):
    """Return True when an untouched *_test.go line references removed CTE ident.

    Compound snake_case CTE names (`"_" in ident`) match by word boundary.
    Single-word CTE names (like `hb` or `leased`) strip inline block and Go
    line comments, skip comment-only hit lines, and match explicit CTE
    definitions (`<ident> AS (`), SQL relation clauses (case-insensitive
    `from|join|update|into|table|using` with optional `only`/`lateral` and
    string-concat `+` joiners, plus comma-separated `from|join` lists before
    `where|set|values|returning|order|group|having|limit`), or 2/3/4-arg
    `(Not)Contains(..., "<ident>")` assertions (intentionally fail-closed on
    non-SQL Contains calls). Keywords are matched case-insensitively while
    `ident` stays case-sensitive to match `git grep -w -F`. When `context`
    carries preceding statement lines, wrapped `Contains(...)` and split
    `FROM a,\\n b` lists match too.
    """
    esc = re.escape(ident)
    if "_" in ident:
        return bool(re.search(rf"\b{esc}\b", content))
    hit_clean = _RE_GO_LINE_COMMENT.sub(" ", _RE_BLOCK_COMMENT.sub(" ", content))
    if not hit_clean.strip() or hit_clean.lstrip().startswith(("//", "/*", "*")):
        return False
    if context:
        ctx_clean = _RE_GO_LINE_COMMENT.sub(" ", _RE_BLOCK_COMMENT.sub(" ", context))
        probe = f"{ctx_clean}\n{hit_clean}"
    else:
        probe = hit_clean
    sql_probe = " ".join(_RE_SQL_LINE_COMMENT.sub(" ", probe).splitlines())
    return bool(
        re.search(rf'(?i:\b(?:with\s+(?:recursive\s+)?)?)"?{esc}"?(?i:\s+as(?:\s+(?:not\s+)?materialized)?\s*\()', sql_probe)
        or _matches_direct_sql_clause(probe, sql_probe, esc)
        or re.search(
            rf'(?<!\.)(?i:\b(?:from|join)\b)(?:(?!(?i:\b(?:where|set|values|returning|order|group|having|limit)\b))(?:"[^"\n]*"|[^\n"`]))*?,\s*(?:["`]\s*\+\s*["`]\s*)?"?{esc}\b(?![.])',
            sql_probe,
        )
        or _has_contains_ref(probe, hit_clean, esc)
    )


def match_removed_cte_hit(repo_dir, path, lineno, ident, content, file_cache, show_head_fn):
    """Match a grep hit line, consulting up to 3 preceding statement lines for single-word CTEs."""
    if matches_removed_cte_ref(ident, content):
        return True
    if "_" in ident:
        return False
    hit_clean = _RE_GO_LINE_COMMENT.sub(" ", _RE_BLOCK_COMMENT.sub(" ", content))
    if not hit_clean.strip() or hit_clean.lstrip().startswith(("//", "/*", "*")):
        return False
    try:
        idx = int(lineno) - 1
    except (TypeError, ValueError):
        return False
    if path not in file_cache:
        raw = show_head_fn(repo_dir, path)
        file_cache[path] = raw.splitlines() if raw is not None else []
    lines = file_cache[path]
    prev = []
    for j in range(idx - 1, max(-1, idx - 4), -1):
        if j < 0 or j >= len(lines):
            break
        ln = lines[j]
        if not ln.strip():
            break
        clean = _RE_BLOCK_COMMENT.sub(" ", ln)
        stripped = clean.lstrip()
        if not stripped or stripped.startswith(("//", "/*", "*", "--")):
            continue
        code = _RE_SQL_LINE_COMMENT.sub(" ", _RE_GO_LINE_COMMENT.sub(" ", clean)).rstrip()
        if not code or _RE_WINDOW_STOP.search(code):
            break
        if code.endswith((";", "}", "`")):
            break
        if code.endswith('"') and _RE_GO_STMT_BEFORE_QUOTE.search(code):
            break
        if code.endswith(")") and not _RE_FROM_OR_JOIN.search(code):
            break
        prev.append(ln)
    if not prev:
        return False
    return matches_removed_cte_ref(ident, content, context="\n".join(reversed(prev)))


def cte_applies_to_test(test_path, source_files, live_files):
    """Return True when a removed CTE from source_files must be checked against test_path.

    Any CTE removed from a still-existing file (present in live_files) is checked
    repo-wide across all untouched *_test.go files. A CTE removed exclusively from
    wholly deleted file(s) is checked only against untouched *_test.go files in
    the deleted file(s)' own directory/package, avoiding cross-package false
    positives when a retired package is wholly deleted while still failing closed
    if a stale test remains in the deleted file's directory.
    """
    if any(src in live_files for src in source_files):
        return True
    test_dir = posixpath.dirname(test_path)
    return any(posixpath.dirname(src) == test_dir for src in source_files)


def cte_grep_pathspecs(removed_ctes, live_files):
    """Return git grep pathspecs covering every *_test.go that cte_applies_to_test can match."""
    dirs = set()
    for srcs in removed_ctes.values():
        if any(src in live_files for src in srcs):
            return ["*_test.go"]
        for src in srcs:
            d = posixpath.dirname(src)
            if not d:
                return ["*_test.go"]
            dirs.add(f"{d}/*_test.go")
    if not dirs or len(dirs) > 100:
        return ["*_test.go"]
    return sorted(dirs)
