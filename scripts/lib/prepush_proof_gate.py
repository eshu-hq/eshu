#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Narrow, fail-closed non-behavioral diff equivalence helpers for
# scripts/dev/prepush-proof-gate.py (Go lexical, Python AST, JS/TS lexical)
# plus batched git blob/diff helpers. The former Node/TypeScript AST tier
# (prepush_proof_gate_ts.mjs) was removed with the frontend extraction:
# this repository no longer carries a Node toolchain, so JS/TS diffs that
# are not lexically equivalent stay uncovered and fail closed.

import ast, json, os, posixpath, re, subprocess, sys

_THIS_DIR = os.path.dirname(os.path.abspath(__file__))
if _THIS_DIR not in sys.path:
    sys.path.insert(0, _THIS_DIR)
import prepush_proof_gate_js as _js_equiv

js_tokenize_normalized = _js_equiv.js_tokenize_normalized
js_lexical_equivalent = _js_equiv.js_lexical_equivalent

GIT_ENV_STRIP = ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR")
EQUIV_EXTS = frozenset({".go", ".py", ".ts", ".tsx", ".js", ".jsx"})
JS_EQUIV_EXTS = frozenset({".ts", ".tsx", ".js", ".jsx"})
GO_ASI_KW = frozenset("break continue fallthrough return".split())
GO_NON_ASI_KW = frozenset(
    "case chan const default defer else for func go goto if import "
    "interface map package range select struct switch type var".split()
)
RE_NUM = re.compile(
    r"(?:0[xX][0-9a-fA-F_]+(?:\.[0-9a-fA-F_]*)?(?:[pP][+-]?[0-9_]+)?|"
    r"0[bBoO][0-9_]+|(?:[0-9][0-9_]*(?:\.[0-9_]*)?|\.[0-9_]+)(?:[eE][+-]?[0-9_]+)?)[iIn]?"
)
RE_GO_DQ = re.compile(r'"(?:\\[^\n]|[^"\\\n])*"')
RE_GO_SQ = re.compile(r"'(?:\\[^\n]|[^'\\\n])*'")
RE_GO_OP = re.compile(
    r"<<=|>>=|&\^=|\.\.\.|<<|>>|&\^|[+\-*/%&|^!<>=:]=|&&|\|\||<-|\+\+|--|[+\-*/%&|^<>=!()\[\]{},.:]"
)
RE_GO_COMPILER = re.compile(r"^(?:go:|\s*\+build\b|(?:export|extern|line)[ \t])")
RE_GO_LINT_START = re.compile(r"^\s*(?:nolint(?::|(?![A-Za-z0-9_-]))|#nosec(?![A-Za-z0-9_]))")
RE_GO_NOLINT_LINE = re.compile(r"(?:^|//)\s*nolint(?![A-Za-z0-9_-])")
RE_GO_NOLINT_BLK = re.compile(r"(?:^|/\*)\s*nolint(?![A-Za-z0-9_-])")
RE_GO_LINTER_LIST = re.compile(r"^[A-Za-z0-9_-]+(?:\s*,\s*[A-Za-z0-9_-]+)*$")
RE_GO_NOSEC = re.compile(r"#nosec(?![A-Za-z0-9_])(?:\s+(G\d+(?:[\s,]+G\d+)*))?")


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in GIT_ENV_STRIP}


def _unquote_git_c_path(s):
    out, i, n = bytearray(), 1, len(s) - 1
    escapes = {"a": 7, "b": 8, "f": 12, "n": 10, "r": 13, "t": 9, "v": 11, "\\": 92, '"': 34}
    while i < n:
        if s[i] == "\\" and i + 1 < n:
            nxt = s[i + 1]
            if nxt in escapes:
                out.append(escapes[nxt])
                i += 2
                continue
            if i + 3 < n and all("0" <= c <= "7" for c in s[i + 1:i + 4]):
                out.append(int(s[i + 1:i + 4], 8))
                i += 4
                continue
        out.extend(s[i].encode("utf-8"))
        i += 1
    return out.decode("utf-8", errors="replace")


