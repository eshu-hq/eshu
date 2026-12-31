#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Fail-closed contract and execution tests for scripts/lib/postgres_scheduled_bulk.py."""

from __future__ import annotations

import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_bulk as BULK  # noqa: E402
import postgres_scheduled_contract as CONTRACT  # noqa: E402
import postgres_scheduled_envs as ENVS  # noqa: E402
import postgres_scheduled_matrix as MATRIX  # noqa: E402
import postgres_scheduled_runner as RUNNER  # noqa: E402


class PostgresScheduledBulkPlanTests(unittest.TestCase):
    """Pin every bulk group's plan, DB isolation, env, preamble, timeout, and args."""

    GOLDEN_PLANS_PATH = Path(__file__).with_name("test-postgres-scheduled-bulk-plans.golden.json")

    @staticmethod
    def _serialize_plans(plans: list[BULK.BulkGroupPlan]) -> list[dict[str, object]]:
        return [
            {
                "group": plan.group,
                "package": plan.package,
                "working_dir": plan.working_dir,
                "package_path": plan.package_path,
                "database": plan.database,
                "env": [[k, v] for k, v in plan.env],
                "preamble_cmds": [list(cmd) for cmd in plan.preamble_cmds],
                "timeout": plan.timeout,
                "extra_args": list(plan.extra_args),
                "output_name": plan.output_name,
            }
            for plan in plans
        ]

    def test_bulk_groups_match_frozen_golden_plans(self) -> None:
        inventory = RUNNER.load_inventory()
        plans = BULK.verify_bulk_groups(inventory)
        golden = json.loads(self.GOLDEN_PLANS_PATH.read_text(encoding="utf-8"))
        self.assertEqual(len(golden), 29)
        self.assertEqual(self._serialize_plans(plans), golden)

        # Seeded RED: dropping a single extra env key or preamble diverges from the frozen golden snapshot.
        dropped_extra = {k: v for k, v in ENVS.GROUP_EXTRA_ENVS.items() if k != "crossplane"}
        mutated_env_plans = BULK.verify_bulk_groups(inventory, extra_envs=dropped_extra)
        self.assertNotEqual(self._serialize_plans(mutated_env_plans), golden)

        dropped_preamble = {k: v for k, v in CONTRACT.GROUP_PREAMBLES.items() if k != "aws_cloud"}
        mutated_preamble_plans = BULK.verify_bulk_groups(inventory, preambles=dropped_preamble)
        self.assertNotEqual(self._serialize_plans(mutated_preamble_plans), golden)

    def test_bulk_groups_cover_all_non_dedicated_groups(self) -> None:
        inventory = RUNNER.load_inventory()
        plans = BULK.verify_bulk_groups(inventory)
        expected_groups = tuple(
            g for g in CONTRACT.PACKAGES if g not in MATRIX.NON_BULK_GROUPS
        )
        self.assertEqual(BULK.BULK_GROUPS, expected_groups)
        self.assertEqual(tuple(p.group for p in plans), expected_groups)
        self.assertEqual(len(plans), len(expected_groups))
        # Every bulk group's JSONL stream is uploaded by the bulk composite action.
        action_text = (ROOT / RUNNER.BULK_ACTION).read_text(encoding="utf-8")
        for plan in plans:
            self.assertIn(f"${{{{ runner.temp }}}}/{plan.output_name}", action_text)
            self.assertNotEqual(plan.package, BULK.ROOT_STORAGE_PACKAGE)
            self.assertEqual(plan.selector, RUNNER.group_selector(inventory, plan.group))
            self.assertEqual(plan.timeout, RUNNER.GROUP_TIMEOUTS.get(plan.group, "6m"))
            env_map = dict(plan.env)
            if plan.group in CONTRACT.DSNS:
                expected_db = CONTRACT.DATABASES[plan.group]
                self.assertEqual(plan.database, expected_db)
                self.assertEqual(
                    env_map[CONTRACT.DSNS[plan.group]],
                    f"postgres://eshu:change-me@localhost:15432/{expected_db}?sslmode=disable",
                )
                for key, raw in ENVS.GROUP_EXTRA_ENVS.get(plan.group, ()):
                    self.assertEqual(env_map[key], raw.strip("'\""))
            else:
                self.assertIsNone(plan.database)
                for prefix in CONTRACT.ADMIN_ENVS[plan.group]:
                    self.assertEqual(env_map[f"{prefix}_DSN"], BULK.ADMIN_DSN)
                    self.assertEqual(env_map[f"{prefix}_DISPOSABLE"], "1")

    def test_special_group_contracts_are_preserved(self) -> None:
        inventory = RUNNER.load_inventory()
        by_group = {p.group: p for p in BULK.verify_bulk_groups(inventory)}
        self.assertEqual(
            by_group["aws_cloud"].preamble_cmds,
            (("sudo", "sysctl", "-w", "net.core.rmem_max=4194304"),),
        )
        self.assertEqual(
            by_group["containerimage"].extra_args,
            (
                "-args",
                "-containerimage-bootstrap=1",
                "-containerimage-database=eshu_containerimage_scheduled",
            ),
        )
        self.assertEqual(by_group["containerimage"].database, "eshu_containerimage_scheduled")
        self.assertEqual(by_group["disposable_gate"].working_dir, "go/tools")
        self.assertEqual(by_group["disposable_gate"].package_path, "./cmd/golden-corpus-gate")
        self.assertEqual(by_group["secret_lines"].timeout, "8m")
        self.assertEqual(by_group["crossplane"].timeout, "7m")
        self.assertEqual(by_group["infra_inventory"].timeout, "7m")

    def test_seeded_plan_mutations_fail_closed(self) -> None:
        inventory = RUNNER.load_inventory()
        # Duplicate database across two bulk groups fails closed.
        dup_dbs = {**CONTRACT.DATABASES, "infra_inventory": CONTRACT.DATABASES["crossplane"]}
        with self.assertRaisesRegex(ValueError, "fresh database collision"):
            BULK.verify_bulk_groups(inventory, databases=dup_dbs)
        # Missing database for DSN group fails closed.
        missing_dbs = {k: v for k, v in CONTRACT.DATABASES.items() if k != "crossplane"}
        with self.assertRaisesRegex(ValueError, "fresh database and DSN mismatch"):
            BULK.verify_bulk_groups(inventory, databases=missing_dbs)
        # Missing admin env for disposable group fails closed.
        missing_admin = {k: v for k, v in CONTRACT.ADMIN_ENVS.items() if k != "secret_lines"}
        with self.assertRaisesRegex(ValueError, "missing admin DSN"):
            BULK.verify_bulk_groups(inventory, admin_envs=missing_admin)
        # Non-bulk group cannot be planned as bulk.
        with self.assertRaisesRegex(ValueError, "unknown bulk"):
            BULK.plan_bulk_group("claim", inventory)


