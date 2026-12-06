#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Narrow, fail-closed JS/TS Tier 1 lexical equivalence helper for
# scripts/lib/prepush_proof_gate.py.

import posixpath, re

RE_JS_NUM = re.compile(
    r"(?:0[xX][0-9a-fA-F_]+(?:\.[0-9a-fA-F_]*)?(?:[pP][+-]?[0-9_]+)?|"
    r"0[bBoO][0-9_]+|(?:[0-9][0-9_]*(?:\.[0-9_]*)?|\.[0-9_]+)(?:[eE][+-]?[0-9_]+)?)[iIn]?"
)
RE_JS_DIR = re.compile(
    r"^(?://|/\*+)\s*(?:eslint(?:-disable|-enable|-env)?|global|exported)\b"
    r"|(?:^|[\s*/])@(?:ts-|jsx\w*\b|vitest-environment\b|jest-environment\b)"
    r"|///\s*<reference"
    r"|\b(?:istanbul|c8|v8)\s+ignore\b"
    r"|\bnode:coverage\b"
)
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
JS_STMT_START_KW = frozenset(
    "let const var class function if for while do switch try import export".split()
)
JS_EXPR_END_KW = frozenset("true false null this super debugger".split())
JS_CTRL_KW = frozenset("if while for with".split())
JS_NON_CALL_KW = frozenset("catch if while with for switch return throw typeof void delete await yield case".split())
JS_CALL_KW = frozenset("function super import".split())
JS_REGEX_KW = frozenset(
    "return throw case default delete void typeof in instanceof new else do yield await export of".split()
)
JS_REGEX_OPS = frozenset(
    "( [ { , ; : ? = += -= *= /= %= &= |= ^= <<= >>= >>>= &&= ||= ??= **= => "
    "! ~ + - * / % ** << >> >>> < <= > >= == != === !== & | ^ && || ?? ...".split()
)
JS_KW = frozenset(
    "async await break case catch class const continue debugger default delete do else enum export "
    "extends false finally for function if import in instanceof let new null return super "
    "switch this throw true try typeof var void while with yield".split()
)
JS_CTX_KW = frozenset(
    "type of as satisfies abstract declare get set from interface "
    "using readonly override accessor public private protected "
    "out infer is asserts module namespace global".split()
)
TYPE_END_WORDS = frozenset(
    "true false null void this never unknown any string number boolean object symbol bigint".split()
)
TYPE_CONT_OPS = frozenset(("|", "&", "?", ":", "<", ".", "[", "=>", ";", ","))
TYPE_CONT_WORDS = frozenset("extends in as is infer".split())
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
    return (k == "KW" and v in JS_REGEX_KW) or (k == "ID" and v == "of") or (k == "OP" and v in JS_REGEX_OPS)


def _js_can_end_stmt(tok, ctrl_closed):
    k, v = tok
    if k in ("ID", "NUM", "STR", "JSX_STR", "TPL_NOSUB", "TPL_TAIL", "REGEX", "JSX_CLOSE", "JSX_SELF_CLOSE"):
        return True
    if k == "KW":
        return v in JS_EXPR_END_KW
    return k == "OP" and (v in ("]", "}", "++", "--", ">") or (v == ")" and not ctrl_closed))


def _paren_allows_trailing_comma(frame, after_close):
    if frame["has_rest"] or frame["no_trail_comma"]:
        return False
    return frame["callable"] or after_close == ("OP", "=>")


