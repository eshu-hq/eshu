#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Seeded RED/GREEN tests for scripts/verify/audit-agents-invariants.py.

Every case builds a throwaway git repository (agents_audit/testkit.py) that
holds a small AGENTS.md corpus, a hand-written package graph, and annotation
files, then asserts the exit code and message of the audit. No Go build,
database, or network.
"""

from __future__ import annotations

import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(os.path.dirname(HERE), "lib"))

from agents_audit import classify, corpus, exceptions, graph, ledger, shared, validate  # noqa: E402
from agents_audit.testkit import (  # noqa: E402
    BAN_PARENT, BAN_SIBLING, EXCEPTIONS, FAILURES, GRAPH, IMPORTS, LEDGER, REPEATED, TIER,
    check, cluster, drop_first, fixture, git, mutate, prefix_first, read, rows, run, set_disposition, write,
)


def parser_cases() -> None:
    blocks = corpus.parse_blocks("# H\n\npara one\ncontinued\n- item\n  wrapped\n2. next\n")
    check("parser splits paragraphs and list items",
          [b for _, b in blocks] == ["para one continued", "- item wrapped", "2. next"], str(blocks))
    check("parser records the first line", [n for n, _ in blocks] == [3, 5, 7], str(blocks))
    check("important is not an import word", not corpus.is_import_block("This is important."))
    check("dependency is an import word", corpus.is_import_block("A Go dependency."))


def grammar_cases() -> None:
    here = "go/internal/a/b"
    got = classify.parse("from:@parent @siblings ; go/internal/x transitive tests", here)
    check("from: names the importer and ; separates clauses",
          got == [("go/internal/a", "go/internal/a/...!go/internal/a!go/internal/a/b/...", ()),
                  (here, "go/internal/x", ("tests", "transitive"))], str(got))
    got = classify.parse("from:internal/...,!self from:cmd/x self", here)
    check("from: takes exclusions and repeats",
          got == [("go/internal/...!go/internal/a/b", here, ()), ("go/cmd/x", here, ())], str(got))
    got = classify.parse("from:@children/c self/d", here)
    check("self/ and @children/ name a subpackage", got == [(here + "/c", here + "/d", ())], str(got))
    got = classify.parse("@parent/shared", here)
    check("@parent/ names a sibling", got == [(here, "go/internal/a/shared", ())], str(got))
    got = classify.parse("any !std:strings", here)
    check("exclusions apply to the target", got == [(here, "any!std:strings", ())], str(got))
    check("/+ covers only packages below an external root",
          classify.selected("ext:x.dev/m/sub", "ext:x.dev/m/+") and not classify.selected("ext:x.dev/m", "ext:x.dev/m/+"))
    check("any covers the standard library", classify.selected("std:fmt", "any!std:strings"))
    check("nonstd skips the standard library", not classify.selected("std:fmt", "nonstd"))
    head = graph.Graph(".", {"go/m": {"go/n"}, "go/n": {"go/o"}, "go/o": set(), "go/t": set()},
                       {"go/t": {"go/o"}}, {})
    check("a direct ban ignores an indirect import",
          classify.evaluate("go/m", "go/o", (), head, {}).disposition == classify.GOTEST)
    check("a transitive ban sees an indirect import",
          classify.evaluate("go/m", "go/o", ("transitive",), head, {}).disposition == "violated")
    check("a test import passes a production ban",
          classify.evaluate("go/t", "go/o", (), head, {}).test == "imports")
    check("a test import violates a tests ban",
          classify.evaluate("go/t", "go/o", ("tests",), head, {}).disposition == "violated")
    check("a testonly ban ignores a production import",
          classify.evaluate("go/m", "go/n", ("testonly",), head, {}).disposition == classify.GOTEST)
    check("a testonly ban sees a test import",
          classify.evaluate("go/t", "go/o", ("testonly",), head, {}).disposition == "violated")


def byte_cases(root: str, rev: str) -> None:
    """Edits that leave the parsed rows equal still fail: the ledger is generated."""
    def reverse(text: str) -> str:
        head = [line for line in text.split("\n") if line.startswith("#")]
        body = [line for line in text.split("\n") if line and not line.startswith("#")]
        return "\n".join(head + body[::-1]) + "\n"

    for name, edit in (
        # Python splitlines() ends the comment at \r and keeps the row; Go's
        # split on \n sees one comment line and drops the ban.
        ("a '#\\r' prefix hides a row from Go", lambda t: prefix_first(t, "import", "#\r")),
        ("a '#\\x0c' prefix hides a row from Go", lambda t: prefix_first(t, "import", "#\x0c")),
        ("CRLF line endings", lambda t: t.replace("\n", "\r\n")),
        ("an added comment line", lambda t: t + "# hand note\n"),
        ("reversed row order", reverse),
    ):
        mutate(root, rev, f"mutant: {name}", edit, "differs from --write output")


def reason_cases() -> None:
    """A disposition that drops a rule from enforcement must say why."""
    rule = "- Do not import the root `query` package from here."
    block = corpus.Block("go/a/AGENTS.md", 1, rule, "")

    def errors(kind: str, value: str, detail: str) -> list[str]:
        row = ledger.Row(kind, "x", "go/a/AGENTS.md", "1", "go/a", "-", "-", "-", value, detail, "text")
        return validate.validate(HERE, [row], [block], {})

    for quote in ("o", " ", "  root  "):
        got = errors("import", "not-a-ban", quote)
        check(f"not-a-ban quote {quote!r} is too short", any("quote" in e for e in got), str(got))
    got = errors("import", "not-a-ban", "Do not import the root `query`")
    check("a not-a-ban quote of the rule passes", not got, str(got))
    got = errors("cluster", "vacated", "removed assertion that read a deleted file")
    check("vacated is refused on a cluster row", any("vacated" in e for e in got), str(got))
    got = errors("assertion", "vacated", "schema literal pin; README.md and doc.go stay pinned")
    check("vacated is kept on an assertion row", not got, str(got))
    got = errors("assertion", "vacated", "")
    check("a vacated assertion needs a reason", any("reason" in e for e in got), str(got))
    got = errors("cluster", "compiler", "")
    check("compiler needs a reason", any("reason" in e for e in got), str(got))
    got = errors("cluster", "compiler", "Go rejects a method declared outside its package")
    check("compiler with a reason passes", not got, str(got))


def summary_row_cases() -> None:
    """A cluster row that summarises import rows carries no quote of its own."""
    for value in ("not-a-ban", "no-enumerable-target"):
        row = ledger.Row("cluster", "x", "go/a/AGENTS.md", "1", "5 files", "-", "-", "-", value,
                         "import-shaped: 3 blocks, see import rows", "text")
        got = validate.validate(HERE, [row], [], {})
        check(f"import-shaped cluster {value} defers to its import rows", not got, str(got))


def depguard_cases(root: str, rev: str) -> None:
    write(root, "go/.golangci.yml",
          "linters:\n  settings:\n    depguard:\n      rules:\n        no-beta:\n"
          "          files:\n            - \"**/internal/store/**\"\n"
          "          deny:\n            - pkg: example.invalid/beta\n")
    notes = [f"{corpus.block_id(BAN_PARENT)}\tban\t@parent"]
    write(root, IMPORTS, "\n".join(notes + [
        f"{corpus.block_id(BAN_SIBLING)}\tdepguard\tno-beta ext:example.invalid/beta"]) + "\n")
    run(root, rev, "--write")
    code, out = run(root, rev)
    check("a file-scoped ban may cite the depguard rule that denies its target",
          code == 0 and "depguard:no-beta" in read(root, LEDGER), out)
    write(root, IMPORTS, "\n".join(notes + [
        f"{corpus.block_id(BAN_SIBLING)}\tdepguard\tno-beta ext:example.invalid/other"]) + "\n")
    code, out = run(root, rev)
    check("a cited depguard rule must deny the target", code == 2 and "does not deny" in out, out)


def member_cases() -> None:
    """A rule's wording variants outside its cluster are members by phrase."""
    five = [corpus.Block(f"go/internal/s/p{n}/AGENTS.md", 1, REPEATED, "") for n in range(5)]
    variant = corpus.Block("go/internal/s/odd/AGENTS.md", 3,
                           "- Do not register tools through `init` functions (not even one).", "")
    other = corpus.Block("go/internal/s/far/AGENTS.md", 3, "- Unrelated.", "")
    key = cluster(REPEATED)
    note = {key: ("gate:" + ledger.GATE_ID, "Do not register tools through `init` functions")}
    got = ledger.cluster_rows(five + [variant, other], note, [])
    members = sorted(r.subject.rsplit("/", 1)[1] for r in got if r.kind == "member")
    check("a member phrase adds wording variants", members == ["odd", "p0", "p1", "p2", "p3", "p4"], str(members))
    try:
        ledger.cluster_rows(five, {key: ("gate:" + ledger.GATE_ID, "text of another rule")}, [])
        check("a member phrase must be part of the rule", False)
    except ValueError:
        check("a member phrase must be part of the rule", True)


