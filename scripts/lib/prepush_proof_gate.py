#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Narrow, fail-closed non-behavioral diff equivalence helpers for
# scripts/dev/prepush-proof-gate.py (Go lexical, Python AST, JS/TS Tier 1+2)
# plus batched git blob/diff helpers.

import ast, json, os, posixpath, re, subprocess, tempfile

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
RE_GO_NOLINT_LINE = re.compile(r"(?:^|//)\s*nolint(?::([^\s/]+))?")
RE_GO_NOLINT_BLK = re.compile(r"(?:^|/\*)\s*nolint(?::([^\s*/]+))?")
RE_GO_NOSEC = re.compile(r"#nosec(?![A-Za-z0-9_])(?:\s+((?:G\d+(?:\s*,\s*G\d+)*)(?:\s+G\d+)*))?")

RE_JS_DIR = re.compile(r"eslint-disable|eslint-enable|@ts-|///\s*<reference|\b(?:istanbul|c8|v8)\s+ignore\b")
RE_JS_DQ = re.compile(r'"(?:\\[\s\S]|[^"\\\n])*"')
RE_JS_SQ = re.compile(r"'(?:\\[\s\S]|[^'\\\n])*'")
RE_JS_REGEX = re.compile(r"/(?:\\[^\n]|\[(?:\\[^\n]|[^\]\\\n])*\]|[^/\\\n\[])*/[A-Za-z]*")
RE_JS_ID = re.compile(r"[A-Za-z_$][A-Za-z0-9_$]*")
RE_JSX_TAG = re.compile(r"[A-Za-z_$][A-Za-z0-9_$.:-]*")
RE_JS_OP = re.compile(
    r">>>=|===|!==|>>>|<<=|>>=|\*\*=|&&=|\|\|=|\?\?=|\.\.\.|=>|==|!=|<=|>=|"
    r"\+\+|--|&&|\|\||\?\?|\?\.(?![0-9])|\*\*|<<|>>|[+\-*/%&|^]=|[+\-*/%&|^~!<>?=()\[\]{},;.:]"
)
JS_ASI_KW = frozenset("return throw break continue yield async".split())
JS_CTRL_KW = frozenset("if while for with".split())
JS_REGEX_KW = frozenset(
    "return throw case default delete void typeof in instanceof new else do yield await export of".split()
)
JS_REGEX_OPS = frozenset(
    "( [ { , ; : ? = += -= *= /= %= &= |= ^= <<= >>= >>>= &&= ||= ??= **= => "
    "! ~ + - * / % ** << >> >>> < <= > >= == != === !== & | ^ && || ?? ...".split()
)
JS_KW = frozenset(
    "await break case catch class const continue debugger default delete do else enum export "
    "extends false finally for function if import in instanceof let new null return super "
    "switch this throw true try typeof var void while with yield type interface of".split()
)


def _git_env():
    return {k: v for k, v in os.environ.items() if k not in GIT_ENV_STRIP}

def batch_cat_file(repo_dir, specs):
    out = {s: None for s in specs}
    if not specs:
        return out
    proc = subprocess.run(
        ["git", "-C", repo_dir, "cat-file", "--batch"],
        input=("\n".join(specs) + "\n").encode("utf-8"), capture_output=True, check=False, env=_git_env(),
    )
    if proc.returncode != 0:
        return out
    data, idx, n = proc.stdout, 0, len(proc.stdout)
    for spec in specs:
        if (nl := data.find(b"\n", idx)) == -1:
            return out
        hdr, idx = data[idx:nl], nl + 1
        if hdr.endswith(b" missing"):
            continue
        parts = hdr.split(b" ")
        if len(parts) != 3 or not parts[2].isdigit():
            return out
        obj_type, size = parts[1], int(parts[2])
        if idx + size > n:
            return out
        raw = data[idx:idx + size]
        idx += size + (1 if idx + size < n and data[idx + size:idx + size + 1] == b"\n" else 0)
        if obj_type == b"blob":
            try:
                out[spec] = raw.decode("utf-8")
            except UnicodeDecodeError:
                pass
    return out


