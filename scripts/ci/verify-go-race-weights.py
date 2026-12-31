#!/usr/bin/env python3
"""Fail closed when the go-race shard weights or topology drift from the tree.

Two checks, both hermetic (filesystem only, no `go` binary, so they can run in
test.yml's `changes` job before setup-go):

1. Dead-entry guard: every package named in the weights TSV must exist as a Go
   package directory under go/ (main module) or go/tools/ (nested module).
2. Matrix shape and partition coverage: the matrix JSON that
   resolve-go-race-scope.sh emits for full mode gives each module one explicit
   total, contiguous shard indexes, and unique cell numbers; with those totals
   every live package lands in exactly one shard of its own module, and no shard
   is empty.

A "Go package directory" is a directory holding at least one `.go` file, skipping
`testdata`, `vendor`, and dot- or underscore-prefixed directories, which is what
`go list ./...` enumerates (verified against `go list` when this was written).
"""

from __future__ import annotations

import argparse
import importlib.util
import json
import os
import pathlib
import sys

MODULE_PATH = "github.com/eshu-hq/eshu/go"
TOOLS_PATH = MODULE_PATH + "/tools"
SKIPPED_DIRS = {"testdata", "vendor"}


def _load_selector(script_dir: pathlib.Path):
    spec = importlib.util.spec_from_file_location(
        "select_go_race_shard", script_dir / "select-go-race-shard.py"
    )
    if spec is None or spec.loader is None:
        raise ImportError("cannot load select-go-race-shard.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def live_packages(module_dir: pathlib.Path, import_path: str, skip_nested: set[str]) -> set[str]:
    """Return import paths of Go package directories under module_dir."""
    found: set[str] = set()
    for root, dirs, files in os.walk(module_dir):
        rel_root = pathlib.Path(root).relative_to(module_dir)
        dirs[:] = sorted(
            d
            for d in dirs
            if d not in SKIPPED_DIRS
            and not d.startswith((".", "_"))
            and (rel_root / d).as_posix() not in skip_nested
        )
        if any(name.endswith(".go") and not name.startswith((".", "_")) for name in files):
            rel = rel_root.as_posix()
            found.add(import_path if rel == "." else f"{import_path}/{rel}")
    return found


def check_dead_entries(weights: dict[str, float], main: set[str], tools: set[str]) -> list[str]:
    live = main | tools
    return [f"dead weight entry (no such package): {pkg}" for pkg in sorted(weights) if pkg not in live]


def matrix_totals(shards_json: str) -> tuple[dict[str, int], list[str]]:
    """Validate the full-mode matrix and return {module: total} plus errors."""
    errors: list[str] = []
    try:
        cells = json.loads(shards_json)
    except json.JSONDecodeError as exc:
        return {}, [f"matrix is not valid JSON: {exc}"]
    if not isinstance(cells, list) or not cells:
        return {}, ["matrix must be a non-empty JSON array"]
    by_module: dict[str, list[dict]] = {"main": [], "tools": []}
    for cell in cells:
        if not isinstance(cell, dict):
            errors.append(f"matrix cell must be a JSON object: {cell!r}")
            continue
        module = cell.get("module")
        if module not in by_module:
            errors.append(f"matrix cell has module {module!r}, want main or tools: {cell!r}")
            continue
        bad_fields = [k for k in ("cell", "shard", "total") if type(cell.get(k)) is not int]
        if bad_fields:
            errors.append(f"matrix cell fields {bad_fields} must be integers: {cell!r}")
            continue
        by_module[module].append(cell)
    cell_ids = sorted(c["cell"] for m in by_module.values() for c in m)
    if not errors and cell_ids != list(range(1, len(cell_ids) + 1)):
        errors.append(f"matrix cell numbers must be unique 1..N, got {cell_ids}")
    totals: dict[str, int] = {}
    for module, members in by_module.items():
        if not members:
            errors.append(f"matrix has no {module} cells")
            continue
        total = len(members)
        if sorted(c["shard"] for c in members) != list(range(1, total + 1)) or any(
            c["total"] != total for c in members
        ):
            errors.append(f"{module} cells must carry shard 1..{total} and total={total}")
        totals[module] = total
    return totals, errors


def check_partition(
    selector, packages: set[str], total: int, weights: dict[str, float], label: str
) -> list[str]:
    errors: list[str] = []
    shards = selector.assign_shards(sorted(packages), total, weights)
    seen: dict[str, int] = {}
    for index, shard in enumerate(shards, 1):
        if not shard:
            errors.append(f"{label} shard {index}/{total} is empty")
        for pkg in shard:
            if pkg in seen:
                errors.append(f"{label}: {pkg} in shards {seen[pkg]} and {index}")
            seen[pkg] = index
    missing = sorted(packages - set(seen))
    errors.extend(f"{label}: {pkg} assigned to no shard" for pkg in missing)
    return errors


def main(argv: list[str] | None = None) -> int:
    script_dir = pathlib.Path(__file__).resolve().parent
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--repo-root", type=pathlib.Path, default=script_dir.parent.parent)
    parser.add_argument("--weights", type=pathlib.Path, default=None)
    parser.add_argument(
        "--shards-json",
        required=True,
        help="full-mode matrix JSON as emitted by resolve-go-race-scope.sh",
    )
    args = parser.parse_args(argv)

    repo_root = args.repo_root
    weights_path = args.weights or repo_root / "specs/baselines/go-race-shard-weights.tsv"
    selector = _load_selector(script_dir)
    weights = selector.load_weights(weights_path)
    main_pkgs = live_packages(repo_root / "go", MODULE_PATH, {"tools"})
    tools_pkgs = live_packages(repo_root / "go" / "tools", TOOLS_PATH, set())
    if not main_pkgs or not tools_pkgs:
        print(
            f"verify-go-race-weights: FAIL: found {len(main_pkgs)} main and "
            f"{len(tools_pkgs)} go/tools packages under {repo_root}",
            file=sys.stderr,
        )
        return 1

    totals, matrix_errors = matrix_totals(args.shards_json)
    dead_errors = check_dead_entries(weights, main_pkgs, tools_pkgs)
    partition_errors: list[str] = []
    if not matrix_errors and not dead_errors:
        partition_errors += check_partition(selector, main_pkgs, totals["main"], weights, "go")
        partition_errors += check_partition(selector, tools_pkgs, totals["tools"], weights, "go/tools")
    errors = matrix_errors + dead_errors + partition_errors
    if errors:
        for err in errors:
            print(f"verify-go-race-weights: FAIL: {err}", file=sys.stderr)
        if dead_errors:
            print(
                f"FIX: prune dead rows from {weights_path} in the change that removes the package",
                file=sys.stderr,
            )
        if matrix_errors or partition_errors:
            print(
                "FIX: ensure resolve-go-race-scope.sh emits valid 1..N main/tools shard cells with explicit per-module totals",
                file=sys.stderr,
            )
        return 1
    print(
        f"verify-go-race-weights: ok: {len(weights)} weight entries live; "
        f"{len(main_pkgs)} go packages across {totals['main']} shards and "
        f"{len(tools_pkgs)} go/tools packages across {totals['tools']} shards partition exactly"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
