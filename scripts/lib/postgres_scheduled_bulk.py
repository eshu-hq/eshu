#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Parameterized runner and contract verifier for scheduled PostgreSQL bulk proofs."""

from __future__ import annotations

import argparse
from dataclasses import dataclass
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys

from postgres_scheduled_contract import (
    ADMIN_ENVS,
    BULK_GROUP_TIMEOUTS,
    DATABASES,
    DSNS,
    GROUP_PREAMBLES,
    PACKAGES,
)
from postgres_scheduled_envs import GROUP_EXTRA_ENVS
from postgres_scheduled_fragments import load_inventory
from postgres_scheduled_matrix import NON_BULK_GROUPS
from reducer_contention_events import verify_events as verify_go_events

INVENTORY = Path(__file__).with_name("postgres_scheduled_inventory.json")
ROOT_STORAGE_PACKAGE = "github.com/eshu-hq/eshu/go/internal/storage/postgres"
ADMIN_DSN = "postgres://eshu:change-me@localhost:15432/postgres?sslmode=disable"
DATABASE_NAME_RE = re.compile(r"^[a-z][a-z0-9_]*$")
TEST_NAME_RE = re.compile(r"^Test\w+$")
CONTAINERIMAGE_ARGS = (
    "-args",
    "-containerimage-bootstrap=1",
    "-containerimage-database=eshu_containerimage_scheduled",
)
BULK_GROUPS: tuple[str, ...] = tuple(
    group for group in PACKAGES if group not in NON_BULK_GROUPS
)


@dataclass(frozen=True)
class BulkGroupPlan:
    """Closed execution plan for one scheduled PostgreSQL bulk proof group."""

    group: str
    package: str
    working_dir: str
    package_path: str
    database: str | None
    env: tuple[tuple[str, str], ...]
    preamble_cmds: tuple[tuple[str, ...], ...]
    timeout: str
    selector: str
    extra_args: tuple[str, ...]
    output_name: str


def _unquote_yaml_scalar(value: str) -> str:
    if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
        return value[1:-1]
    return value


def bulk_group_selector(inventory: dict[str, dict[str, object]], group: str) -> str:
    """Return the exact anchored Go -run selector for one bulk group."""
    raw = [
        name
        for row in inventory.values()
        if row.get("group") == group
        for name in row.get("tests", [])
    ]
    if not raw:
        raise ValueError(f"no enrolled tests for bulk group: {group}")
    for name in raw:
        if not isinstance(name, str) or not TEST_NAME_RE.fullmatch(name):
            raise ValueError(f"invalid test identifier in bulk group {group}: {name!r}")
    tests = sorted(set(raw))
    if len(tests) != len(raw):
        raise ValueError(f"duplicate test identifier in bulk group: {group}")
    return "^(" + "|".join(tests) + ")$"