def _go_lint_tokens(body, is_block):
    nre = RE_GO_NOLINT_BLK if is_block else RE_GO_NOLINT_LINE
    events = [
        (m.start(), ("NOLINT", tuple(x.strip() for x in m.group(1).split(",") if x.strip()) if m.group(1) else ()))
        for m in nre.finditer(body)
    ] + [
        (m.start(), ("NOSEC", tuple(re.split(r"[\s,]+", m.group(1).strip())) if m.group(1) else ()))
        for m in RE_GO_NOSEC.finditer(body)
    ]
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
            j = src.find("\n", i + 2)
            j = n if j == -1 else j
            c, body = src[i:j], src[i + 2:j]
            if RE_GO_COMPILER.match(body):
                tokens.append(("DIRECTIVE", c.rstrip()))
            elif has_code or re.match(r"^(?:nolint(?::|\b)|\s*#nosec\b)", body):
                tokens.extend(_go_lint_tokens(body, False))
            i = j
        elif src.startswith("/*", i):
            if (end := src.find("*/", i + 2)) == -1:
                return None
            c, body = src[i:end + 2], src[i + 2:end]
            if re.match(r"^line[ \t]", body):
                tokens.append(("DIRECTIVE", c))
            elif has_code or re.match(r"^(?:nolint(?::|\b)|\s*#nosec\b)", body):
                tokens.extend(_go_lint_tokens(body, True))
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


def go_equivalent(old_text, new_text):
    t1, t2 = go_tokenize(old_text), go_tokenize(new_text)
    return t1 is not None and t1 == t2

def py_equivalent(old_text, new_text):
    try:
        return ast.dump(ast.parse(old_text)) == ast.dump(ast.parse(new_text))
    except (SyntaxError, ValueError, RecursionError):
        return False


_JS_ESC = {"n": "\n", "r": "\r", "t": "\t", "b": "\b", "f": "\f", "v": "\v", "0": "\0", "\\": "\\", "'": "'", '"': '"'}

def _decode_js_str(lit):
    return re.sub(r"\\(\n|.)", lambda m: "" if m.group(1) == "\n" else _JS_ESC.get(m.group(1), m.group(0)), lit[1:-1])

def _norm_jsx_text(raw):
    lines = raw.replace("\r\n", "\n").split("\n")
    if len(lines) == 1:
        return lines[0]
    last = len(lines) - 1
    return " ".join(s for i, ln in enumerate(lines) if (s := (ln.lstrip(" \t") if i > 0 else ln).rstrip(" \t") if i < last else (ln.lstrip(" \t") if i > 0 else ln)))


def _scan_js_tpl(src, i):
    n, j = len(src), i + 1
    while j < n:
        if src[j] == "\\":
            j += 2
        elif src[j] == "`":
            return ("END", src[i:j + 1], j + 1)
        elif src.startswith("${", j):
            return ("EXPR", src[i:j + 2], j + 2)
        else:
            j += 1
    return None


def _looks_jsx_open(src, i):
    n = len(src)
    if i + 1 >= n:
        return None
    if src[i + 1] == ">":
        return ("", i + 1)
    if not (m := RE_JSX_TAG.match(src, i + 1)):
        return None
    tag, j = m.group(0), m.end()
    while j < n and src[j] in " \t\r\n":
        j += 1
    if j >= n or src[j] in (",", "="):
        return None
    if src.startswith("extends", j) and (j + 7 == n or not (src[j + 7].isalnum() or src[j + 7] == "_")):
        return None
    return (tag, m.end())


def _js_regex_ok(last_tok, ctrl_closed):
    if ctrl_closed or last_tok is None:
        return True
    k, v = last_tok
    return (k == "KW" and v in JS_REGEX_KW) or (k == "OP" and v in JS_REGEX_OPS)


