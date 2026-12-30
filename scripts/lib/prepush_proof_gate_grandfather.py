#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Grandfathered live-test lookup for scripts/dev/prepush-proof-gate.py,
# split out of prepush_proof_gate.py for the scripts file cap. The batch
# blob reader is injected by the caller so this module stays import-free
# of its sibling (no circular import).

import json, posixpath, subprocess


def vacated_go_pkg_dirs(repo_dir, rel_dirs, git_env_fn):
    # Go packages are strictly single-directory: ls-tree without -r checks direct .go files.
    if not rel_dirs:
        return set()
    res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.quotepath=false", "ls-tree", "--name-only", "HEAD", "--", *[f"{d}/" for d in sorted(rel_dirs)]],
        capture_output=True, text=True, errors="replace", check=False, env=git_env_fn(),
    )
    if res.returncode != 0:
        return set()
    return set(rel_dirs) - {posixpath.dirname(p) for p in res.stdout.splitlines() if p.endswith(".go") and "/" in p}


def touched_go_pkg_dirs(repo_dir, merge_base, rel_dirs, git_env_fn):
    if not rel_dirs:
        return set()
    res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.quotepath=false", "diff", "--name-only", "--diff-filter=AMCR", merge_base, "HEAD", "--", *[f"{d}/" for d in sorted(rel_dirs)]],
        capture_output=True, text=True, errors="replace", check=False, env=git_env_fn(),
    )
    if res.returncode != 0:
        return set()
    return {posixpath.dirname(p) for p in res.stdout.splitlines() if p.endswith(".go") and not p.endswith("_test.go") and "/" in p}


def go_selector_rename_equiv(b1, b2, rem_l, add_l):
    """Fail-closed single-pass bijection check for moved-package selector renames."""
    if len(b1) != len(b2):
        return False
    ren_map, inv_map = {}, {}
    for i, (t1, t2) in enumerate(zip(b1, b2)):
        if t1 == t2:
            continue
        if (t1[0] != "ID" or t2[0] != "ID" or i + 1 >= len(b1) or b1[i + 1] != ("OP", ".")
                or b2[i + 1] != ("OP", ".") or (i > 0 and b1[i - 1] == ("OP", "."))):
            return False
        o, n = t1[1], t2[1]
        if o == n or o not in rem_l or n not in add_l or ren_map.get(o, n) != n or inv_map.get(n, o) != o:
            return False
        ren_map[o], inv_map[n] = n, o
    left_rem = rem_l - set(ren_map)
    left_add = add_l - set(inv_map)
    unm_rem, unm_add = left_rem - left_add, left_add - left_rem
    if len(unm_rem) == 1 and len(unm_add) == 1:
        o, n = next(iter(unm_rem)), next(iter(unm_add))
        ren_map[o], inv_map[n] = n, o
    elif unm_rem or unm_add or not ren_map:
        return False
    new_only = set(inv_map) - set(ren_map)
    for i, tok in enumerate(b1):
        if tok[0] != "ID":
            continue
        is_field = i > 0 and b1[i - 1] == ("OP", ".")
        is_sel = not is_field and i + 1 < len(b1) and b1[i + 1] == ("OP", ".")
        if tok[1] in ren_map:
            if (not is_field and not is_sel) or (is_sel and b2[i] != ("ID", ren_map[tok[1]])):
                return False
        elif tok[1] in new_only and not is_field:
            return False
    return True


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
        keep_renamed = renamed_equiv_fn(repo_dir, merge_base, renamed, base_blobs, heads)
        preexisting = {r: o for r, o in preexisting.items() if r not in renamed or r in keep_renamed}
    ls_res = subprocess.run(
        ["git", "-C", repo_dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
         "ls-tree", "--name-only", merge_base, f"{inventory_dir}/", f"{live_tests_dir}/", contention_inventory],
        capture_output=True, text=True, check=False, env=git_env_fn(),
    )
    if ls_res.returncode != 0:
        return set()
    ls_lines = [ln.strip() for ln in ls_res.stdout.splitlines() if ln.strip()]
    inv_files = sorted(ln for ln in ls_lines if ln.startswith(f"{inventory_dir}/") and ln.endswith(".json"))
    rd_files = sorted(
        ln for ln in ls_lines
        if ln.startswith(f"{live_tests_dir}/")
        and posixpath.basename(ln).startswith(("live-tests-readiness.", "live-tests-readiness-"))
        and ln.endswith(".generated.yaml")
    )
    has_contention = contention_inventory in ls_lines
    meta = batch_fn(repo_dir, [f"{merge_base}:{p}" for p in [*inv_files, pr_workflow_spec, contention_inventory, *rd_files]])
    base_inv, base_canonical = set(), set()
    for inv_rel in inv_files:
        raw = meta.get(f"{merge_base}:{inv_rel}")
        if raw is None:
            return set()
        try:
            data = json.loads(raw)
        except ValueError:
            return set()
        if not isinstance(data, dict):
            return set()
        base_inv.update(data.keys())
    wf_raw = meta.get(f"{merge_base}:{pr_workflow_spec}")
    if wf_raw is None:
        return set()
    base_wf = parse_workflow_fn(wf_raw)
    if wf_raw.strip() and not base_wf:
        return set()
    c_raw = meta.get(f"{merge_base}:{contention_inventory}")
    if has_contention:
        if c_raw is None:
            return set()
        try:
            c_data = json.loads(c_raw)
        except ValueError:
            return set()
        if not isinstance(c_data, dict):
            return set()
        base_canonical.update(c_data.keys())
    for rd_rel in rd_files:
        rd_raw = meta.get(f"{merge_base}:{rd_rel}")
        if rd_raw is None:
            return set()
        cur = ""
        for ln in rd_raw.splitlines():
            s = ln.strip()
            if s.startswith("- file:"):
                cur = s[7:].strip().strip("'\"")
            elif s.startswith("runner:") and cur and s[7:].strip().strip("'\"") == "live-postgres-readiness":
                base_canonical.add(cur)
    return {rel for rel, orig in preexisting.items() if orig not in base_canonical and orig not in base_inv and orig not in base_wf}