def scope_cases() -> None:
    head = graph.Graph(".", {"go/t": set(), "go/o": set()}, {"go/t": {"go/o"}}, {}, {"go/t": {"go/o"}})
    check("hits separate same-package and external test imports",
          classify.hits("go/t", "go/o", ("tests",), head) == [("go/t", "go/o", "test"), ("go/t", "go/o", "xtest")])
    got = classify.evaluate("go/t", "go/o", ("tests",), head, {}, frozenset({("go/t", "go/o", "xtest")}))
    check("an exception covers only its scope", got.disposition == "violated", str(got))


def exemption_cases(root: str, rev: str) -> None:
    """A file-scoped ban needs its violating files to be the rule's exempt files."""
    rule = ("linters:\n  settings:\n    depguard:\n      rules:\n        no-beta:\n"
            "          files:\n            - \"**/internal/store/**\"\n{}"
            "          deny:\n            - pkg: example.invalid/beta\n")
    write(root, "go/internal/store/alpha/x.go", 'package alpha\n\nimport _ "example.invalid/beta/v2"\n')
    write(root, IMPORTS, "\n".join([
        f"{corpus.block_id(BAN_PARENT)}\tban\t@parent",
        f"{corpus.block_id(BAN_SIBLING)}\tdepguard\tno-beta ext:example.invalid/beta ; go/internal/store/beta",
    ]) + "\n")
    write(root, "go/.golangci.yml", rule.format(""))
    code, out = run(root, rev, "--write")
    check("an importing file the rule does not exempt is refused", code == 2 and "exempt" in out, out)
    write(root, "go/.golangci.yml", rule.format('            - "!**/internal/store/alpha/x.go"\n'))
    run(root, rev, "--write")
    code, out = run(root, rev)
    got = {(r[5], r[8], r[9]) for r in rows(read(root, LEDGER)) if r[0] == "import"}
    check("the file-scoped row records the exempt files",
          code == 0 and ("ext:example.invalid/beta", "depguard:no-beta", "file-scoped ban; exempt: x.go") in got,
          out + str(got))
    check("a depguard annotation keeps its other bans",
          any(t == "go/internal/store/beta" and d == classify.GOTEST for t, d, _ in got), str(got))