def parse_diff_header_path(ln):
    raw = ln[4:]
    if raw.startswith('"'):
        end = 1
        while end < len(raw):
            if raw[end] == "\\":
                end += 2
            elif raw[end] == '"':
                end += 1
                break
            else:
                end += 1
        path = _unquote_git_c_path(raw[:end])
    else:
        path = raw.split("\t", 1)[0]
    if path == "/dev/null":
        return None
    return path[2:] if path.startswith(("a/", "b/")) else path


def diff_chunk_path(chunk):
    """Returns the post-image path of one `diff --git` chunk, or its pre-image path for a deletion."""
    a_path = b_path = None
    for ln in chunk.splitlines()[1:]:
        if ln.startswith("@@"):
            break
        if ln.startswith("--- "):
            a_path = parse_diff_header_path(ln)
        elif ln.startswith("+++ "):
            b_path = parse_diff_header_path(ln)
    return b_path if b_path is not None else a_path


def _batch_cat_file_raw(repo_dir, specs):
    out = {s: None for s in specs}
    if not specs:
        return out, None
    proc = subprocess.run(
        ["git", "-C", repo_dir, "cat-file", "--batch"],
        input=("\n".join(specs) + "\n").encode("utf-8"), capture_output=True, check=False, env=_git_env(),
    )
    if proc.returncode != 0:
        detail = proc.stderr.decode("utf-8", errors="replace").strip() or f"exit {proc.returncode}"
        return out, f"git cat-file --batch: {detail}"
    data, idx, n = proc.stdout, 0, len(proc.stdout)
    for spec in specs:
        if (nl := data.find(b"\n", idx)) == -1:
            return out, f"git cat-file --batch: truncated header for {spec}"
        hdr, idx = data[idx:nl], nl + 1
        if hdr.endswith(b" missing"):
            continue
        parts = hdr.split(b" ")
        if len(parts) != 3 or not parts[2].isdigit():
            return out, f"git cat-file --batch: malformed header for {spec}"
        obj_type, size = parts[1], int(parts[2])
        if idx + size > n:
            return out, f"git cat-file --batch: truncated body for {spec}"
        raw = data[idx:idx + size]
        idx += size + (1 if idx + size < n and data[idx + size:idx + size + 1] == b"\n" else 0)
        if obj_type == b"blob":
            out[spec] = raw
    return out, None


def batch_cat_file(repo_dir, specs):
    raw_map, _ = _batch_cat_file_raw(repo_dir, specs)
    out = {s: None for s in specs}
    for spec, raw in raw_map.items():
        if raw is None:
            continue
        try:
            out[spec] = raw.decode("utf-8")
        except UnicodeDecodeError:
            pass
    return out


def strip_line_comment(line):
    return "" if line.lstrip().startswith(("//", "--")) else line


def ctes_defined_at_head(repo_dir, names, def_regexes):
    """Returns (defined_set, err) for names HEAD still defines as a CTE.

    Only committed HEAD blobs of non-test .go and .sql files count, and only a
    match of def_regexes (the gate's own removal regexes) on comment-stripped
    lines: bare mentions, comments, *_test.go files and the working tree never do.
    Fails closed (None, reason) if either git grep or git cat-file fails.
    """
    if not names:
        return set(), None
    cmd = ["git", "-C", repo_dir, "-c", "core.quotepath=false", "grep", "-l", "-z", "-I", "-w", "-F"]
    for name in sorted(names):
        cmd.extend(["-e", name])
    cmd.extend(["HEAD", "--", "*.go", "*.sql", ":(exclude)*_test.go"])
    res = subprocess.run(cmd, capture_output=True, check=False, env=_git_env())
    if res.returncode not in (0, 1):
        detail = res.stderr.decode("utf-8", errors="replace").strip() or f"exit {res.returncode}"
        return None, f"HEAD CTE definition scan: {detail}"
    specs = [p for p in res.stdout.decode("utf-8", errors="replace").split("\0") if p.startswith("HEAD:")]
    raw_map, cat_err = _batch_cat_file_raw(repo_dir, specs)
    if cat_err is not None:
        return None, f"HEAD CTE definition scan: {cat_err}"
    defined = set()
    for raw in raw_map.values():
        if raw is None:
            continue
        text = raw.decode("utf-8", errors="replace")
        stripped = strip_cte_comments(text)
        for regex in def_regexes:
            defined.update(m.group(1) for m in regex.finditer(stripped) if m.group(1) in names)
    return defined, None