def _js_post_normalize(raw_tokens):
    toks_only = [tok for _, tok in raw_tokens]
    for idx, (k, v) in enumerate(toks_only):
        nxt = toks_only[idx + 1] if idx + 1 < len(toks_only) else None
        if (k, v) == ("OP", "=") and nxt in (None, ("OP", ";"), ("OP", ","), ("OP", ")"), ("OP", "]"), ("OP", "}")):
            return None
        if k == "KW" and v in ("const", "let", "var") and nxt in (None, ("OP", ";"), ("OP", "=")):
            return None
    merged, carry_nl = [], False
    for nl_before, tok in raw_tokens:
        if tok[0] == "JSX_TEXT":
            if not tok[1]:
                carry_nl = carry_nl or nl_before
                continue
            if merged and merged[-1][1][0] == "JSX_TEXT":
                merged[-1] = (merged[-1][0], ("JSX_TEXT", merged[-1][1][1] + tok[1]))
                carry_nl = False
                continue
        merged.append((nl_before or carry_nl, tok))
        carry_nl = False
    out, stack, type_kind, in_annot, stmt_start = [], [], None, False, True
    n = len(merged)
    for idx, (nl_before, tok) in enumerate(merged):
        k, v = tok
        if nl_before and not stack and (type_kind or in_annot) and idx > 0:
            prev_raw = merged[idx - 1][1]
            prev_can_end = (
                prev_raw[0] in ("ID", "NUM", "STR", "JSX_STR", "TPL_NOSUB", "TPL_TAIL")
                or (prev_raw[0] == "KW" and prev_raw[1] in TYPE_END_WORDS)
                or prev_raw in (("OP", ")"), ("OP", "]"), ("OP", "}"), ("OP", ">"))
            )
            cur_is_cont = (k == "OP" and v in TYPE_CONT_OPS) or (k in ("KW", "ID") and v in TYPE_CONT_WORDS)
            if prev_can_end and not cur_is_cont:
                type_kind, in_annot, stmt_start = None, False, True
        prev, nxt = (out[-1] if out else None), (merged[idx + 1][1] if idx + 1 < n else None)
        if (k, v) == ("OP", ",") and nxt in (("OP", ")"), ("OP", "]"), ("OP", "}")) and prev not in (None, ("OP", ","), ("OP", "("), ("OP", "["), ("OP", "{")):
            if stack and stack[-1]["ch"] == {"}": "{", "]": "[", ")": "("}[nxt[1]]:
                top = stack[-1]
                after_close = merged[idx + 2][1] if idx + 2 < n else None
                if (nxt[1] != ")" and not top["has_rest"]) or (nxt[1] == ")" and _paren_allows_trailing_comma(top, after_close)):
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
        if (k, v) == ("OP", "...") and stack:
            stack[-1]["has_rest"] = True
        if not stack and k == "KW" and v in ("const", "let", "var", "function", "class", "import", "export"):
            type_kind = None
        if k in ("KW", "ID") and v in ("type", "interface") and stmt_start:
            type_kind = v
        if k == "OP" and v == ":" and not type_kind and (any(f["kind"] in ("(", "interface") for f in stack) or not stack) and prev not in (None, ("OP", "?")) and prev[0] in ("ID", "OP"):
            in_annot = True
        if k == "OP" and v in ("(", "[", "{"):
            no_trail = (v == "(" and prev is not None and prev[0] == "KW" and prev[1] in JS_NON_CALL_KW)
            callable_open = (
                v == "(" and prev is not None and (
                    prev[0] == "ID"
                    or (prev[0] == "KW" and prev[1] in JS_CALL_KW)
                    or prev in (("OP", ")"), ("OP", "]"), ("OP", ">"), ("OP", "*"))
                )
            )
            stack.append({"ch": v, "kind": "interface" if (v == "{" and type_kind == "interface") else v, "no_trail_comma": no_trail, "callable": callable_open, "has_rest": False})
        elif k == "OP" and v in (")", "]", "}"):
            if stack:
                stack.pop()
            if v == "}" and type_kind == "interface" and not stack:
                type_kind = None
            if v == ")":
                in_annot = False
        elif k == "OP" and v in (";", ",", "=") and (not stack or stack[-1]["ch"] == "("):
            if v == ";":
                type_kind = None
            in_annot = False
        stmt_start = (k == "OP" and v in (";", "{", "}")) or k == "ASI_NL" or (stmt_start and k in ("KW", "ID") and v in ("export", "declare"))
        out.append(tok)
    return out


def js_tokenize_normalized(path, src):
    is_jsx = posixpath.splitext(path.lower())[1] in (".tsx", ".jsx")
    tokens, stack, n, i = [], [], len(src), 0
    pending_nl, last_tok, ctrl_closed, last_ctrl_kw = False, None, False, None

    def emit(kind, val):
        nonlocal pending_nl, last_tok, ctrl_closed
        had_nl = pending_nl and last_tok is not None
        if had_nl and (
            (last_tok[0] == "KW" and last_tok[1] in JS_ASI_KW)
            or (kind, val) == ("OP", "=>")
            or (last_tok[0] in ("KW", "ID") and last_tok[1] in JS_CTX_KW)
            or (kind in ("KW", "ID") and val in JS_CTX_KW)
            or ((kind, val) in (("OP", "++"), ("OP", "--")) and (
                last_tok[0] in ("ID", "NUM", "STR", "JSX_STR") or last_tok in (("OP", ")"), ("OP", "]"))
            ))
            or (kind == "KW" and val in JS_STMT_START_KW and _js_can_end_stmt(last_tok, ctrl_closed))
        ):
            tokens.append((False, ("ASI_NL", "\n")))
            had_nl = False
        pending_nl, last_tok, ctrl_closed = False, (kind, val), False
        tokens.append((had_nl, last_tok))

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
                    tokens.append((False, ("JSX_TEXT", norm)))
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
                tokens.append((False, ("DIRECTIVE", c)))
            i = j
        elif src.startswith("/*", i):
            if (end := src.find("*/", i + 2)) == -1:
                return None
            if RE_JS_DIR.search(c := src[i:end + 2].strip()):
                tokens.append((False, ("DIRECTIVE", c)))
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
                if (j := src.find(ch, i + 1)) == -1:
                    return None
                emit("JSX_STR", src[i:j + 1])
                i = j + 1
            else:
                if not (m := (RE_JS_DQ if ch == '"' else RE_JS_SQ).match(src, i)):
                    return None
                emit("STR", _decode_js_str(m.group(0)))
                i = m.end()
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
            m = RE_JS_NUM.match(src, i)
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
                inner = [t for _, t in tokens[top["tok_idx"] + 1:]]
                if not inner or inner == [("STR", " ")]:
                    tokens = tokens[:top["tok_idx"]] + ([(False, ("JSX_TEXT", " "))] if inner else [])
                    last_tok, i = (tokens[-1][1] if tokens else None), i + 1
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