def exception_cases(root: str, first: str) -> None:
    """An exception needs evidence from before the corpus revision.

    The fixture's corpus revision is a later commit than its first, so an
    import committed in between is history the removed rules were written over.
    """
    block = corpus.block_id(BAN_SIBLING)
    write(root, "go/internal/store/alpha/a.go", 'package alpha\n\nimport _ "go/internal/store/beta"\n')
    git(root, "add", "go/internal/store/alpha/a.go")
    git(root, "commit", "-qm", "import beta")
    sha = git(root, "rev-parse", "HEAD")
    git(root, "commit", "-q", "--allow-empty", "-m", "corpus revision")
    rev = git(root, "rev-parse", "HEAD")
    broken = dict(GRAPH, **{"go/internal/store/alpha": {"imports": ["go/internal/store/beta"]}})
    write(root, "graph.json", json.dumps(broken))

    def grant(basis: str = "birth", evidence: str = f"{sha}:go/internal/store/alpha/a.go",
              issue: str = "-", scope: str = "prod") -> None:
        write(root, EXCEPTIONS, "\t".join(
            [block, "go/internal/store/alpha", "go/internal/store/beta", scope, basis, evidence, issue]) + "\n")

    def expect(name: str, want_code: int, want: str) -> None:
        run(root, rev, "--write")
        code, out = run(root, rev)
        check(name, code == want_code and want in out, out)

    expect("a violating pair with no exception fails", 1, "violated")
    grant()
    expect("an excepted pair passes", 0, "0 finding(s)")
    got = [r for r in rows(read(root, LEDGER)) if r[0] == "import" and r[5] == "go/internal/store/beta"]
    check("an excepted ban stays an enforced row",
          [(r[6], r[8]) for r in got] == [("excepted", classify.GOTEST)], str(got))
    grant(evidence=f"{rev}:go/internal/store/alpha/AGENTS.md")
    expect("evidence must hold the import", 1, "does not hold the import")
    grant(evidence=f"{first}:go/internal/store/alpha/a.go")
    expect("evidence must exist at its commit", 1, "does not hold the import")
    grant(evidence=f"{'0' * 40}:go/internal/store/alpha/a.go")
    expect("evidence must name a commit", 1, "not an ancestor")
    grant(evidence="--all:go/internal/store/alpha/a.go")
    expect("evidence must name a commit id", 1, "not an ancestor")
    write(root, "go/internal/store/alpha/zz_probe.go", 'package alpha\n\nimport _ "go/internal/store/beta"\n')
    git(root, "add", "go/internal/store/alpha/zz_probe.go")
    git(root, "commit", "-qm", "a later import")
    later = git(root, "rev-parse", "HEAD")
    grant(basis="later", evidence=f"{later}:go/internal/store/alpha/zz_probe.go")
    expect("evidence committed after the corpus revision fails", 1, "not an ancestor")
    grant(basis="stale")
    expect("a basis outside the four fails", 1, "basis")
    grant(basis="drift")
    expect("a drift row needs an issue", 1, "issue")
    grant(basis="drift", issue="ISSUE_TELEMETRY_LEAF")
    expect("an issue name in place of a number fails", 1, "issue number")
    grant(basis="drift", issue="#1")
    expect("a numbered issue passes", 0, "0 finding(s)")
    grant(scope="test")
    expect("an exception of another scope does not match", 1, "matches no import")
    grant()
    write(root, "graph.json", json.dumps(GRAPH))
    expect("an exception that matches no import fails", 1, "matches no import")