def _js_post_normalize(tokens):
    for idx, (k, v) in enumerate(tokens):
        nxt = tokens[idx + 1] if idx + 1 < len(tokens) else None
        if (k, v) == ("OP", "=") and nxt in (None, ("OP", ";"), ("OP", ","), ("OP", ")"), ("OP", "]"), ("OP", "}")):
            return None
        if k == "KW" and v in ("const", "let", "var") and nxt in (None, ("OP", ";"), ("OP", "=")):
            return None
    merged = []
    for tok in tokens:
        if tok[0] == "JSX_TEXT":
            if not tok[1]:
                continue
            if merged and merged[-1][0] == "JSX_TEXT":
                merged[-1] = ("JSX_TEXT", merged[-1][1] + tok[1])
                continue
        merged.append(tok)
    out, stack, type_kind, in_annot, stmt_start = [], [], None, False, True
    n = len(merged)
    for idx, tok in enumerate(merged):
        k, v = tok
        prev, nxt = (out[-1] if out else None), (merged[idx + 1] if idx + 1 < n else None)
        if (k, v) == ("OP", ",") and nxt in (("OP", ")"), ("OP", "]"), ("OP", "}")) and prev not in (None, ("OP", ","), ("OP", "("), ("OP", "["), ("OP", "{")):
            continue
        if (k, v) == ("OP", ";") and nxt == ("OP", "}"):
            if prev is not None and prev[0] == "ASI_NL":
                out.pop()
            continue
        if k == "ASI_NL" and prev is not None and prev[0] == "KW" and prev[1] in ("return", "throw", "break", "continue", "yield") and nxt in (("OP", "}"), ("OP", ";")):
            continue
        if (k, v) in (("OP", "|"), ("OP", "&")):
            if (type_kind or in_annot) and prev in (("OP", "="), ("OP", ":"), ("OP", "("), ("OP", "["), ("OP", "<"), ("OP", ","), ("OP", "=>"), ("KW", "extends"), ("OP", "?")) and nxt not in (None, ("OP", "|"), ("OP", "&"), ("OP", ";"), ("OP", ")"), ("OP", "]"), ("OP", "}"), ("OP", "="), ("OP", ",")):
                continue
            if prev == ("OP", "=") and not (type_kind or in_annot):
                return None
        if not stack and k == "KW" and v in ("const", "let", "var", "function", "class", "import", "export"):
            type_kind = None
        if k == "KW" and v in ("type", "interface") and stmt_start:
            type_kind = v
        if k == "OP" and v == ":" and not type_kind and (any(f in ("(", "interface") for f in stack) or not stack) and prev not in (None, ("OP", "?")) and prev[0] in ("ID", "OP"):
            in_annot = True
        if k == "OP" and v in ("(", "[", "{"):
            stack.append("interface" if (v == "{" and type_kind == "interface") else v)
        elif k == "OP" and v in (")", "]", "}"):
            if stack:
                stack.pop()
            if v == "}" and type_kind == "interface" and not stack:
                type_kind = None
            if v == ")":
                in_annot = False
        elif k == "OP" and v in (";", ",", "=") and (not stack or stack[-1] == "("):
            if v == ";":
                type_kind = None
            in_annot = False
        stmt_start = (k == "OP" and v in (";", "{", "}")) or k == "ASI_NL" or (stmt_start and k == "KW" and v in ("export", "declare"))
        out.append(tok)
    return out


