"""Find *_proof_test.go files that skip when their DSN is unset (#12585).

A *_proof_test.go that defines a Test func is DSN-gated when it, or a
same-directory *_test.go function it calls (followed transitively):

  (i)  reads an env var whose name or name constant contains DSN through
       os.Getenv or os.LookupEnv, or
  (ii) calls t.Skip, t.Skipf, or t.SkipNow and references any identifier or
       string containing DSN (the DSN may come from a helper such as
       reducerDomainFairnessDSN(), and the skip message need not name it).

Comments are ignored, so a hermetic proof that mentions a DSN in prose stays
out. Files without a Test func stay out: they carry no test to run.
"""

import os
import re
import sys
from collections import defaultdict

DSN_READ = re.compile(r"\b(?:os\.)?(?:Getenv|LookupEnv)\(\s*[^)]*DSN")
SKIP_CALL = re.compile(r"\b\w+\.Skip(?:f|Now)?\(")
DSN_REF = re.compile(r"DSN")
TEST_FUNC = re.compile(r"^func Test\w*\(\s*\w+\s+\*testing\.T\s*\)", re.M)
FUNC_DECL = re.compile(r"^func (?:\([^)]*\)\s*)?(\w+)\s*[\[(]", re.M)
TOP_DECL = re.compile(r"^(?:func|var|const|type|import)\b", re.M)
CALL = re.compile(r"\b(\w+)\s*\(")


def _strip_comments(src: str) -> str:
    """Return src with Go comments blanked, keeping strings and newlines."""
    out = []
    i, n = 0, len(src)
    while i < n:
        ch = src[i]
        if src.startswith("//", i):
            end = src.find("\n", i)
            i = n if end < 0 else end
        elif src.startswith("/*", i):
            end = src.find("*/", i + 2)
            end = n if end < 0 else end + 2
            out.append("\n" * src.count("\n", i, end))
            i = end
        elif ch in "\"'`":
            j = i + 1
            while j < n and src[j] != ch:
                j += 2 if ch != "`" and src[j] == "\\" else 1
            out.append(src[i : j + 1])
            i = j + 1
        else:
            out.append(ch)
            i += 1
    return "".join(out)


def _functions(src: str) -> dict[str, str]:
    """Map each top-level func name in comment-free src to its source span."""
    starts = [m.start() for m in TOP_DECL.finditer(src)] + [len(src)]
    spans: dict[str, str] = {}
    for decl in FUNC_DECL.finditer(src):
        end = next(start for start in starts if start > decl.start())
        spans[decl.group(1)] = spans.get(decl.group(1), "") + src[decl.start() : end]
    return spans


def _gates_directly(body: str) -> bool:
    """Report whether body meets rule (i) or rule (ii)."""
    return bool(DSN_READ.search(body) or (SKIP_CALL.search(body) and DSN_REF.search(body)))


def _gated_helpers(sources: dict[str, str]) -> set[str]:
    """Return func names in one directory that gate directly or transitively."""
    bodies: dict[str, str] = defaultdict(str)
    for src in sources.values():
        for name, body in _functions(src).items():
            bodies[name] += body
    gated = {name for name, body in bodies.items() if _gates_directly(body)}
    calls = {name: set(CALL.findall(body)) & bodies.keys() for name, body in bodies.items()}
    changed = True
    while changed:
        changed = False
        for name, callees in calls.items():
            if name not in gated and callees & gated:
                gated.add(name)
                changed = True
    return gated


def _read(repo_root: str, path: str) -> str | None:
    try:
        with open(os.path.join(repo_root, path)) as handle:
            return _strip_comments(handle.read())
    except OSError:
        return None


def dsn_gated_proofs(repo_root: str, tracked: list[str]) -> list[str]:
    """Return the Test-defining proof files that skip on an unset DSN."""
    by_dir: dict[str, list[str]] = defaultdict(list)
    for path in tracked:
        if path.endswith("_test.go"):
            by_dir[os.path.dirname(path)].append(path)
    found = []
    for paths in by_dir.values():
        proofs = [p for p in paths if p.endswith("_proof_test.go")]
        if not proofs:
            continue
        sources = {p: src for p in paths if (src := _read(repo_root, p)) is not None}
        helpers = None
        for proof in proofs:
            src = sources.get(proof)
            if src is None or not TEST_FUNC.search(src):
                continue
            if _gates_directly(src):
                found.append(proof)
                continue
            if helpers is None:
                helpers = _gated_helpers(sources)
            if set(CALL.findall(src)) & helpers:
                found.append(proof)
    return sorted(found)


def classified_dsn_gated_proofs(repo_root: str, tracked: list[str], rows: set[str]) -> list[str]:
    """Return the DSN-gated proof files, exiting if the ledger lacks a row."""
    found = dsn_gated_proofs(repo_root, tracked)
    missing = [path for path in found if path not in rows]
    if missing:
        sys.exit(f"{len(missing)} unclassified DSN-gated proof test(s), first: {missing[:5]}")
    return found