def shared_cases(root: str, rev: str) -> None:
    """A shared-tier member needs its quote, and a closure that stays in the tier."""
    names = {d.removeprefix(shared.REDUCER + "/") for d in shared.directories()}
    check("the shared tier is the ruled set",
          names == {"contract", "facts/load", "facts/decode", "facts/write", "facts/schema", "engine/cross/scope",
                    "facts/payload", "aws/endpoint/join", "intents/readiness", "intents/shared/model", "engine/admission/decision"}, str(names))
    [(_, target, _)] = classify.parse("internal/reducer/... !@shared", "go/internal/reducer/x")
    check("!@shared excludes every member",
          not any(classify.selected(d, target) for d in shared.directories())
          and classify.selected("go/internal/reducer/family", target), target)

    agents = "go/internal/store/beta/AGENTS.md"

    def expect(name: str, want_code: int, want: str, members=(), extra=None) -> None:
        members = members or (("go/internal/store/beta", agents, "Do not register tools"),
                              ("go/internal/store/delta", agents, "## Read First 1. `README.md`"))
        write(root, TIER, json.dumps({"tree": "go/internal/store", "members": members}))
        write(root, "graph.json", json.dumps(dict(GRAPH, **(extra or {}))))
        run(root, rev, "--write")
        code, out = run(root, rev)
        check(name, code == want_code and want in out, out)

    def beta(*imports: str) -> dict:
        return {"go/internal/store/beta": {"imports": list(imports)}}

    expect("a member may reach another member", 0, "0 finding(s)", extra=beta("go/internal/store/delta"))
    expect("a member that reaches a family fails", 1, "reaches go/internal/store/gamma",
           extra=beta("go/internal/store/gamma"))
    expect("a member that reaches the root fails", 1, "reaches go/internal/store",
           extra=beta("go/internal/store"))
    expect("a member that reaches a family indirectly fails", 1, "reaches go/internal/store/gamma",
           extra={**beta("go/internal/util"), "go/internal/util": {"imports": ["go/internal/store/gamma"]}})
    expect("a member whose quote is missing fails", 1, "quote",
           members=(("go/internal/store/beta", agents, "This package is a shared-core tier."),))
    expect("a member whose quoted file is missing fails", 1, "quote",
           members=(("go/internal/store/beta", "go/internal/store/zeta/AGENTS.md", "Do not"),))
    expect("a member that is not a package fails", 1, "is not a package",
           members=(("go/internal/store/zeta", agents, "Do not register tools"),))


