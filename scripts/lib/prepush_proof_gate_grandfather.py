#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Grandfathered live-test lookup for scripts/dev/prepush-proof-gate.py,
# split out of prepush_proof_gate.py for the scripts file cap. The batch
# blob reader is injected by the caller so this module stays import-free
# of its sibling (no circular import).

import json, posixpath, subprocess


def _renamed_test_origins(repo_dir, merge_base, gated_set, git_env_fn):
    res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.quotepath=false", "diff", "--name-status", "-M75%", "--diff-filter=R", merge_base, "HEAD"],
        capture_output=True, text=True, errors="replace", check=False, env=git_env_fn(),
    )
    if res.returncode != 0:
        return {}
    return {p[2]: p[1] for ln in res.stdout.splitlines() if len(p := ln.split("\t")) == 3 and p[2] in gated_set}


def grandfathered_live_tests(
    batch_fn,
    renamed_equiv_fn,
    git_env_fn,
    repo_dir,
    merge_base,
    gated_rels,
    is_live_fn,
    re_env_read,
    parse_workflow_fn,
    inventory_dir,
    pr_workflow_spec,
    contention_inventory,
    live_tests_dir,
):
    """Return modified/renamed files already live-gated and unenrolled at merge_base."""
    if not merge_base or not gated_rels:
        return set()
    origins = _renamed_test_origins(repo_dir, merge_base, set(gated_rels), git_env_fn)
    base_map = {rel: origins.get(rel, rel) for rel in gated_rels}
    base_blobs = batch_fn(repo_dir, [f"{merge_base}:{orig}" for orig in set(base_map.values())])
    preexisting = {rel: orig for rel, orig in base_map.items() if (txt := base_blobs.get(f"{merge_base}:{orig}")) is not None and is_live_fn(orig, txt, re_env_read)}
    if not preexisting:
        return set()
    renamed = {r: o for r, o in preexisting.items() if o != r}
    if renamed:
        heads = batch_fn(repo_dir, [f"HEAD:{r}" for r in renamed])
        preexisting = {r: o for r, o in preexisting.items() if r not in renamed or renamed_equiv_fn(base_blobs.get(f"{merge_base}:{o}"), heads.get(f"HEAD:{r}"))}
    ls_res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
         "ls-tree", "--name-only", merge_base, f"{inventory_dir}/", f"{live_tests_dir}/"],
        capture_output=True, text=True, check=False,
    )
    ls_lines = [ln.strip() for ln in ls_res.stdout.splitlines() if ln.strip()] if ls_res.returncode == 0 else []
    inv_files = sorted(ln for ln in ls_lines if ln.startswith(f"{inventory_dir}/") and ln.endswith(".json"))
    rd_files = sorted(
        ln for ln in ls_lines
        if ln.startswith(f"{live_tests_dir}/")
        and posixpath.basename(ln).startswith(("live-tests-readiness.", "live-tests-readiness-"))
        and ln.endswith(".generated.yaml")
    )
    meta = batch_fn(repo_dir, [f"{merge_base}:{p}" for p in [*inv_files, pr_workflow_spec, contention_inventory, *rd_files]])
    base_inv, base_canonical = set(), set()
    for inv_rel in inv_files:
        raw = meta.get(f"{merge_base}:{inv_rel}")
        if raw:
            try:
                data = json.loads(raw)
                if isinstance(data, dict):
                    base_inv.update(data.keys())
            except ValueError:
                pass
    wf_raw = meta.get(f"{merge_base}:{pr_workflow_spec}")
    base_wf = parse_workflow_fn(wf_raw) if wf_raw is not None else set()
    c_raw = meta.get(f"{merge_base}:{contention_inventory}")
    if c_raw:
        try:
            c_data = json.loads(c_raw)
            if isinstance(c_data, dict):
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