class PostgresScheduledBulkExecutionTests(unittest.TestCase):
    """Exercise run_bulk_group and check_clean_go_env_and_tree with fake docker/go."""

    def _init_repo(self, root: Path) -> None:
        (root / "go").mkdir(parents=True)
        (root / "go/tools").mkdir(parents=True)
        (root / ".gitignore").write_text("go.work\n", encoding="utf-8")
        (root / "go/proof_test.go").write_text("package p\n", encoding="utf-8")
        subprocess.run(["git", "init", "-q"], cwd=root, check=True)
        subprocess.run(["git", "add", "-A"], cwd=root, check=True)
        subprocess.run(
            ["git", "-c", "user.name=Test", "-c", "user.email=t@example.invalid", "commit", "-qm", "init"],
            cwd=root,
            check=True,
        )

    def _write_fake_bin(self, bin_dir: Path, name: str, script: str) -> None:
        path = bin_dir / name
        path.write_text(script, encoding="utf-8")
        path.chmod(path.stat().st_mode | stat.S_IXUSR)

    def test_clean_env_and_tree_guard_rejects_drift_and_goenv(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "checkout"
            self._init_repo(root)
            base_env = {
                k: v for k, v in os.environ.items() if k not in ("GOFLAGS", "GOWORK")
            }
            base_env["GOENV"] = "off"
            BULK.check_clean_go_env_and_tree(root, root / "go", base_env)

            with self.assertRaisesRegex(ValueError, "GOFLAGS"):
                BULK.check_clean_go_env_and_tree(root, root / "go", {**base_env, "GOFLAGS": "-v"})
            with self.assertRaisesRegex(ValueError, "GOWORK"):
                BULK.check_clean_go_env_and_tree(root, root / "go", {**base_env, "GOWORK": "on"})

            goenv_file = Path(tmp) / "go-env"
            goenv_file.write_text("GOFLAGS=-run=^$\n", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "effective GOFLAGS/GOWORK"):
                BULK.check_clean_go_env_and_tree(root, root / "go", {**base_env, "GOENV": str(goenv_file)})

            (root / "go/proof_test.go").write_text("package p // dirty\n", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "dirty git checkout"):
                BULK.check_clean_go_env_and_tree(root, root / "go", base_env)
            (root / "go/proof_test.go").write_text("package p\n", encoding="utf-8")

            (root / "go/untracked.go").write_text("package p\n", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "dirty git checkout"):
                BULK.check_clean_go_env_and_tree(root, root / "go", base_env)
            (root / "go/untracked.go").unlink()

            (root / "go.work").write_text("go 1.26.9\n", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "effective GOFLAGS/GOWORK"):
                BULK.check_clean_go_env_and_tree(root, root / "go", base_env)

    def test_run_bulk_group_creates_db_isolates_env_and_verifies_events(self) -> None:
        inventory = RUNNER.load_inventory()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "checkout"
            self._init_repo(root)
            bin_dir = Path(tmp) / "bin"
            bin_dir.mkdir()
            log_file = Path(tmp) / "invocations.log"
            runner_temp = Path(tmp) / "runner-temp"
            runner_temp.mkdir()

            self._write_fake_bin(
                bin_dir,
                "docker",
                f"#!/usr/bin/env bash\nprintf 'docker %s\\n' \"$*\" >> {log_file}\n",
            )
            self._write_fake_bin(
                bin_dir,
                "go",
                f"""#!/usr/bin/env bash
if [[ "$1" == "env" ]]; then
  exit 0
fi
printf 'go cwd=%s dsn=%s disp=%s args=%s\\n' "$PWD" "${{ESHU_CROSSPLANE_REDRIVE_PROOF_DSN:-${{ESHU_TEST_DRAIN_RESIDUAL_POSTGRES_DSN:-}}}}" "${{ESHU_CROSSPLANE_REDRIVE_PROOF_DISPOSABLE:-${{ESHU_TEST_DRAIN_RESIDUAL_POSTGRES_DISPOSABLE:-}}}}" "$*" >> {log_file}
python3 - <<'PY' "$FAKE_PKG" "$FAKE_TESTS"
import json, sys
pkg = sys.argv[1]
tests = sys.argv[2].split(",")
for name in tests:
    print(json.dumps({{"Action": "run", "Package": pkg, "Test": name}}))
    print(json.dumps({{"Action": "pass", "Package": pkg, "Test": name}}))
print(json.dumps({{"Action": "pass", "Package": pkg}}))
PY
""",
            )
            base_env = {
                k: v for k, v in os.environ.items() if k not in ("GOFLAGS", "GOWORK")
            }
            base_env["PATH"] = f"{bin_dir}:{base_env['PATH']}"

            # Isolated DB group: crossplane
            cp_plan = BULK.plan_bulk_group("crossplane", inventory)
            cp_tests = sorted(
                t for r in inventory.values() if r["group"] == "crossplane" for t in r["tests"]
            )
            BULK.run_bulk_group(
                cp_plan,
                inventory,
                repo_root=root,
                postgres_container="pg-cid",
                runner_temp=runner_temp,
                base_env={**base_env, "FAKE_PKG": cp_plan.package, "FAKE_TESTS": ",".join(cp_tests)},
            )
            self.assertTrue((runner_temp / "crossplane.jsonl").is_file())

            # Admin DSN + nested go/tools group: disposable_gate
            dg_plan = BULK.plan_bulk_group("disposable_gate", inventory)
            dg_tests = sorted(
                t for r in inventory.values() if r["group"] == "disposable_gate" for t in r["tests"]
            )
            BULK.run_bulk_group(
                dg_plan,
                inventory,
                repo_root=root,
                postgres_container="pg-cid",
                runner_temp=runner_temp,
                base_env={**base_env, "FAKE_PKG": dg_plan.package, "FAKE_TESTS": ",".join(dg_tests)},
            )
            self.assertTrue((runner_temp / "disposable_gate.jsonl").is_file())

            log = log_file.read_text(encoding="utf-8")
            self.assertIn("docker exec pg-cid psql -v ON_ERROR_STOP=1 -U eshu -d postgres -c CREATE DATABASE eshu_crossplane_scheduled", log)
            self.assertEqual(log.count("CREATE DATABASE"), 1)
            self.assertIn("eshu_crossplane_scheduled?sslmode=disable disp=1", log)
            self.assertIn("go/tools dsn=postgres://eshu:change-me@localhost:15432/postgres?sslmode=disable disp=1", log)
            self.assertIn("-timeout=7m ./internal/storage/postgres/crossplane", log)
            self.assertIn("-timeout=6m ./cmd/golden-corpus-gate", log)

            # Missing test event fails verification closed.
            with self.assertRaisesRegex(ValueError, "event verification failed"):
                BULK.run_bulk_group(
                    cp_plan,
                    inventory,
                    repo_root=root,
                    postgres_container="pg-cid",
                    runner_temp=runner_temp,
                    base_env={**base_env, "FAKE_PKG": cp_plan.package, "FAKE_TESTS": cp_tests[0]},
                )


if __name__ == "__main__":
    unittest.main()