def _go_lint_tokens(body, is_block):
    nre = RE_GO_NOLINT_BLK if is_block else RE_GO_NOLINT_LINE
    events = []
    for m in nre.finditer(body):
        after = body[m.end():]
        if after.startswith(":"):
            head = re.split(r"//|\s--(?:\s|$)", after[1:], maxsplit=1)[0].strip()
            if not head or not RE_GO_LINTER_LIST.fullmatch(head):
                return None
            linters = tuple(sorted(tok.strip() for tok in head.split(",")))
            events.append((m.start(), ("NOLINT", linters)))
        elif after == "" or after[0].isspace() or after.startswith("//"):
            events.append((m.start(), ("NOLINT", ())))
        else:
            return None
    for m in RE_GO_NOSEC.finditer(body):
        rules = tuple(sorted(x for x in re.split(r"[\s,]+", m.group(1).strip()) if x)) if m.group(1) else ()
        events.append((m.start(), ("NOSEC", rules)))
    return [tok for _, tok in sorted(events, key=lambda x: x[0])]


def go_tokenize(src):
    tokens, n, i, last_asi, has_code = [], len(src), 0, False, False
    while i < n:
        ch = src[i]
        if ch in " \t\r":
            i += 1
        elif ch == "\n":
            if last_asi:
                tokens.append(("SEMI", ";"))
            last_asi, has_code, i = False, False, i + 1
        elif src.startswith("//", i):
            j = n if (j := src.find("\n", i + 2)) == -1 else j
            c, body = src[i:j], src[i + 2:j]
            if RE_GO_COMPILER.match(body):
                tokens.append(("DIRECTIVE", c.rstrip()))
            elif has_code or RE_GO_LINT_START.match(body):
                if (lint_toks := _go_lint_tokens(body, False)) is None:
                    return None
                tokens.extend(lint_toks)
            i = j
        elif src.startswith("/*", i):
            if (end := src.find("*/", i + 2)) == -1:
                return None
            c, body = src[i:end + 2], src[i + 2:end]
            if re.match(r"^line[ \t]", body):
                tokens.append(("DIRECTIVE", c))
            elif has_code or RE_GO_LINT_START.match(body):
                if (lint_toks := _go_lint_tokens(body, True)) is None:
                    return None
                tokens.extend(lint_toks)
            if "\n" in c:
                if last_asi:
                    tokens.append(("SEMI", ";"))
                last_asi, has_code = False, False
            i = end + 2
        elif ch in ('"', "'"):
            if not (m := (RE_GO_DQ if ch == '"' else RE_GO_SQ).match(src, i)):
                return None
            tokens.append(("STR" if ch == '"' else "RUNE", m.group(0)))
            last_asi, has_code, i = True, True, m.end()
        elif ch == "`":
            if (end := src.find("`", i + 1)) == -1:
                return None
            tokens.append(("RAW", src[i:end + 1]))
            last_asi, has_code, i = True, True, end + 1
        elif ch.isdigit() or (ch == "." and i + 1 < n and src[i + 1].isdigit()):
            m = RE_NUM.match(src, i)
            tokens.append(("NUM", m.group(0)))
            last_asi, has_code, i = True, True, m.end()
        elif ch.isalpha() or ch == "_":
            j = i + 1
            while j < n and (src[j].isalnum() or src[j] == "_"):
                j += 1
            w = src[i:j]
            is_kw = w in GO_ASI_KW or w in GO_NON_ASI_KW
            tokens.append(("KW" if is_kw else "ID", w))
            last_asi, has_code, i = (w in GO_ASI_KW if is_kw else True), True, j
        elif ch == ";":
            tokens.append(("SEMI", ";"))
            last_asi, has_code, i = False, True, i + 1
        else:
            if not (m := RE_GO_OP.match(src, i)):
                return None
            op = m.group(0)
            tokens.append(("OP", op))
            last_asi, has_code, i = op in ("++", "--", ")", "]", "}"), True, m.end()
    if last_asi:
        tokens.append(("SEMI", ";"))
    return tokens


