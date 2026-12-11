"""Cross-check non_dsn_proofs entries for a DSN gate (#12585).

This is a cross-check, not the enumeration. live_tests_proof_enum.py holds
every *_proof_test.go to exactly one of a ledger row or a non_dsn_proofs
entry (arbiter ruling RE:12585-arb-design, recorded on #12585), and fails an
entry this module flags. The matching is frozen as of that ruling: it has
the known limits listed below, so a file it does not flag is not proven
hermetic. #12600 tracks the runtime check from Go test events.

A *_proof_test.go that defines a Test func is DSN-gated when its own source,
or a function it calls (followed transitively), meets one of two rules:

  (i)  it reads an env var through os.Getenv or os.LookupEnv whose argument
       names DSN: a literal or identifier containing DSN, a nested expression
       such as advEnvPrefix()+"_DSN", or a const, var, or := name whose
       string value contains DSN (envName = "ESHU_X_PROOF_DSN"), in the same
       directory or, qualified, in an imported package, or a name built by a
       "+" chain of string literals and names, parenthesized or split across
       lines ("ESHU_X_PROOF_" + "DSN", prefix + suffixConst), or
  (ii) it calls t.Skip, t.Skipf, or t.SkipNow and references any identifier or
       string containing DSN (the DSN may come from a helper such as
       reducerDomainFairnessDSN(), and the skip message need not name it).

Calls are followed into every .go file of the proof's own directory (test and
non-test helpers alike) and, through `alias.Func(` calls, into the non-test
files of repo-internal imported packages (github.com/eshu-hq/eshu/... import
paths resolved through the tracked go.mod files), for example
postgresproof.DeferredPartitionProofDSN(t), which reads the DSN and skips
inside go/internal/testutil/postgresproof. Comments are ignored, so a hermetic
proof that mentions a DSN in prose stays out. Files without a Test func stay
out: they carry no test to run.

Known limits, matched by regex rather than type checking:

  * An env name with no DSN anywhere (ESHU_X_POSTGRES_URL, a computed name
    whose parts never spell DSN) is not seen. The ruling scope is DSN-gated.
  * A name is resolved only when its value is a "+" chain. Literals in the
    chain are joined, so "ESHU_X_PROOF_D" + "SN" is seen. A chain operand
    that is a same-directory name resolves through that name's own chain; an
    operand that is a call or a name from another package contributes nothing,
    so a DSN spelled only across such an operand is not seen. A name built by
    fmt.Sprintf or strings.Join is not seen either.
  * A func whose body only mentions Getenv("..._DSN") inside a raw string
    still counts as gated: raw-string contents are blanked to find where a
    func ends, but not when scanning the func's body for DSN reads.
  * A DSN env name passed as an argument to a helper that skips without
    naming DSN itself is not seen.
  * Method calls on values returned from another package are not followed;
    the call that produced the value is. Dot and blank imports are not
    followed.

Limits found in the third review round, kept rather than fixed:

  * Only `name(` and `alias.Name(` calls are followed. A function value
    passed to t.Run (t.Run("pg", runAgainstPostgres)), a func literal held in
    a var, and a generic call with type arguments (openProof[string](t)) are
    not.
  * An env read in a package-level var initializer or in init() is not tied
    to any Test func, and a TestMain that exits before m.Run is not seen.
  * A name that only aliases another name (const proofEnv = baseEnv) on a
    line with neither DSN nor "+" is not resolved.

Limit found in the adversarial review of the enumeration (#12585):

  * A declared file behind a build tag that no CI job sets never compiles, so
    this cross-check cannot see it. #12600's runtime check covers it.
  * The cross-check selects files by the lowercase _proof_test.go suffix,
    while the enumeration in live_tests_proof_enum.py matches it without
    regard to case. A declared zz_Proof_test.go is enumerated but not
    cross-checked.
"""

import os
import re
import sys
from collections import defaultdict
from functools import lru_cache

MODULE_PREFIX = "github.com/eshu-hq/eshu"
MAX_NODES = 50000