def plan_bulk_group(
    group: str,
    inventory: dict[str, dict[str, object]],
    *,
    dsns: dict[str, str] = DSNS,
    databases: dict[str, str] = DATABASES,
    admin_envs: dict[str, tuple[str, ...]] = ADMIN_ENVS,
    extra_envs: dict[str, tuple[tuple[str, str], ...]] = GROUP_EXTRA_ENVS,
    preambles: dict[str, tuple[str, ...]] = GROUP_PREAMBLES,
    timeouts: dict[str, str] = BULK_GROUP_TIMEOUTS,
) -> BulkGroupPlan:
    """Build the exact execution plan for one bulk proof group."""
    if group not in PACKAGES or group in NON_BULK_GROUPS:
        raise ValueError(f"unknown bulk scheduled PostgreSQL group: {group}")
    package = PACKAGES[group]
    if package == ROOT_STORAGE_PACKAGE:
        raise ValueError(f"root storage -race build outside its legs: scheduled-bulk runs [{group!r}]")
    if "/go/tools/" in package:
        working_dir = "go/tools"
        package_path = "./" + package.split("/go/tools/", 1)[1]
    else:
        working_dir = "go"
        package_path = "./" + package.split("/go/", 1)[1]
    env_pairs: list[tuple[str, str]] = []
    database: str | None = None
    if group in dsns:
        database = databases.get(group)
        if not database or not DATABASE_NAME_RE.fullmatch(database):
            raise ValueError(f"fresh database and DSN mismatch for {group}")
        dsn = f"postgres://eshu:change-me@localhost:15432/{database}?sslmode=disable"
        env_pairs.append((dsns[group], dsn))
        for key, raw_val in extra_envs.get(group, ()):
            env_pairs.append((key, _unquote_yaml_scalar(raw_val)))
    else:
        prefixes = admin_envs.get(group, ())
        if not prefixes:
            raise ValueError(f"missing admin DSN or disposable opt-in for {group}")
        for prefix in prefixes:
            env_pairs.append((f"{prefix}_DSN", ADMIN_DSN))
            env_pairs.append((f"{prefix}_DISPOSABLE", "1"))
    preamble_cmds = tuple(
        tuple(shlex.split(line.strip()))
        for line in preambles.get(group, ())
        if line.strip()
    )
    extra_args = CONTAINERIMAGE_ARGS if group == "containerimage" else ()
    return BulkGroupPlan(
        group=group,
        package=package,
        working_dir=working_dir,
        package_path=package_path,
        database=database,
        env=tuple(env_pairs),
        preamble_cmds=preamble_cmds,
        timeout=timeouts.get(group, "6m"),
        selector=bulk_group_selector(inventory, group),
        extra_args=extra_args,
        output_name=f"{group}.jsonl",
    )


def verify_bulk_groups(
    inventory: dict[str, dict[str, object]],
    *,
    dsns: dict[str, str] = DSNS,
    databases: dict[str, str] = DATABASES,
    admin_envs: dict[str, tuple[str, ...]] = ADMIN_ENVS,
    extra_envs: dict[str, tuple[tuple[str, str], ...]] = GROUP_EXTRA_ENVS,
    preambles: dict[str, tuple[str, ...]] = GROUP_PREAMBLES,
    timeouts: dict[str, str] = BULK_GROUP_TIMEOUTS,
) -> list[BulkGroupPlan]:
    """Validate every bulk group plan and return them in execution order."""
    plans: list[BulkGroupPlan] = []
    seen_dbs: set[str] = set()
    for group in BULK_GROUPS:
        plan = plan_bulk_group(
            group,
            inventory,
            dsns=dsns,
            databases=databases,
            admin_envs=admin_envs,
            extra_envs=extra_envs,
            preambles=preambles,
            timeouts=timeouts,
        )
        if plan.database is not None:
            if plan.database in seen_dbs:
                raise ValueError(f"fresh database collision for {group}: {plan.database}")
            seen_dbs.add(plan.database)
        env_keys = [k for k, _ in plan.env]
        if len(env_keys) != len(set(env_keys)):
            raise ValueError(f"duplicate env key for bulk group {group}")
        plans.append(plan)
    return plans


def check_clean_go_env_and_tree(repo_root: Path, workdir: Path, env: dict[str, str]) -> None:
    """Enforce clean GOFLAGS/GOWORK and clean git status before/after each group."""
    if env.get("GOFLAGS"):
        raise ValueError("GOFLAGS must be empty during scheduled proof run")
    if env.get("GOWORK"):
        raise ValueError("GOWORK must be empty during scheduled proof run")
    go_env = subprocess.run(
        ["go", "env", "GOFLAGS", "GOWORK"],
        cwd=workdir,
        env=env,
        capture_output=True,
        text=True,
        check=True,
    )
    if go_env.stdout.strip():
        raise ValueError(f"effective GOFLAGS/GOWORK must be empty, got {go_env.stdout.strip()!r}")
    git_status = subprocess.run(
        ["git", "-C", str(repo_root), "status", "--porcelain", "--untracked-files=all"],
        env=env,
        capture_output=True,
        text=True,
        check=True,
    )
    if git_status.stdout.strip():
        raise ValueError(f"dirty git checkout detected: {git_status.stdout.strip()}")


