"""Search-path convergence for v1 baseline function definitions.

pg_dump bakes the source database's literal
``SET search_path TO '$user', 'public'`` into SECURITY DEFINER
functions. The pre-squash migrations instead converged each schema
with ``ALTER FUNCTION ... SET search_path FROM CURRENT``, so
isolated-schema boots resolve the function's own schema while
production (public) keeps the pinned posture.
"""

import re


def converge_search_path(out, code):
    """Strip a literal public-pinned SET search_path from a CREATE
    FUNCTION statement and re-emit the FROM CURRENT convergence.

    ``code`` is the comment/string-blanked twin of ``out`` (same
    length), used to locate the signature without matching prose.
    """
    m = re.search(
        r"\s*SET\s+search_path\s+TO\s+(?:'[^']*'\s*,\s*)*'[^']*'\s*",
        out,
        flags=re.I,
    )
    if not m:
        return out
    sig = re.search(
        r"CREATE\s+OR\s+REPLACE\s+FUNCTION\s+([\w\".]+)\s*\(",
        code,
        flags=re.I,
    )
    if not sig:
        return out
    # Balanced scan for the argument list (types may nest).
    open_paren = code.index("(", sig.start())
    depth, close_paren = 0, len(code)
    for i in range(open_paren, len(code)):
        if code[i] == "(":
            depth += 1
        elif code[i] == ")":
            depth -= 1
            if depth == 0:
                close_paren = i
                break
    argtypes = code[open_paren + 1 : close_paren].strip()
    name = sig.group(1)
    out = out[: m.start()] + "\n    " + out[m.end() :]
    return (
        out.rstrip()
        + f"\nALTER FUNCTION {name}({argtypes}) SET search_path FROM CURRENT;\n"
    )