GO_REPO_IMPORT_PREFIX = "github.com/eshu-hq/eshu/go/"
GO_SDK_IMPORT_PREFIX = "github.com/eshu-hq/eshu-sdk/"


def _go_split_imports(toks):
    if not toks:
        return None
    head, imports, i, n = [], [], 0, len(toks)
    while i < n and toks[i][0] in ("DIRECTIVE", "NOLINT", "NOSEC"):
        head.append(toks[i])
        i += 1
    if i + 2 > n or toks[i] != ("KW", "package") or toks[i + 1][0] != "ID":
        return None
    head.extend(toks[i:i + 2])
    i += 2 + (1 if i + 2 < n and toks[i + 2] == ("SEMI", ";") else 0)
    while i < n:
        if toks[i][0] in ("DIRECTIVE", "NOLINT", "NOSEC"):
            return None
        if toks[i] != ("KW", "import"):
            break
        i += 1
        grouped = i < n and toks[i] == ("OP", "(")
        i += 1 if grouped else 0
        while i < n:
            if grouped and toks[i] == ("OP", ")"):
                i += 1
                break
            if toks[i] == ("SEMI", ";"):
                i += 1
                continue
            alias = None
            if toks[i][0] == "ID" or toks[i] == ("OP", "."):
                alias, i = toks[i][1], i + 1
            if i >= n or toks[i][0] not in ("STR", "RAW"):
                return None
            imports.append((alias, toks[i][1][1:-1]))
            i += 1 + (1 if i + 1 < n and toks[i + 1] == ("SEMI", ";") else 0)
            if not grouped:
                break
        else:
            if grouped:
                return None
        i += 1 if i < n and toks[i] == ("SEMI", ";") else 0
    return head, imports, toks[i:]


def _go_import_to_rel_dir(path, prefix):
    if not path.startswith(prefix):
        return None
    suffix = path[len(prefix):]
    if not suffix or ".." in suffix.split("/") or suffix.startswith("/") or suffix.endswith("/"):
        return None
    return "go/" + suffix if prefix == GO_REPO_IMPORT_PREFIX else suffix


def _vacated_go_pkg_dirs(repo_dir, rel_dirs):
    # Go packages are strictly single-directory: ls-tree without -r checks direct .go files.
    if not rel_dirs:
        return set()
    res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.quotepath=false", "ls-tree", "--name-only", "HEAD", "--", *[f"{d}/" for d in sorted(rel_dirs)]],
        capture_output=True, text=True, errors="replace", check=False, env=_git_env(),
    )
    if res.returncode != 0:
        return set()
    return set(rel_dirs) - {posixpath.dirname(p) for p in res.stdout.splitlines() if p.endswith(".go") and "/" in p}


def _touched_go_pkg_dirs(repo_dir, merge_base, rel_dirs):
    if not rel_dirs:
        return set()
    res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.quotepath=false", "diff", "--name-only", "--diff-filter=AMCR", merge_base, "HEAD", "--", *[f"{d}/" for d in sorted(rel_dirs)]],
        capture_output=True, text=True, errors="replace", check=False, env=_git_env(),
    )
    if res.returncode != 0:
        return set()
    return {posixpath.dirname(p) for p in res.stdout.splitlines() if p.endswith(".go") and not p.endswith("_test.go") and "/" in p}