ENV_CALL = re.compile(r"\b(?:os\.)?(?:Getenv|LookupEnv)\(")
SKIP_CALL = re.compile(r"\b\w+\.Skip(?:f|Now)?\(")
DSN_REF = re.compile(r"DSN")
TEST_FUNC = re.compile(r"^func Test\w*\(\s*\w+\s+\*testing\.T\s*,?\s*\)", re.M)
FUNC_DECL = re.compile(r"^func (?:\([^)]*\)\s*)?(\w+)\s*[\[(]", re.M)
TOP_DECL = re.compile(r"^(?:func|var|const|type|import)\b", re.M)
CALL = re.compile(r"\b(\w+)\s*\(")
QUALIFIED_CALL = re.compile(r"\b(\w+)\.(\w+)\s*\(")
TOKEN = re.compile(r"\b\w+(?:\.\w+)?")
PACKAGE = re.compile(r"^package\s+(\w+)", re.M)
IMPORT_BLOCK = re.compile(r"^import\s*\((.*?)^\)", re.M | re.S)
IMPORT_ONE = re.compile(r'^import\s+((?:\w+|\.|_)\s+)?"([^"]+)"', re.M)
IMPORT_SPEC = re.compile(r'^\s*((?:\w+|\.|_)\s+)?"([^"]+)"', re.M)
LEXEME = re.compile(r'//[^\n]*|/\*.*?(?:\*/|\Z)|"(?:\\.|[^"\\\n])*"?|\'(?:\\.|[^\'\\\n])*\'?|`[^`]*`?', re.S)
DSN_HEAD = re.compile(r"\b(\w+)(?:\s+([\w.*\[\]]+))?\s*:?=(?!=)\s*")
CHAIN_LINE = re.compile(r"^[^\n]*(?:DSN|\+)[^\n]*", re.M)
OPERAND_STRING = re.compile(r'"((?:\\.|[^"\\\n])*)"|`([^`]*)`')
OPERAND_NAME = re.compile(r"[A-Za-z_]\w*(?:\.\w+)*")


def _strip_comments(src: str) -> str:
    """Return src with Go comments blanked, keeping strings and newlines."""

    def keep(match: re.Match[str]) -> str:
        text = match.group(0)
        if text.startswith("//"):
            return ""
        if text.startswith("/*"):
            return "\n" * text.count("\n")
        return text

    return LEXEME.sub(keep, src)


def _blank_raw(src: str) -> str:
    """Return src with raw-string contents blanked, keeping length and newlines.

    A raw string can hold a whole Go file: a line starting `func` inside it is
    not a declaration. Scans for declarations and Test funcs run on this view.
    """

    def blank(match: re.Match[str]) -> str:
        text = match.group(0)
        return re.sub(r"[^\n]", " ", text) if text.startswith("`") else text

    return LEXEME.sub(blank, src) if "`" in src else src


@lru_cache(maxsize=None)
def _functions(src: str) -> dict[str, str]:
    """Map each top-level func name in comment-free src to its source span."""
    scan = _blank_raw(src)
    starts = [m.start() for m in TOP_DECL.finditer(scan)] + [len(src)]
    spans: dict[str, str] = {}
    for decl in FUNC_DECL.finditer(scan):
        end = next(start for start in starts if start > decl.start())
        spans[decl.group(1)] = spans.get(decl.group(1), "") + src[decl.start() : end]
    return spans


def _operands(src: str, pos: int) -> list[tuple[str, str]]:
    """Parse the "+" chain that starts at src[pos] into (kind, text) operands.

    kind is "lit" for a string literal (text is its contents), "name" for an
    identifier (text is the name), and "other" for a call, which cannot be
    resolved. Parentheses around operands are skipped and a chain may continue
    on the line after a trailing "+".
    """
    operands: list[tuple[str, str]] = []
    n = len(src)
    while True:
        while pos < n and src[pos] in " \t(":
            pos += 1
        if (lit := OPERAND_STRING.match(src, pos)) is not None:
            operands.append(("lit", lit.group(1) if lit.group(1) is not None else lit.group(2)))
            pos = lit.end()
        elif (name := OPERAND_NAME.match(src, pos)) is not None:
            pos = name.end()
            if pos < n and src[pos] == "(":
                pos += len(_call_args(src, pos + 1)) + 2
                operands.append(("other", ""))
            else:
                operands.append(("name", name.group(0)))
        else:
            break
        while pos < n and src[pos] in " \t)":
            pos += 1
        if not src.startswith("+", pos) or src.startswith(("++", "+="), pos):
            break
        pos += 1
        while pos < n and src[pos] in " \t\r\n(":
            pos += 1
    return operands