def js_tokenize_normalized(path, src):
    is_jsx = posixpath.splitext(path.lower())[1] in (".tsx", ".jsx")
    tokens, stack, n, i = [], [], len(src), 0
    pending_nl, last_tok, ctrl_closed, last_ctrl_kw = False, None, False, None

    def emit(kind, val):
        nonlocal pending_nl, last_tok, ctrl_closed
        if pending_nl and last_tok is not None and (
            (last_tok[0] == "KW" and last_tok[1] in JS_ASI_KW) or (kind, val) == ("OP", "=>")
            or ((kind, val) in (("OP", "++"), ("OP", "--")) and (last_tok[0] in ("ID", "NUM", "STR") or last_tok in (("OP", ")"), ("OP", "]"))))
        ):
            tokens.append(("ASI_NL", "\n"))
        pending_nl, last_tok, ctrl_closed = False, (kind, val), False
        tokens.append(last_tok)

    while i < n:
        mode = stack[-1]["kind"] if stack else "js"
        if mode == "jsx_children":
            if src.startswith("</", i):
                tag = m.group(0) if (m := RE_JSX_TAG.match(src, i + 2)) else ""
                j = m.end() if m else i + 2
                while j < n and src[j] in " \t\r\n":
                    j += 1
                if j >= n or src[j] != ">" or tag != stack[-1]["tag"]:
                    return None
                stack.pop()
                emit("JSX_CLOSE", tag)
                i = j + 1
            elif src[i] == "<":
                if not (opn := _looks_jsx_open(src, i)):
                    return None
                stack.append({"kind": "jsx_tag_attr", "tag": opn[0]})
                emit("JSX_OPEN_START", opn[0])
                i = opn[1]
            elif src[i] == "{":
                stack.append({"kind": "brace", "jsx_expr": True, "tok_idx": len(tokens)})
                emit("OP", "{")
                i += 1
            else:
                j = i
                while j < n and src[j] not in "<{":
                    j += 1
                if j >= n:
                    return None
                if (norm := _norm_jsx_text(src[i:j])):
                    tokens.append(("JSX_TEXT", norm))
                i = j
            continue

        ch = src[i]
        if ch in " \t\r":
            i += 1
        elif ch == "\n":
            pending_nl, i = True, i + 1
        elif src.startswith("//", i):
            j = n if (j := src.find("\n", i + 2)) == -1 else j
            if RE_JS_DIR.search(c := src[i:j].strip()):
                tokens.append(("DIRECTIVE", c))
            i = j
        elif src.startswith("/*", i):
            if (end := src.find("*/", i + 2)) == -1:
                return None
            if RE_JS_DIR.search(c := src[i:end + 2].strip()):
                tokens.append(("DIRECTIVE", c))
            if "\n" in c:
                pending_nl = True
            i = end + 2
        elif mode == "jsx_tag_attr" and src.startswith("/>", i):
            emit("JSX_SELF_CLOSE", stack.pop()["tag"])
            i += 2
        elif mode == "jsx_tag_attr" and ch == ">":
            stack[-1]["kind"] = "jsx_children"
            emit("JSX_OPEN_END", stack[-1]["tag"])
            i += 1
        elif mode == "jsx_tag_attr" and ch == "<":
            return None
        elif ch in ('"', "'"):
            if mode == "jsx_tag_attr":
                j = i + 1
                while j < n and src[j] != ch:
                    j += 2 if src[j] == "\\" else 1
                if j >= n:
                    return None
                lit, i = src[i:j + 1], j + 1
            else:
                if not (m := (RE_JS_DQ if ch == '"' else RE_JS_SQ).match(src, i)):
                    return None
                lit, i = m.group(0), m.end()
            emit("STR", _decode_js_str(lit))
        elif ch == "`":
            if (seg := _scan_js_tpl(src, i)) is None:
                return None
            emit("TPL_NOSUB" if seg[0] == "END" else "TPL_HEAD", seg[1])
            if seg[0] == "EXPR":
                stack.append({"kind": "template_expr"})
            i = seg[2]
        elif ch == "/" and _js_regex_ok(last_tok, ctrl_closed):
            if not (m := RE_JS_REGEX.match(src, i)):
                return None
            emit("REGEX", m.group(0))
            i = m.end()
        elif is_jsx and mode != "jsx_tag_attr" and ch == "<" and _js_regex_ok(last_tok, ctrl_closed) and (opn := _looks_jsx_open(src, i)):
            stack.append({"kind": "jsx_tag_attr", "tag": opn[0]})
            emit("JSX_OPEN_START", opn[0])
            i = opn[1]
        elif ch.isdigit() or (ch == "." and i + 1 < n and src[i + 1].isdigit()):
            m = RE_NUM.match(src, i)
            emit("NUM", m.group(0))
            i = m.end()
        elif (m := RE_JS_ID.match(src, i)):
            w = m.group(0)
            emit("KW" if w in JS_KW else "ID", w)
            last_ctrl_kw, i = (w if w in JS_CTRL_KW else None), m.end()
        elif ch in "([{":
            stack.append({"kind": {"(": "paren", "[": "bracket", "{": "brace"}[ch], "ctrl": ch == "(" and last_ctrl_kw in JS_CTRL_KW, "jsx_expr": False})
            emit("OP", ch)
            last_ctrl_kw, i = None, i + 1
        elif ch in ")]}":
            if not stack:
                return None
            top = stack[-1]
            if ch == "}" and top["kind"] == "template_expr":
                stack.pop()
                if (seg := _scan_js_tpl(src, i)) is None:
                    return None
                emit("TPL_TAIL" if seg[0] == "END" else "TPL_MID", seg[1])
                i = seg[2]
                continue
            if top["kind"] != {")": "paren", "]": "bracket", "}": "brace"}[ch]:
                return None
            stack.pop()
            if ch == "}" and top.get("jsx_expr"):
                inner = tokens[top["tok_idx"] + 1:]
                if not inner or inner == [("STR", " ")]:
                    tokens = tokens[:top["tok_idx"]] + ([("JSX_TEXT", " ")] if inner else [])
                    last_tok, i = (tokens[-1] if tokens else None), i + 1
                    continue
            emit("OP", ch)
            ctrl_closed, i = bool(top.get("ctrl")), i + 1
        else:
            if not (m := RE_JS_OP.match(src, i)):
                return None
            emit("OP", m.group(0))
            i = m.end()
    return None if stack else _js_post_normalize(tokens)