def run_bulk_group(
    plan: BulkGroupPlan,
    inventory: dict[str, dict[str, object]],
    *,
    repo_root: Path,
    postgres_container: str,
    runner_temp: Path,
    base_env: dict[str, str] | None = None,
) -> None:
    """Create fresh DB (if isolated), run go test -json, and verify events."""
    env = dict(os.environ if base_env is None else base_env)
    workdir = repo_root / plan.working_dir
    if plan.database is not None:
        subprocess.run(
            [
                "docker",
                "exec",
                postgres_container,
                "psql",
                "-v",
                "ON_ERROR_STOP=1",
                "-U",
                "eshu",
                "-d",
                "postgres",
                "-c",
                f"CREATE DATABASE {plan.database}",
            ],
            env=env,
            check=True,
        )
    group_env = {**env, **dict(plan.env)}
    check_clean_go_env_and_tree(repo_root, workdir, group_env)
    for cmd in plan.preamble_cmds:
        subprocess.run(list(cmd), cwd=workdir, env=group_env, check=True)
    go_cmd = [
        "go",
        "test",
        "-json",
        "-race",
        "-count=1",
        f"-timeout={plan.timeout}",
        plan.package_path,
        "-run",
        plan.selector,
        *plan.extra_args,
    ]
    output_path = runner_temp / plan.output_name
    with output_path.open("w", encoding="utf-8") as stream:
        with subprocess.Popen(
            go_cmd,
            cwd=workdir,
            env=group_env,
            stdout=subprocess.PIPE,
            text=True,
        ) as proc:
            assert proc.stdout is not None
            for line in proc.stdout:
                sys.stdout.write(line)
                sys.stdout.flush()
                stream.write(line)
                stream.flush()
            rc = proc.wait()
    if rc != 0:
        raise ValueError(f"go test failed for bulk group {plan.group} (exit {rc})")
    expected = {
        name
        for row in inventory.values()
        if row["group"] == plan.group
        for name in row["tests"]
    }
    if not verify_go_events(output_path, plan.package, expected, sys.stderr):
        raise ValueError(f"event verification failed for bulk group {plan.group}")
    check_clean_go_env_and_tree(repo_root, workdir, group_env)


def run_bulk_groups(
    *,
    repo_root: Path,
    postgres_container: str,
    runner_temp: Path,
    inventory: dict[str, dict[str, object]] | None = None,
    base_env: dict[str, str] | None = None,
) -> list[BulkGroupPlan]:
    """Execute every enrolled bulk proof group in order, failing closed."""
    inv = load_inventory(INVENTORY) if inventory is None else inventory
    plans = verify_bulk_groups(inv)
    runner_temp.mkdir(parents=True, exist_ok=True)
    for plan in plans:
        print(f"::group::Run {plan.group} proofs", flush=True)
        try:
            run_bulk_group(
                plan,
                inv,
                repo_root=repo_root,
                postgres_container=postgres_container,
                runner_temp=runner_temp,
                base_env=base_env,
            )
        finally:
            print("::endgroup::", flush=True)
    return plans


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo-root", type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument("--postgres-container", required=True)
    parser.add_argument("--runner-temp", type=Path)
    args = parser.parse_args()
    runner_temp = args.runner_temp or Path(os.environ.get("RUNNER_TEMP", ""))
    if not str(runner_temp):
        print("RUNNER_TEMP or --runner-temp is required", file=sys.stderr)
        return 1
    try:
        run_bulk_groups(
            repo_root=args.repo_root,
            postgres_container=args.postgres_container,
            runner_temp=runner_temp,
        )
        return 0
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