def move_cases() -> None:
    # The _same_package_dir unit cases live beside the module under test
    # (agents_audit/test_exceptions.py); run them through this suite.
    import unittest

    from agents_audit import test_exceptions

    suite = unittest.defaultTestLoader.loadTestsFromModule(test_exceptions)
    result = unittest.TextTestRunner(verbosity=0).run(suite)
    check("evidence dir accepts exactly the go/tools move", result.wasSuccessful(),
          f"{len(result.failures)} failures, {len(result.errors)} errors")


def committed_cases() -> None:
    """The four import rules named on #12036 at 17:57Z must stay in the ledger."""
    repo_root = os.path.dirname(os.path.dirname(HERE))
    path = os.path.join(repo_root, LEDGER)
    found = rows(read(repo_root, LEDGER)) if os.path.exists(path) else []
    size = os.path.getsize(path) if os.path.exists(path) else 0
    # check-added-large-files refuses an added file above 1024 KiB.
    check("committed ledger stays under the large-file limit", 0 < size <= 960 * 1024, str(size))
    pairs = {(r[2], r[5].split("!")[0].split(" ")[0], r[8]) for r in found if r[0] == "import"}
    for name, prefix, target in (
        ("parent postgres", "go/internal/storage/postgres/", "go/internal/storage/postgres"),
        ("root projector", "go/internal/projector/", "go/internal/projector"),
    ):
        hits = [p for p in pairs if p[0].startswith(prefix) and p[1] == target
                and (p[2] == "compiler-cycle" or p[2].startswith(("depguard:", "gotest:")))]
        check(f"committed ledger holds the {name} rule", bool(hits), f"{len(found)} rows")
    # go/internal/query/codequery retired with #13261 and go/internal/coordinator
    # retired with #13520; their ledger rows remain as gone.
    for name, prefix, target in (
        ("codequery and root query", "go/internal/query/codequery/", "go/internal/query"),
        ("parent coordinator", "go/internal/coordinator/", "go/internal/coordinator"),
    ):
        retired_hits = [p for p in pairs if p[0].startswith(prefix)
                        and p[1] == target and p[2] == "gone"]
        check(f"committed ledger records retired {name} rule as gone",
              bool(retired_hits), f"{len(found)} rows")
    # Rules that say "standard library only" ban every non-stdlib import, not
    # only the repository's own packages. go/apilib (81404a8d08) and
    # go/internal/query/querycontract/provider/config (af5bea2446) retired with
    # #13261; go/internal/parser/cfg (e6241c04aa) and
    # go/internal/collector/repo/git/env (0b28ad7fa3) retired into
    # eshu-sdk/parsercontract and eshu-collector-git with #13355;
    # go/internal/cli/procexec (5701d12ed2) was deleted as unused with #13602;
    # all remain recorded as gone with nonstd targets.
    stdlib_only = {"c78afe680d", "841f4e27a4"}
    retired_stdlib_only = {"af5bea2446", "81404a8d08", "e6241c04aa", "0b28ad7fa3",
                           "5701d12ed2"}
    enforced = {r[1] for r in found if r[0] == "import" and r[5].startswith("nonstd")
                and r[8] in (classify.GOTEST, "compiler-cycle")}
    retired = {r[1] for r in found if r[0] == "import" and r[5].startswith("nonstd")
               and r[8] == "gone"}
    check("committed ledger encodes the stdlib-only rules as nonstd",
          stdlib_only <= enforced and retired_stdlib_only <= retired,
          str(sorted((stdlib_only - enforced) | (retired_stdlib_only - retired))))