@lru_cache(maxsize=None)
def _dsn_assignments(src: str) -> dict[str, list[list[tuple[str, str]]]]:
    """Map each assigned name to its "+" chains that could spell DSN.

    Only lines that hold DSN or a "+" are read: a chain needs a "+", and a lone
    literal needs DSN. A chain is kept when it joins operands or names DSN.
    """
    found: dict[str, list[list[tuple[str, str]]]] = defaultdict(list)
    for line in CHAIN_LINE.finditer(src):
        for head in DSN_HEAD.finditer(src, line.start(), line.end()):
            chain = _operands(src, head.end())
            if len(chain) > 1 or any(kind == "name" or (kind == "lit" and "DSN" in text) for kind, text in chain):
                name, typed = head.group(1), head.group(2)
                found[typed if name in ("const", "var") and typed else name].append(chain)
    return found


def _dsn_valued(assignments: dict[str, list[list[tuple[str, str]]]]) -> set[str]:
    """Return the names whose chain joins into text naming DSN, to a fixpoint."""
    names: set[str] = set()
    changed = True
    while changed:
        changed = False
        for name, chains in assignments.items():
            if name in names:
                continue
            for chain in chains:
                # Unresolved operands become a NUL gap so "D" + f() + "SN" never joins.
                text = "".join(t if k == "lit" else "\0" for k, t in chain if k != "name" or t not in names)
                if "DSN" in text or any(k == "name" and t in names for k, t in chain):
                    names.add(name)
                    changed = True
                    break
    return names


def _call_args(body: str, open_paren: int) -> str:
    """Return the text between body[open_paren - 1] == '(' and its match."""
    depth, i, n = 1, open_paren, len(body)
    while i < n and depth:
        ch = body[i]
        if ch in "\"'`":
            j = i + 1
            while j < n and body[j] != ch:
                j += 2 if ch != "`" and body[j] == "\\" else 1
            i = j
        elif ch == "(":
            depth += 1
        elif ch == ")":
            depth -= 1
        i += 1
    return body[open_paren : i - 1]


def _imports(src: str) -> list[tuple[str | None, str]]:
    """Return (alias or None, import path) pairs declared in src."""
    specs = [(m.group(1), m.group(2)) for m in IMPORT_ONE.finditer(src)]
    for block in IMPORT_BLOCK.finditer(src):
        specs.extend((m.group(1), m.group(2)) for m in IMPORT_SPEC.finditer(block.group(1)))
    return [((alias or "").strip() or None, path) for alias, path in specs]


class _Package:
    """One directory's indexed functions, as seen from inside or outside."""

    def __init__(self, sources: dict[str, str]) -> None:
        self.bodies: dict[str, list[tuple[str, str]]] = defaultdict(list)
        self.dsn_names: set[str] = set()
        self.name = ""
        assignments: dict[str, list[list[tuple[str, str]]]] = defaultdict(list)
        for path, src in sources.items():
            if not self.name and not path.endswith("_test.go") and (pkg := PACKAGE.search(src)):
                self.name = pkg.group(1)
            for name, chains in _dsn_assignments(src).items():
                assignments[name].extend(chains)
            for func, body in _functions(src).items():
                self.bodies[func].append((body, path))
        self.dsn_names = _dsn_valued(assignments)