def js_lexical_equivalent(path, old_text, new_text):
    t1, t2 = js_tokenize_normalized(path, old_text), js_tokenize_normalized(path, new_text)
    return t1 is not None and t1 == t2

def run_ts_ast_equiv(repo_dir, pairs):
    ts_dir = os.path.join(repo_dir, "node_modules", "typescript")
    helper_mjs = os.path.join(os.path.dirname(os.path.abspath(__file__)), "prepush_proof_gate_ts.mjs")
    if not (pairs and os.path.isdir(ts_dir) and os.path.isfile(helper_mjs)):
        return {p["path"]: False for p in pairs}
    with tempfile.TemporaryDirectory() as tmpd:
        payload_path = os.path.join(tmpd, "payload.json")
        with open(payload_path, "w", encoding="utf-8") as fh:
            json.dump({"repo_dir": repo_dir, "pairs": pairs}, fh)
        proc = subprocess.run(["node", helper_mjs, payload_path], capture_output=True, text=True, check=False)
    try:
        results = json.loads(proc.stdout).get("results", {}) if proc.returncode == 0 else {}
    except ValueError:
        results = {}
    return {p["path"]: results.get(p["path"]) is True for p in pairs}

def filter_non_behavioral_uncovered(repo_dir, merge_base, uncovered, modified_same_path):
    candidates = [p for p in uncovered if p in modified_same_path and posixpath.splitext(p.lower())[1] in EQUIV_EXTS]
    if not candidates:
        return uncovered
    blobs = batch_cat_file(repo_dir, [f"{merge_base}:{p}" for p in candidates] + [f"HEAD:{p}" for p in candidates])
    equiv_ok, ts_tier2 = set(), []
    for rel in candidates:
        old_txt, new_txt = blobs.get(f"{merge_base}:{rel}"), blobs.get(f"HEAD:{rel}")
        if old_txt is None or new_txt is None:
            continue
        ext = posixpath.splitext(rel.lower())[1]
        if ext == ".go" and go_equivalent(old_txt, new_txt):
            equiv_ok.add(rel)
        elif ext == ".py" and py_equivalent(old_txt, new_txt):
            equiv_ok.add(rel)
        elif ext in JS_EQUIV_EXTS:
            if js_lexical_equivalent(rel, old_txt, new_txt):
                equiv_ok.add(rel)
            else:
                ts_tier2.append({"path": rel, "old": old_txt, "new": new_txt})
    if ts_tier2:
        equiv_ok.update(rel for rel, ok in run_ts_ast_equiv(repo_dir, ts_tier2).items() if ok)
    return [p for p in uncovered if p not in equiv_ok]