def main() -> int:
    parser_cases()
    grammar_cases()
    summary_row_cases()
    reason_cases()
    member_cases()
    scope_cases()
    move_cases()
    committed_cases()
    root, rev = fixture()

    code, out = run(root, rev, "--write")
    check("write succeeds", code == 0, out)
    first = read(root, LEDGER)
    run(root, rev, "--write")
    check("write is byte-identical on rerun", read(root, LEDGER) == first)
    code, out = run(root, rev)
    check("check passes on the written ledger", code == 0, out)

    got = {(r[5], r[8]) for r in rows(first) if r[0] == "import"}
    check("parent ban with a reverse import is compiler-cycle", ("go/internal/store", "compiler-cycle") in got, str(got))
    check("clean sibling ban is a gotest row",
          ("go/internal/store/beta", "gotest:go/internal/invariants.TestImportBans") in got, str(got))
    check("block without a prohibition word is emitted",
          ("-", "no-prohibition-word") in got, str(got))
    members = [r for r in rows(first) if r[0] == "member"]
    check("nav cluster is disposed by the script",
          any(r[0] == "cluster" and r[8] == "nav" for r in rows(first)), first)
    check("no member rows for gates other than the audit gate", not members, str(members))

    mutate(root, rev, "mutant: deleted row", lambda t: drop_first(t, "import"), "missing row")
    mutate(root, rev, "mutant: empty disposition", lambda t: set_disposition(t, "import", ""), "empty disposition")
    mutate(root, rev, "mutant: disposition outside the list",
           lambda t: set_disposition(t, "cluster", "looks-fine"), "outside the closed list")
    mutate(root, rev, "mutant: import row marked not-checkable",
           lambda t: set_disposition(t, "import", "not-checkable"), "outside the closed list")
    byte_cases(root, rev)

    write(root, "go/internal/store/README.md", "Intro.\nNothing here.\n")
    code, out = run(root, rev)
    check("documented phrase must be on the cited line", code == 1 and "phrase" in out, out)
    write(root, "go/internal/store/README.md", "Intro.\nLabels stay bounded to service and region.\n")

    write(root, "specs/ci/gates.d/gates-01.yaml", "gates:\n  - id: other\n")
    code, out = run(root, rev)
    check("gate reference must resolve", code == 1 and "unknown gate" in out, out)
    write(root, "specs/ci/gates.d/gates-01.yaml", "gates:\n  - id: demo-gate\n")

    write(root, "go/internal/invariants/imports_test.go", "// gone\n")
    code, out = run(root, rev)
    check("gotest reference must resolve", code == 1 and "no test" in out, out)
    write(root, "go/internal/invariants/imports_test.go", "func TestImportBans(t *testing.T) {}\n")

    broken = dict(GRAPH, **{"go/internal/store/alpha": {"imports": ["go/internal/store/beta"]}})
    write(root, "graph.json", json.dumps(broken))
    code, out = run(root, rev)
    check("a production violation fails the check", code == 1 and "violated" in out, out)

    gone = {k: v for k, v in GRAPH.items() if k != "go/internal/store/beta"}
    write(root, "graph.json", json.dumps(gone))
    run(root, rev, "--write")
    check("absent target is gone",
          any(r[5] == "go/internal/store/beta" and r[8] == "gone" for r in rows(read(root, LEDGER))))
    write(root, "graph.json", json.dumps(GRAPH))
    code, out = run(root, rev)
    check("stale gone row fails the check", code == 1 and "row" in out, out)
    run(root, rev, "--write")

    write(root, IMPORTS, f"{corpus.block_id(BAN_PARENT)}\tban\t@parent\n")
    code, out = run(root, rev)
    check("an unannotated ban fails the check", code == 1 and "empty disposition" in out, out)

    write(root, IMPORTS, "\n".join([
        f"{corpus.block_id(BAN_PARENT)}\tnot-a-ban\tNever import the child",
        f"{corpus.block_id(BAN_SIBLING)}\tban\tgo/internal/store/beta",
    ]) + "\n")
    code, out = run(root, rev, "--write")
    code, out = run(root, rev)
    check("not-a-ban must quote the block", code == 1 and "quote" in out, out)

    depguard_cases(root, rev)
    exemption_cases(*fixture())
    exception_cases(*fixture())
    shared_cases(*fixture())

    print(f"{len(FAILURES)} failure(s)")
    return 1 if FAILURES else 0


if __name__ == "__main__":
    sys.exit(main())
