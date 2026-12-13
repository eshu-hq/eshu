#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq

"""Regression test for eshu#12704 (build.yml Create Release transitive skip).

In GitHub Actions, a job `if:` expression without an explicit status-check
function (`!cancelled()`, `always()`, etc.) is implicitly wrapped with
`success()`, which returns false whenever ANY transitive upstream job in its
`needs` graph was skipped. In `.github/workflows/build.yml`, `changes` skips
on `v*` tag pushes, so `release` (`needs: build`, `build` -> `needs: [changes]`)
must carry an explicit status function and gate on
`needs.build.result == 'success'`, while remaining strictly tag-only.
"""

from pathlib import Path
import re
import sys

import yaml

REPO_ROOT = Path(__file__).resolve().parent.parent


def normalize_needs(raw):
    if raw is None:
        return []
    if isinstance(raw, str):
        return [raw]
    if isinstance(raw, list):
        return [str(x) for x in raw]
    raise AssertionError(f"unexpected needs shape: {raw!r}")


def reachable_ancestors(jobs, start):
    seen = set()
    stack = list(normalize_needs(jobs[start].get("needs")))
    while stack:
        cur = stack.pop()
        if cur in seen or cur not in jobs:
            continue
        seen.add(cur)
        stack.extend(normalize_needs(jobs[cur].get("needs")))
    return seen


def check_transitive_skip_guards(workflow_path, workflow_doc):
    jobs = workflow_doc.get("jobs") or {}
    errors = []
    skippable = {
        name
        for name, cfg in jobs.items()
        if isinstance(cfg, dict) and "if" in cfg and cfg["if"]
    }
    for name, cfg in jobs.items():
        if not isinstance(cfg, dict):
            continue
        direct_needs = normalize_needs(cfg.get("needs"))
        if not direct_needs:
            continue
        ancestors = reachable_ancestors(jobs, name)
        indirect_skippable = (ancestors - set(direct_needs)) & skippable
        if not indirect_skippable:
            continue
        cond = str(cfg.get("if") or "")
        if not re.search(r"(!\s*cancelled\(\)|always\(\))", cond):
            errors.append(
                f"{workflow_path.name}: job {name!r} transitively depends on skippable "
                f"job(s) {sorted(indirect_skippable)} via {direct_needs} but its `if:` "
                f"omits an explicit status function (!cancelled() / always()), so GitHub "
                f"Actions implicit success() will skip {name!r}: {cond!r}"
            )
        for dep in direct_needs:
            if not re.search(rf"\bneeds\.{re.escape(dep)}\.result\b", cond):
                errors.append(
                    f"{workflow_path.name}: job {name!r} carries a status-function override "
                    f"but does not explicitly gate on needs.{dep}.result: {cond!r}"
                )
    return errors


def main() -> int:
    build_yml = REPO_ROOT / ".github" / "workflows" / "build.yml"
    build_doc = yaml.safe_load(build_yml.read_text(encoding="utf-8"))

    errs = check_transitive_skip_guards(build_yml, build_doc)
    if errs:
        for e in errs:
            print(f"FAIL: {e}", file=sys.stderr)
        return 1

    release_if = str(build_doc["jobs"]["release"].get("if") or "")
    for needle in (
        "!cancelled()",
        "needs.build.result == 'success'",
        "startsWith(github.ref, 'refs/tags/v')",
        "github.event_name != 'pull_request'",
        "contains(fromJSON(inputs.plan_jobs || '[]'), 'release')",
    ):
        if needle not in release_if:
            print(
                f"FAIL: build.yml release `if:` missing required guard {needle!r}: {release_if!r}",
                file=sys.stderr,
            )
            return 1

    for rel in ("docker-publish.yml", "security-scan.yml"):
        wf_path = REPO_ROOT / ".github" / "workflows" / rel
        wf_doc = yaml.safe_load(wf_path.read_text(encoding="utf-8"))
        wf_errs = check_transitive_skip_guards(wf_path, wf_doc)
        if wf_errs:
            for e in wf_errs:
                print(f"FAIL: {e}", file=sys.stderr)
            return 1

    broken = {
        "jobs": {
            "changes": {
                "if": "${{ github.event_name == 'push' && github.ref == 'refs/heads/main' }}"
            },
            "build": {
                "needs": ["changes"],
                "if": "${{ !cancelled() && (needs.changes.result == 'success' || needs.changes.result == 'skipped') }}",
            },
            "release": {
                "needs": "build",
                "if": "${{ startsWith(github.ref, 'refs/tags/v') }}",
            },
        }
    }
    broken_errs = check_transitive_skip_guards(Path("synthetic-broken.yml"), broken)
    if len(broken_errs) != 2:
        print(
            f"FAIL: negative control expected 2 errors, got {broken_errs!r}",
            file=sys.stderr,
        )
        return 1

    print(
        "PASS: test-build-release-transitive-skip "
        "(build.yml, docker-publish.yml, security-scan.yml, negative control)"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
