#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Seeded RED/GREEN tests for scripts/verify/agent-doc-refs.py.

Each case builds a throwaway git repo, plants citations in an AGENTS.md, and
asserts the gate's exit code and message. No Go build, database, or network.
"""

from __future__ import annotations

import contextlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

GATE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "verify", "agent-doc-refs.py")
FAILS = 0
# Owns every throwaway repo; closed at exit so no temp dir outlives the run.
TEMP_DIRS = contextlib.ExitStack()


def repo(files: dict[str, str]) -> str:
    """Creates a git repo holding files and returns its path."""
    root = TEMP_DIRS.enter_context(tempfile.TemporaryDirectory(prefix="agent-doc-refs-"))
    for rel, body in files.items():
        path = os.path.join(root, rel)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(body)
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    subprocess.run(["git", "add", "-A"], cwd=root, check=True)
    return root


def commit(root: str) -> None:
    """Commits everything in root so HEAD can serve as a base ref."""
    subprocess.run(["git", "add", "-A"], cwd=root, check=True)
    subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "core.hooksPath=/dev/null",
                    "commit", "-q", "-m", "base"], cwd=root, check=True)


def run(root: str, *extra: str) -> tuple[int, str]:
    """Runs the gate against root and returns (exit code, output)."""
    p = subprocess.run([sys.executable, "-I", GATE, "--root", root, *extra], capture_output=True, text=True)
    return p.returncode, p.stdout + p.stderr


def check(name: str, cond: bool, out: str) -> None:
    """Records one assertion."""
    global FAILS
    if cond:
        print(f"ok   {name}")
    else:
        FAILS += 1
        print(f"FAIL {name}\n{out}")


BASE = {
    "go/internal/pkg/source.go": "package pkg\n",
    "go/internal/pkg/source_test.go": "package pkg\n\nfunc TestRealThing(t *testing.T) {}\n",
    "scripts/verify-x.sh": "#!/bin/sh\n",
}


def main() -> int:
    """Runs every case."""
    good = repo({**BASE, "go/internal/pkg/AGENTS.md": (
        "Read `source.go`, `go/internal/pkg/source.go:12`, `internal/pkg/`, "
        "`scripts/verify-x.sh`, and `TestRealThing`.\n"
        "Not citations: `go test ./...`, `<pkg>/x.go`, `docs/*.md`, `$ROOT/a.go`, "
        "`https://x.test/a.go`, `ScopeID`.\n"
        "```\nmissing/inside/fence.go TestInsideFence\n```\n")})
    rc, out = run(good)
    check("GREEN: resolvable citations and non-citations pass", rc == 0, out)

    relative = repo({**BASE,
                     "go/internal/other/x.go": "package other\n",
                     "go/internal/pkg/sub/deep.go": "package sub\n",
                     "go/internal/pkg/AGENTS.md": (
                         "Ancestor-relative `other/x.go` and `internal/other/`; bare script `verify-x.sh`; "
                         "file in a subpackage `deep.go`; symbol `go/internal/other.Load`.\n")})
    rc, out = run(relative)
    check("GREEN: ancestor-relative paths, bare scripts, subpackage files, and pkg.Symbol pass", rc == 0, out)

    noncites = repo({**BASE, "tools/x.go": "package x\n", "go/internal/pkg/AGENTS.md": (
        "Suffixes `_test.go` and `_compat.go`; wildcards `./internal/gone/...` and "
        "`go/internal/gone/...`; MCP methods `tools/list` and `tools/call`; stdlib "
        "`go/parser`, `go/ast`, `go/types/`; tools `cmd/go` and `cmd/vet`; elided names "
        "`..._intents_test.go` and `.../foo.go`.\n")})
    rc, out = run(noncites)
    check("GREEN: suffixes, package wildcards, elided names, MCP methods, and Go stdlib paths are not citations", rc == 0, out)

    bad_path = repo({**BASE, "go/internal/pkg/AGENTS.md": "See `go/internal/gone/old.go`.\n"})
    rc, out = run(bad_path)
    check("RED: a missing path fails", rc == 1 and "go/internal/gone/old.go" in out, out)

    bad_local = repo({**BASE, "go/internal/pkg/AGENTS.md": "See `renamed.go`.\n"})
    rc, out = run(bad_local)
    check("RED: a missing package-local file fails", rc == 1 and "renamed.go" in out, out)

    bad_test = repo({**BASE, "go/internal/pkg/AGENTS.md": "Pinned by `TestNoSuchThing`.\n"})
    rc, out = run(bad_test)
    check("RED: a missing Go test name fails", rc == 1 and "TestNoSuchThing" in out, out)

    root_file = repo({**BASE, "AGENTS.md": "Run `scripts/verify-missing.sh`.\n"})
    rc, out = run(root_file)
    check("RED: the root AGENTS.md is checked too", rc == 1 and "verify-missing.sh" in out, out)

    root_bare = repo({**BASE, "AGENTS.md": "Each package has `source.go`; `nowhere.go` is missing.\n"})
    rc, out = run(root_bare)
    check("root AGENTS.md resolves a bare name anywhere in the repo",
          rc == 1 and "nowhere.go" in out and "source.go" not in out.replace("nowhere.go", ""), out)

    ledger = repo({**BASE, "go/internal/pkg/AGENTS.md": "See `go/internal/gone/old.go`.\n"})
    rc, out = run(ledger, "--write-baseline")
    check("baseline write succeeds", rc == 0, out)
    rc, out = run(ledger)
    check("GREEN: a baselined finding passes", rc == 0, out)
    with open(os.path.join(ledger, "go/internal/pkg/AGENTS.md"), "w", encoding="utf-8") as fh:
        fh.write("See `source.go`.\n")
    rc, out = run(ledger)
    check("RED: a baseline row that no longer reproduces fails as STALE", rc == 1 and "STALE" in out, out)

    grow = repo({**BASE, "go/internal/pkg/AGENTS.md": "See `go/internal/gone/old.go`.\n"})
    run(grow, "--write-baseline")
    commit(grow)
    rc, out = run(grow, "--base", "HEAD")
    check("GREEN: a ledger equal to the base ledger passes", rc == 0, out)
    with open(os.path.join(grow, "go/internal/pkg/AGENTS.md"), "a", encoding="utf-8") as fh:
        fh.write("And `go/internal/gone/new.go`.\n")
    run(grow, "--write-baseline")
    rc, out = run(grow, "--base", "HEAD")
    check("RED: a re-derived ledger that grows against the base fails",
          rc == 1 and "go/internal/gone/new.go" in out and "grew" in out, out)
    with open(os.path.join(grow, "go/internal/pkg/AGENTS.md"), "w", encoding="utf-8") as fh:
        fh.write("See `source.go`.\n")
    run(grow, "--write-baseline")
    rc, out = run(grow, "--base", "HEAD")
    check("GREEN: a ledger that shrinks against the base passes", rc == 0, out)
    rc, out = run(grow, "--base", "no-such-ref")
    check("exit 2: an unknown base ref is a repo error", rc == 2, out)

    no_base_ledger = repo(BASE)
    commit(no_base_ledger)
    with open(os.path.join(no_base_ledger, "go/internal/pkg/AGENTS.md"), "w", encoding="utf-8") as fh:
        fh.write("See `go/internal/gone/old.go`.\n")
    subprocess.run(["git", "add", "-A"], cwd=no_base_ledger, check=True)
    run(no_base_ledger, "--write-baseline")
    rc, out = run(no_base_ledger, "--base", "HEAD")
    check("GREEN: a base with no ledger yet sets no growth limit", rc == 0, out)

    elsewhere = repo({**BASE, ".github/workflows/test.yml": "name: t\n",
                      "go/internal/pkg/AGENTS.md": "CI runs `test.yml`.\n"})
    rc, out = run(elsewhere)
    check("GREEN: a bare name that exists elsewhere in the repo resolves", rc == 0, out)

    advanced = repo({**BASE, "go/internal/pkg/AGENTS.md": "See `go/internal/gone/old.go`.\n"})
    run(advanced, "--write-baseline")
    commit(advanced)
    trunk = subprocess.run(["git", "rev-parse", "--abbrev-ref", "HEAD"], cwd=advanced,
                           capture_output=True, text=True, check=True).stdout.strip()
    subprocess.run(["git", "branch", "-q", "feature"], cwd=advanced, check=True)
    with open(os.path.join(advanced, "go/internal/pkg/AGENTS.md"), "w", encoding="utf-8") as fh:
        fh.write("See `source.go`.\n")
    run(advanced, "--write-baseline")
    commit(advanced)
    subprocess.run(["git", "checkout", "-q", "feature"], cwd=advanced, check=True)
    rc, out = run(advanced, "--base", trunk)
    check("GREEN: an unrebased branch is measured from its merge-base, not the advanced base tip", rc == 0, out)

    stacked = repo({**BASE, "go/internal/pkg/AGENTS.md": "See `go/internal/gone/old.go`.\n"})
    run(stacked, "--write-baseline")
    commit(stacked)
    strunk = subprocess.run(["git", "rev-parse", "--abbrev-ref", "HEAD"], cwd=stacked,
                            capture_output=True, text=True, check=True).stdout.strip()
    subprocess.run(["git", "checkout", "-q", "-b", "b"], cwd=stacked, check=True)
    with open(os.path.join(stacked, "go/internal/pkg/AGENTS.md"), "a", encoding="utf-8") as fh:
        fh.write("And `go/internal/gone/new.go`.\n")
    run(stacked, "--write-baseline")
    commit(stacked)
    subprocess.run(["git", "checkout", "-q", "-b", "c"], cwd=stacked, check=True)
    rc, out = run(stacked, "--base", "b")
    check("GREEN: a stacked branch with no new rows passes against its parent branch", rc == 0, out)
    rc, out = run(stacked, "--base", strunk)
    check("RED: the same stacked branch fails against trunk, so the base matters",
          rc == 1 and "go/internal/gone/new.go" in out and "grew" in out, out)
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "specs", "ci", "gates.d", "gates-17.yaml"),
              encoding="utf-8") as fh:
        registry = fh.read()
    entry = registry.split("  - id: agent-doc-refs\n", 1)[1].split("\n  - id: ", 1)[0]
    found = re.search(r'^      command: (".*")$', entry, re.M)
    cmd = json.loads(found.group(1)) if found else ""
    check("registry local.command is a quoted string naming the gate script",
          "scripts/verify/agent-doc-refs.py" in cmd, cmd)
    shell_cmd = cmd.replace("scripts/verify/agent-doc-refs.py", f"{GATE} --root {stacked}")
    env = {**os.environ, "ESHU_PRE_PUSH_BASE": "b"}
    p = subprocess.run(["sh", "-c", shell_cmd], capture_output=True, text=True, env=env)
    check("GREEN: the registry command honors ESHU_PRE_PUSH_BASE for a stacked branch",
          p.returncode == 0, p.stdout + p.stderr)

    default_root_repo = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
    p_def = subprocess.run([sys.executable, GATE], capture_output=True, text=True, cwd=default_root_repo)
    check("GREEN: default --root resolves to repository root (not scripts/) and passes on live tree",
          p_def.returncode == 0 and os.path.isfile(os.path.join(default_root_repo, "AGENTS.md")),
          p_def.stdout + p_def.stderr)
    # Also verify default --root fails closed when executed inside a repo with a broken citation.
    def_root_bad = repo({**BASE, "docs/internal/bad.md": "See `missing/default_root_target.go`.\n"})
    os.makedirs(os.path.join(def_root_bad, "scripts", "verify"), exist_ok=True)
    shutil.copy2(GATE, os.path.join(def_root_bad, "scripts", "verify", "agent-doc-refs.py"))
    p_bad = subprocess.run([sys.executable, os.path.join(def_root_bad, "scripts", "verify", "agent-doc-refs.py")],
                           capture_output=True, text=True)
    check("RED: default --root scans repo docs/internal/ without passing --root",
          p_bad.returncode == 1 and "missing/default_root_target.go" in (p_bad.stdout + p_bad.stderr),
          p_bad.stdout + p_bad.stderr)

    check("registry triggers include '**' so renames and moves of cited files wake the gate",
          '      - "**"\n' in entry.split("    self_test_triggers:", 1)[0], entry)
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", ".pre-commit-config.yaml"),
              encoding="utf-8") as fh:
        hook = fh.read().split("      - id: agent-doc-refs\n", 1)[1].split("\n      - id: ", 1)[0]
    check("pre-commit hook runs on every invocation without filenames and is opt-in (manual stage)",
          "always_run: true" in hook and "pass_filenames: false" in hook and "files:" not in hook
          and "stages: [manual]" in hook, hook)

    dots = repo({**BASE, ".github/workflows/test.yml": "name: t\n", "go/internal/pkg/AGENTS.md": (
        "See `.github/workflows/test.yml`, `.github/workflows/gone.yml`, `.eshu.yaml`, and `.go` files.\n")})
    rc, out = run(dots)
    check("RED: dot-directory and dotfile citations are checked",
          rc == 1 and ".github/workflows/gone.yml" in out and ".eshu.yaml" in out
          and "workflows/test.yml`" not in out and "`.go`" not in out, out)

    sibling = repo({**BASE, "go/internal/query/codequery/handler.go": "package codequery\n",
                    "go/internal/pkg/AGENTS.md": "The handler is `codequery/handler.go` in `query/codequery/`; `codequery/gone.go` is not.\n"})
    rc, out = run(sibling)
    check("multi-segment path resolves by repo suffix; a dead one still fails",
          rc == 1 and "codequery/gone.go" in out and "codequery/handler.go" not in out
          and "query/codequery/`" not in out, out)

    untracked = repo(BASE)
    with open(os.path.join(untracked, "go/internal/pkg/AGENTS.md"), "w", encoding="utf-8") as fh:
        fh.write("See `go/internal/gone/old.go`.\n")
    os.makedirs(os.path.join(untracked, "docs/internal"), exist_ok=True)
    with open(os.path.join(untracked, "docs/internal/untracked.md"), "w", encoding="utf-8") as fh:
        fh.write("See `go/internal/gone/old.go`.\n")
    rc, out = run(untracked)
    check("GREEN: untracked AGENTS.md and docs/internal/*.md are not read", rc == 0, out)

    internal_good = repo({
        **BASE,
        "docs/internal/guide.md": (
            "Read `source.go`, `go/internal/pkg/source.go:12`, `scripts/verify-x.sh`, "
            "`sub/notes.md`, and `TestRealThing`. Compound bare extensions `.json.tmpl` are not files.\n"),
        "docs/internal/sub/notes.md": "See `../guide.md` and `internal/pkg/`.\n",
        "docs/public/external.md": "Out of scope: `go/internal/gone/ignored.go`.\n",
    })
    rc, out = run(internal_good)
    check("GREEN: valid citations in docs/internal/**/*.md and compound extensions pass", rc == 0, out)

    internal_bad = repo({
        **BASE,
        "docs/internal/foo.md": "See `go/internal/gone/missing.go` and `TestMissingInternal`.\n",
        "docs/internal/sub/bar.md": "See `scripts/no-such-script.sh`.\n",
    })
    rc, out = run(internal_bad)
    check("RED: missing paths and Go tests in docs/internal/**/*.md fail",
          rc == 1 and "docs/internal/foo.md" in out and "go/internal/gone/missing.go" in out
          and "TestMissingInternal" in out and "docs/internal/sub/bar.md" in out, out)

    internal_ledger = repo({**BASE, "docs/internal/foo.md": "See `go/internal/gone/old.go`.\n"})
    rc, out = run(internal_ledger, "--write-baseline")
    check("docs/internal baseline write succeeds", rc == 0, out)
    with open(os.path.join(internal_ledger, "specs/baselines/agent-doc-refs-baseline.tsv"), "rb") as fh:
        first_bytes = fh.read()
    rc2, out2 = run(internal_ledger, "--write-baseline")
    with open(os.path.join(internal_ledger, "specs/baselines/agent-doc-refs-baseline.tsv"), "rb") as fh:
        second_bytes = fh.read()
    check("GREEN: --write-baseline is byte-for-byte idempotent",
          rc2 == 0 and first_bytes == second_bytes and b"# scopes: agents-md,docs-internal\n" in first_bytes, out2)
    rc, out = run(internal_ledger)
    check("GREEN: a baselined docs/internal finding passes", rc == 0, out)
    with open(os.path.join(internal_ledger, "docs/internal/foo.md"), "w", encoding="utf-8") as fh:
        fh.write("See `source.go`.\n")
    rc, out = run(internal_ledger)
    check("RED: fixing a baselined docs/internal citation without re-deriving fails as STALE",
          rc == 1 and "STALE" in out and "docs/internal/foo.md" in out, out)

    internal_grow = repo({**BASE, "docs/internal/foo.md": "See `go/internal/gone/old.go`.\n"})
    run(internal_grow, "--write-baseline")
    commit(internal_grow)
    rc, out = run(internal_grow, "--base", "HEAD")
    check("GREEN: docs/internal ledger equal to base passes", rc == 0, out)
    with open(os.path.join(internal_grow, "docs/internal/foo.md"), "a", encoding="utf-8") as fh:
        fh.write("And `go/internal/gone/new.go`.\n")
    run(internal_grow, "--write-baseline")
    rc, out = run(internal_grow, "--base", "HEAD")
    check("RED: growing docs/internal baseline against base fails",
          rc == 1 and "go/internal/gone/new.go" in out and "grew" in out, out)

    legacy = repo({
        **BASE,
        "docs/internal/old.md": "Pre-existing `go/internal/gone/preexisting.go` and `TestOldMissing`.\n",
        "specs/baselines/agent-doc-refs-baseline.tsv": (
            "# agents_file\tkind\ttoken -- derived by scripts/verify/agent-doc-refs.py --write-baseline; never hand-edit\n"),
    })
    commit(legacy)
    rc, out = run(legacy, "--write-baseline")
    check("scope-expansion baseline write succeeds", rc == 0, out)
    rc, out = run(legacy, "--base", "HEAD")
    check("GREEN: scope expansion accepts pre-existing docs/internal findings from legacy base", rc == 0, out)
    with open(os.path.join(legacy, "docs/internal/old.md"), "a", encoding="utf-8") as fh:
        fh.write("Introduced `go/internal/gone/brandnew.go`.\n")
    run(legacy, "--write-baseline")
    rc, out = run(legacy, "--base", "HEAD")
    check("RED: scope expansion rejects newly introduced docs/internal findings against legacy base",
          rc == 1 and "go/internal/gone/brandnew.go" in out and "grew" in out, out)
    with open(os.path.join(legacy, "docs/internal/old.md"), "w", encoding="utf-8") as fh:
        fh.write("Pre-existing `go/internal/gone/preexisting.go` and `TestOldMissing`.\n")
    with open(os.path.join(legacy, "go/internal/pkg/AGENTS.md"), "w", encoding="utf-8") as fh:
        fh.write("New agents break `go/internal/gone/agentsnew.go`.\n")
    subprocess.run(["git", "add", "go/internal/pkg/AGENTS.md"], cwd=legacy, check=True)
    run(legacy, "--write-baseline")
    rc, out = run(legacy, "--base", "HEAD")
    check("RED: scope expansion still rejects new AGENTS.md rows against legacy base",
          rc == 1 and "go/internal/gone/agentsnew.go" in out and "grew" in out, out)

    root_zero = repo({**BASE, "AGENTS.md": "Broken `scripts/verify-missing.sh`.\n"})
    rc, out = run(root_zero, "--write-baseline")
    check("RED: --write-baseline refuses to baseline root AGENTS.md", rc == 1 and "AGENTS.md" in out, out)
    os.makedirs(os.path.join(root_zero, "specs", "baselines"), exist_ok=True)
    with open(os.path.join(root_zero, "specs/baselines/agent-doc-refs-baseline.tsv"), "w", encoding="utf-8") as fh:
        fh.write("# doc_file\tkind\ttoken\n# scopes: agents-md,docs-internal\nAGENTS.md\tpath\tscripts/verify-missing.sh\n")
    rc, out = run(root_zero)
    check("RED: root AGENTS.md row in baseline ledger is rejected even without --base",
          rc == 1 and "AGENTS.md" in out, out)

    tampered = repo({
        **BASE,
        "specs/baselines/agent-doc-refs-baseline.tsv": "# doc_file\tkind\ttoken\n# scopes: agents-md\n",
    })
    rc, out = run(tampered)
    check("RED: a ledger with tampered or incomplete # scopes header fails",
          rc == 1 and "declares scopes" in out, out)

    print("PASS" if FAILS == 0 else f"{FAILS} case(s) failed")
    return 1 if FAILS else 0


if __name__ == "__main__":
    with TEMP_DIRS:
        code = main()
    sys.exit(code)