def _go_vacated_import_candidates(old_text, new_text):
    t1, t2 = go_tokenize(old_text), go_tokenize(new_text)
    s1 = _go_split_imports(t1) if t1 is not None else None
    s2 = _go_split_imports(t2) if t2 is not None else None
    if s1 is None or s2 is None or s1[0] != s2[0] or s1[2] != s2[2]:
        return None
    removed, added = set(s1[1]) - set(s2[1]), set(s2[1]) - set(s1[1])
    if not removed or len(removed) != len(added) or any(a in ("_", ".") for a, _ in removed | added):
        return None
    if sorted((a if a is not None else p.rsplit("/", 1)[-1]) for a, p in removed) != sorted((a if a is not None else p.rsplit("/", 1)[-1]) for a, p in added):
        return None
    vacated_req, touched_req, removed_bases = set(), set(), set()
    for _, path in removed:
        if (rel := _go_import_to_rel_dir(path, GO_REPO_IMPORT_PREFIX)) is None:
            return None
        vacated_req.add(rel)
        removed_bases.add(path.rsplit("/", 1)[-1])
    for _, path in added:
        if (rel := _go_import_to_rel_dir(path, GO_REPO_IMPORT_PREFIX)) is not None:
            touched_req.add(rel)
        elif _go_import_to_rel_dir(path, GO_SDK_IMPORT_PREFIX) is None or path.rsplit("/", 1)[-1] not in removed_bases:
            return None
    return vacated_req, touched_req


def go_equivalent(old_text, new_text):
    t1, t2 = go_tokenize(old_text), go_tokenize(new_text)
    return t1 is not None and t1 == t2


def py_equivalent(old_text, new_text):
    try:
        return ast.dump(ast.parse(old_text)) == ast.dump(ast.parse(new_text))
    except (SyntaxError, ValueError, RecursionError):
        return False


def filter_non_behavioral_uncovered(repo_dir, merge_base, uncovered, modified_same_path):
    candidates = [p for p in uncovered if p in modified_same_path and posixpath.splitext(p.lower())[1] in EQUIV_EXTS]
    if not candidates:
        return uncovered
    blobs = batch_cat_file(repo_dir, [f"{merge_base}:{p}" for p in candidates] + [f"HEAD:{p}" for p in candidates])
    equiv_ok, pending = set(), {}
    for rel in candidates:
        old_txt, new_txt = blobs.get(f"{merge_base}:{rel}"), blobs.get(f"HEAD:{rel}")
        if old_txt is None or new_txt is None:
            continue
        ext = posixpath.splitext(rel.lower())[1]
        if ext == ".go":
            if go_equivalent(old_txt, new_txt):
                equiv_ok.add(rel)
            elif (req := _go_vacated_import_candidates(old_txt, new_txt)) is not None:
                pending[rel] = req
        elif ext == ".py" and py_equivalent(old_txt, new_txt):
            equiv_ok.add(rel)
        elif ext in JS_EQUIV_EXTS and js_lexical_equivalent(rel, old_txt, new_txt):
            equiv_ok.add(rel)
    if pending:
        vacated = _vacated_go_pkg_dirs(repo_dir, set().union(*(v for v, _ in pending.values())))
        touched = _touched_go_pkg_dirs(repo_dir, merge_base, set().union(*(t for _, t in pending.values())))
        equiv_ok.update(rel for rel, (v, t) in pending.items() if v <= vacated and t <= touched)
    return [p for p in uncovered if p not in equiv_ok]


def _renamed_test_origins(repo_dir, merge_base, gated_set):
    res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.quotepath=false", "diff", "--name-status", "-M75%", "--diff-filter=R", merge_base, "HEAD"],
        capture_output=True, text=True, errors="replace", check=False, env=_git_env(),
    )
    if res.returncode != 0:
        return {}
    return {p[2]: p[1] for ln in res.stdout.splitlines() if len(p := ln.split("\t")) == 3 and p[2] in gated_set}