class _Graph:
    """Lazily indexed call graph over repo-internal Go packages."""

    def __init__(self, repo_root: str, tracked: list[str]) -> None:
        self.repo_root = repo_root
        self.go_by_dir: dict[str, list[str]] = defaultdict(list)
        for path in tracked:
            if path.endswith(".go"):
                self.go_by_dir[os.path.dirname(path)].append(path)
        self.modules: dict[str, str] = {}
        for path in tracked:
            if os.path.basename(path) == "go.mod" and (src := self._raw(path)):
                module = re.search(r"^module\s+(\S+)", src, re.M)
                if module and module.group(1).startswith(MODULE_PREFIX):
                    self.modules[module.group(1)] = os.path.dirname(path)
        self.sources: dict[str, str | None] = {}
        self.packages: dict[tuple[str, bool], _Package] = {}
        self.file_aliases: dict[str, dict[str, tuple[str, bool]]] = {}

    def _raw(self, path: str) -> str | None:
        try:
            with open(os.path.join(self.repo_root, path)) as handle:
                return handle.read()
        except OSError:
            return None

    def source(self, path: str) -> str | None:
        """Return the comment-free source of a tracked file, cached."""
        if path not in self.sources:
            raw = self._raw(path)
            self.sources[path] = None if raw is None else _strip_comments(raw)
        return self.sources[path]

    def package(self, directory: str, inside: bool) -> _Package:
        """Index a directory: every .go file from inside, non-test from outside."""
        key = (directory, inside)
        if key not in self.packages:
            paths = [p for p in self.go_by_dir.get(directory, []) if inside or not p.endswith("_test.go")]
            sources = {p: src for p in paths if (src := self.source(p)) is not None}
            self.packages[key] = _Package(sources)
        return self.packages[key]

    def _resolve(self, import_path: str) -> str | None:
        best = max((m for m in self.modules if import_path == m or import_path.startswith(m + "/")), key=len, default=None)
        if best is None:
            return None
        directory = os.path.normpath(os.path.join(self.modules[best], import_path[len(best) :].lstrip("/")))
        return directory if directory in self.go_by_dir else None

    def aliases(self, path: str) -> dict[str, tuple[str, bool]]:
        """Map each repo-internal import alias in a file to its package key."""
        if path not in self.file_aliases:
            mapping: dict[str, tuple[str, bool]] = {}
            for alias, import_path in _imports(self.source(path) or ""):
                directory = self._resolve(import_path)
                if directory is None or alias in (".", "_"):
                    continue
                name = alias or self.package(directory, False).name or import_path.rsplit("/", 1)[-1]
                mapping[name] = (directory, False)
            self.file_aliases[path] = mapping
        return self.file_aliases[path]

    def _dsn_names(self, key: tuple[str, bool], path: str) -> set[str]:
        names = set(self.package(*key).dsn_names)
        for alias, target in self.aliases(path).items():
            names.update(f"{alias}.{name}" for name in self.package(*target).dsn_names)
        return names

    def gates_directly(self, body: str, key: tuple[str, bool], path: str) -> bool:
        """Report whether body meets rule (i) or rule (ii)."""
        if SKIP_CALL.search(body) and DSN_REF.search(body):
            return True
        names = None
        for call in ENV_CALL.finditer(body):
            args = _call_args(body, call.end())
            if DSN_REF.search(args):
                return True
            names = self._dsn_names(key, path) if names is None else names
            if any(token in names for token in TOKEN.findall(args)):
                return True
        return False

    def callees(self, body: str, key: tuple[str, bool], path: str) -> set[tuple[str, bool, str]]:
        """Return the indexed functions a body may call."""
        local = self.package(*key).bodies
        found = {(key[0], key[1], name) for name in CALL.findall(body) if name in local}
        aliases = self.aliases(path)
        for alias, name in QUALIFIED_CALL.findall(body):
            target = aliases.get(alias)
            if target is not None and name in self.package(*target).bodies:
                found.add((target[0], target[1], name))
        return found


def _gated_nodes(graph: _Graph, roots: set[tuple[str, bool, str]]) -> set[tuple[str, bool, str]]:
    """Return the functions reachable from roots that gate directly or transitively."""
    calls: dict[tuple[str, bool, str], set[tuple[str, bool, str]]] = {}
    gated: set[tuple[str, bool, str]] = set()
    pending = sorted(roots)
    while pending:
        node = pending.pop()
        if node in calls:
            continue
        if len(calls) >= MAX_NODES:
            sys.exit(f"DSN proof call graph exceeded {MAX_NODES} functions; raise MAX_NODES deliberately")
        key = (node[0], node[1])
        calls[node] = set()
        for body, path in graph.package(*key).bodies[node[2]]:
            if graph.gates_directly(body, key, path):
                gated.add(node)
            calls[node] |= graph.callees(body, key, path)
        pending.extend(calls[node] - calls.keys())
    changed = True
    while changed:
        changed = False
        for name, callees in calls.items():
            if name not in gated and callees & gated:
                gated.add(name)
                changed = True
    return gated


def dsn_gated_proofs(repo_root: str, tracked: list[str]) -> list[str]:
    """Return the Test-defining proof files that skip on an unset DSN."""
    graph = _Graph(repo_root, tracked)
    candidates: dict[str, set[tuple[str, bool, str]]] = {}
    found = []
    for proof in sorted(p for p in tracked if p.endswith("_proof_test.go")):
        src = graph.source(proof)
        if src is None or not TEST_FUNC.search(_blank_raw(src)):
            continue
        key = (os.path.dirname(proof), True)
        if graph.gates_directly(src, key, proof):
            found.append(proof)
        else:
            candidates[proof] = graph.callees(src, key, proof)
    roots = set().union(*candidates.values()) if candidates else set()
    gated = _gated_nodes(graph, roots)
    found.extend(proof for proof, callees in candidates.items() if callees & gated)
    return sorted(found)