def _renamed_live_equiv(old_text, new_text):
    if old_text is None or new_text is None: return False
    t1, t2 = go_tokenize(old_text), go_tokenize(new_text)
    s1, s2 = (_go_split_imports(t) if t is not None else None for t in (t1, t2))
    if s1 is None or s2 is None or s1[1] != s2[1] or s1[2] != s2[2]: return False
    norm = lambda h: [("ID", "_") if i and h[i - 1] == ("KW", "package") else t for i, t in enumerate(h)]
    return norm(s1[0]) == norm(s2[0])


def grandfathered_live_tests(
    repo_dir, merge_base, gated_rels, is_live_fn, re_env_read,
    parse_workflow_fn, inventory_dir, pr_workflow_spec, contention_inventory, live_tests_dir,
):
    """Return modified/renamed files already live-gated and unenrolled at merge_base."""
    if not merge_base or not gated_rels:
        return set()
    origins = _renamed_test_origins(repo_dir, merge_base, set(gated_rels))
    base_map = {rel: origins.get(rel, rel) for rel in gated_rels}
    base_blobs = batch_cat_file(repo_dir, [f"{merge_base}:{orig}" for orig in set(base_map.values())])
    preexisting = {rel: orig for rel, orig in base_map.items() if (txt := base_blobs.get(f"{merge_base}:{orig}")) is not None and is_live_fn(orig, txt, re_env_read)}
    if not preexisting:
        return set()
    renamed = {r: o for r, o in preexisting.items() if o != r}
    if renamed:
        heads = batch_cat_file(repo_dir, [f"HEAD:{r}" for r in renamed])
        preexisting = {r: o for r, o in preexisting.items() if r not in renamed or _renamed_live_equiv(base_blobs.get(f"{merge_base}:{o}"), heads.get(f"HEAD:{r}"))}
    ls_res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
         "ls-tree", "--name-only", merge_base, f"{inventory_dir}/", f"{live_tests_dir}/"],
        capture_output=True, text=True, check=False,
    )
    ls_lines = [ln.strip() for ln in ls_res.stdout.splitlines() if ln.strip()] if ls_res.returncode == 0 else []
    inv_files = sorted(ln for ln in ls_lines if ln.startswith(f"{inventory_dir}/") and ln.endswith(".json"))
    rd_files = sorted(ln for ln in ls_lines if ln.startswith(f"{live_tests_dir}/") and posixpath.basename(ln).startswith(("live-tests-readiness.", "live-tests-readiness-")) and ln.endswith(".generated.yaml"))
    meta = batch_cat_file(repo_dir, [f"{merge_base}:{p}" for p in [*inv_files, pr_workflow_spec, contention_inventory, *rd_files]])
    base_inv, base_canonical = set(), set()
    for inv_rel in inv_files:
        if (raw := meta.get(f"{merge_base}:{inv_rel}")):
            try:
                if isinstance((data := json.loads(raw)), dict):
                    base_inv.update(data.keys())
            except ValueError:
                pass
    wf_raw = meta.get(f"{merge_base}:{pr_workflow_spec}")
    base_wf = parse_workflow_fn(wf_raw) if wf_raw is not None else set()
    if (c_raw := meta.get(f"{merge_base}:{contention_inventory}")):
        try:
            if isinstance((c_data := json.loads(c_raw)), dict):
                base_canonical.update(c_data.keys())
        except ValueError:
            pass
    for rd_rel in rd_files:
        cur = ""
        for ln in (meta.get(f"{merge_base}:{rd_rel}") or "").splitlines():
            s = ln.strip()
            if s.startswith("- file:"):
                cur = s[7:].strip().strip("'\"")
            elif s.startswith("runner:") and cur and s[7:].strip().strip("'\"") == "live-postgres-readiness":
                base_canonical.add(cur)
    return {rel for rel, orig in preexisting.items() if orig not in base_canonical and orig not in base_inv and orig not in base_wf}


from prepush_proof_gate_cte import (  # noqa: E402,F401 — re-exported for callers
    cte_applies_to_test,
    cte_grep_pathspecs,
    match_removed_cte_hit,
    matches_removed_cte_ref,
    strip_cte_comments,
)
