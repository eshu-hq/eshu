#!/usr/bin/env python3
"""Run production fan-in shell against good and hostile shard evidence."""

import ast
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import textwrap
import sys
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

from live_tests_proof_enum import LS_FILES_ARGS, is_proof_path  # noqa: E402
WORKFLOW = ROOT / ".github/workflows/postgres-and-concurrency.yml"


def step_script(name: str) -> str:
    """Extract the production literal run block for the named step in live-backend."""
    live_backend = WORKFLOW.read_text().split("\n  live-backend-static-mirror:\n", 1)[1]
    tail = live_backend.split(f"- name: {name}\n", 1)[1]
    match = re.search(r"        run: \|\n((?:          [^\n]*\n)+)", tail)
    if match is None:
        raise ValueError(f"missing run block: {name}")
    return textwrap.dedent(match.group(1))


def glob_match(pattern: str, rel: str) -> bool:
    """Match a registry glob: ** crosses directories, * stays in one segment.

    A leading `**/` also matches no directory, so `**/*.go` matches a root file.
    """
    regex = re.escape(pattern).replace(r"\*\*/", "\1").replace(r"\*\*", "\0").replace(r"\*", "[^/]*").replace("\0", ".*").replace("\1", "(?:.*/)?")
    return re.fullmatch(regex, rel) is not None


def readiness_drift_closure() -> set[str]:
    """Return the drift script, its stubs' real targets and their scripts/lib imports."""
    lib = ROOT / "scripts/lib"
    entries = ["scripts/generate/live-postgres-readiness.py",
               "scripts/lib/live_postgres_readiness_results.py",
               "scripts/verify/live-tests-ledger.py"]
    seen = {"scripts/verify/live-postgres-readiness-drift.sh",
            "scripts/tests/test-verify-live-postgres-readiness-drift.sh",
            "scripts/verify/live-tests-ledger.sh"}
    pending = list(entries)
    while pending:
        rel = pending.pop()
        if rel in seen:
            continue
        seen.add(rel)
        for node in ast.walk(ast.parse((ROOT / rel).read_text())):
            names = []
            if isinstance(node, ast.Import):
                names = [alias.name for alias in node.names]
            elif isinstance(node, ast.ImportFrom) and node.module and node.level == 0:
                names = [node.module]
            for module in names:
                if (lib / f"{module}.py").is_file():
                    pending.append(f"scripts/lib/{module}.py")
    return seen


class FanInTest(unittest.TestCase):
    """Check aggregate outcomes and real ledger accounting."""

    def test_local_registry_runs_the_same_runner_probes(self) -> None:
        """Registry-selected local proof includes every hosted runner probe."""
        registry = (ROOT / "specs/ci/gates.d/gates-09.yaml").read_text()
        gate = registry.split("  - id: live-backend-static-mirror", 1)[1].split("\n  - id:", 1)[0]
        command = re.search(r'      test_command: "([^"\n]+)"', gate)
        self.assertIsNotNone(command)
        expected = ["scripts/verify/live-postgres-readiness-drift.sh",
                    "scripts/tests/test-verify-live-postgres-readiness-drift.sh",
                    "scripts/tests/test-generate-live-postgres-readiness.sh",
                    "scripts/tests/test-live-postgres-readiness-child-env.py",
                    "scripts/tests/test-live-postgres-readiness-gen-fragments.py",
                    "scripts/tests/test-live-postgres-readiness-gen-render.py",
                    "scripts/tests/test-live-postgres-readiness-gen-scan.py",
                    "scripts/tests/test-live-postgres-readiness-shards.py",
                    "scripts/tests/test-live-postgres-readiness-shards.py",
                    "scripts/tests/suites/test-live-postgres-readiness-tests.sh",
                    "scripts/tests/suites/test-verify-live-tests-ledger.sh",
                    "scripts/tests/suites/test-run-live-backend-tests.sh",
                    "scripts/tests/test-live-backend-shards.py",
                    "scripts/tests/test-live-backend-lifecycle.py",
                    "scripts/tests/test-live-backend-workflow.py",
                    "scripts/tests/test-postgres-scheduled-bulk.py",
                    "scripts/tests/test-postgres-scheduled-contract.py",
                    "scripts/tests/test-postgres-scheduled-workflow.py",
                    "scripts/tests/test-postgres-scheduled-preambles.py",
                    "scripts/tests/test-postgres-scheduled-runner.py",
                    "scripts/tests/test-postgres-scheduled-matrix.py",
                    "scripts/tests/test-postgres-scheduled-fragments.py",
                    "scripts/tests/test-postgres-scheduled-ledger-policy.py",
                    "scripts/tests/test-reducer-contention-events.py",
                    "scripts/tests/test-reducer-contention-shard-cases.py",
                    "scripts/tests/test-reducer-contention-split-cases.py",
                    "scripts/tests/test-delta-union-scheduled.py",
                    "scripts/tests/test-remote-e2e-hosted-compose-render.sh"]
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            calls = root / "calls"
            for binary in ("bash", "python3"):
                shim = root / binary
                shim.write_text('#!/bin/sh\nprintf "%s\\n" "$1" >>"$PROBE_CALLS"\n')
                shim.chmod(0o755)
            result = subprocess.run(["/bin/bash", "-ec", command.group(1)],
                                    cwd=ROOT, check=False,
                                    env=dict(os.environ, PATH=str(root), PROBE_CALLS=str(calls)))
            self.assertEqual(result.returncode, 0)
            local_probes = calls.read_text().splitlines()
            self.assertEqual(local_probes, expected)
        workflow = (ROOT / ".github/workflows/postgres-and-concurrency.yml").read_text()
        mirror = workflow.split("  live-backend-static-mirror:\n", 1)[1].split("\n  live-backend-shards:\n", 1)[0]
        after_ledger = mirror.split("Verify live-postgres readiness registration drift", 1)[1]
        hosted_probes = re.findall(
            r"(?:^|\s)(?:bash|python3)\s+(scripts/(?:verify|tests)/[^\s\"']+)",
            after_ledger,
        )
        self.assertEqual(hosted_probes, local_probes)

    def test_static_mirror_runs_the_readiness_drift_gate(self) -> None:
        """The hosted mirror runs the drift gate and its self-test unguarded (#11816)."""
        source = WORKFLOW.read_text()
        mirror = source.split("  live-backend-static-mirror:\n", 1)[1].split("  live-backend-shards:\n", 1)[0]
        for name, command in (
                ("Verify live-postgres readiness registration drift",
                 "bash scripts/verify/live-postgres-readiness-drift.sh"),
                ("Test the readiness drift verifier",
                 "bash scripts/tests/test-verify-live-postgres-readiness-drift.sh"),
                ("Test the readiness hermetic checkout wiring",
                 "python3 scripts/tests/test-live-postgres-readiness-shards.py -k WorkflowWiringTest")):
            self.assertIn(f"      - name: {name}\n", mirror)
            step = mirror.split(f"      - name: {name}\n", 1)[1].split("      - name:", 1)[0]
            active = [line.strip() for line in step.splitlines()
                      if line.strip() and not line.strip().startswith("#")]
            self.assertEqual(active, [f"run: {command}"])
        gen_tests = step_script("Test the readiness generator and helpers").splitlines()
        self.assertEqual(gen_tests, [
            "bash scripts/tests/test-generate-live-postgres-readiness.sh",
            "python3 scripts/tests/test-live-postgres-readiness-child-env.py",
            "python3 scripts/tests/test-live-postgres-readiness-gen-fragments.py",
            "python3 scripts/tests/test-live-postgres-readiness-gen-render.py",
            "python3 scripts/tests/test-live-postgres-readiness-gen-scan.py",
        ])

    def test_static_mirror_runs_the_live_backend_runner_unguarded(self) -> None:
        """The live-backend runner step cannot skip, waive, or change shells (#13712)."""
        source = WORKFLOW.read_text()
        mirror = source.split("  live-backend-static-mirror:\n", 1)[1].split("  live-backend-shards:\n", 1)[0]
        name = "Test the live-backend runner"
        self.assertIn(f"      - name: {name}\n", mirror)
        step = mirror.split(f"      - name: {name}\n", 1)[1].split("      - name:", 1)[0]
        active = [line.strip() for line in step.splitlines()
                  if line.strip() and not line.strip().startswith("#")]
        self.assertFalse(any(line.startswith("continue-on-error:") for line in active), active)
        self.assertFalse(any(line.startswith("if:") for line in active), active)
        shells = [line for line in active if line.startswith("shell:")]
        self.assertTrue(all(line == "shell: bash" for line in shells), shells)
        self.assertTrue(any(line.startswith("run:") for line in active), active)

    def test_readiness_drift_import_closure_selects_the_mirror(self) -> None:
        """Every file the drift gate reads selects the mirror row and job (#11816)."""
        closure = readiness_drift_closure()
        self.assertIn("scripts/lib/live_postgres_readiness_gen_scan.py", closure)
        self.assertIn("scripts/lib/live_tests_registry.py", closure)
        registry = (ROOT / "specs/ci/gates.d/gates-09.yaml").read_text()
        gate = registry.split("  - id: live-backend-static-mirror", 1)[1].split("\n  - id:", 1)[0]
        block = gate.split("    triggers:\n", 1)[1].split("    local:\n", 1)[0]
        triggers = re.findall(r'(?m)^      - "([^"]+)"$', block)
        inventory = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text()
        paths = re.findall(r"(?m)^  - (\S+)$", inventory.split("  paths:\n", 1)[1].split("\n  jobs:", 1)[0])
        for name, patterns in (("registry triggers", triggers), ("inventory paths", paths)):
            with self.subTest(source=name):
                unmatched = [rel for rel in sorted(closure)
                             if not any(glob_match(pattern, rel) for pattern in patterns)]
                self.assertEqual(unmatched, [])

    def gate_triggers_and_fragment_paths(self) -> dict[str, list[str]]:
        """Return the mirror gate triggers and the live-backend fragment paths."""
        registry = (ROOT / "specs/ci/gates.d/gates-09.yaml").read_text()
        gate = registry.split("  - id: live-backend-static-mirror", 1)[1].split("\n  - id:", 1)[0]
        block = gate.split("    triggers:\n", 1)[1].split("    local:\n", 1)[0]
        inventory = (ROOT / "specs/ci/pr-workflows.d/postgres-and-concurrency.yml").read_text()
        return {
            "registry triggers": re.findall(r'(?m)^      - "([^"]+)"$', block),
            "inventory paths": [p.strip("'\"") for p in re.findall(
                r"(?m)^  - (\S+)$", inventory.split("  paths:\n", 1)[1].split("\n  jobs:", 1)[0])],
        }

    def test_proof_file_outside_go_selects_the_mirror(self) -> None:
        """Every proof path the verifier classifies selects the mirror row and job (#12585)."""
        planted = ["sdk/go/x/a_proof_test.go", "tools/a_proof_test.go", "tests/a/b_proof_test.go",
                   "examples/a/b_proof_test.go", "a_proof_test.go", "sdk/go/zz_Proof_test.go",
                   "zz_Proof_test.go", "tools/x/zz_Proof_test.go", "sdk/go/x/zz_PROOF_test.go",
                   "sdk/go/x/zz_proof_Test.go", "sdk/go/x/zz_PROOF_TEST.go"]
        for rel in planted:
            self.assertTrue(is_proof_path(rel), rel)
        for name, patterns in self.gate_triggers_and_fragment_paths().items():
            with self.subTest(source=name):
                unmatched = [rel for rel in planted if not any(glob_match(p, rel) for p in patterns)]
                self.assertEqual(unmatched, [])

    def test_every_listing_pathspec_has_a_trigger(self) -> None:
        """Each git ls-files pathspec the verifier lists needs a trigger that covers it (#12585)."""
        required = {"go/": "go/**", "*.go": "**/*.go"}
        specs = [arg for arg in LS_FILES_ARGS if not arg.startswith("-")]
        self.assertEqual(sorted(specs), sorted(required))
        for name, patterns in self.gate_triggers_and_fragment_paths().items():
            for spec in specs:
                with self.subTest(source=name, pathspec=spec):
                    self.assertIn(required[spec], patterns)

    def test_selection_wiring(self) -> None:
        """Skip runner allocation only for a legitimate idle selection."""
        source = WORKFLOW.read_text()
        selected = "(github.event_name != 'schedule') && (github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'live-backend-shards'))"
        predicate = "${{ " + selected + " }}"
        matrix = source.split("  live-backend-shards:\n", 1)[1].split("  live-backend:\n", 1)[0]
        aggregate = source.split("  live-backend:\n", 1)[1].split("\n  tlc-self-test:\n", 1)[0]
        self.assertIn("    if: " + predicate + "\n", matrix)
        self.assertIn("    if: ${{ (github.event_name != 'schedule') && ((github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'live-backend')) && (always())) }}\n", aggregate)
        self.assertIn("    needs: [live-backend-shards]\n", aggregate)
        self.assertNotIn("queue-selection", aggregate)

    def test_nornicdb_shard_is_off_and_the_aggregate_agrees(self) -> None:
        """The matrix drops shard 1/4 and the aggregate skips exactly that shard."""
        source = WORKFLOW.read_text()
        self.assertRegex(source, r"(?m)^        shard: \[2, 3, 4\]$")
        script = step_script("Verify complete live-backend coverage")
        self.assertIn("expand --backend neo4j", script)
        self.assertEqual(script.count("--skip-shard 1/4"), 2)

    def test_selected_and_idle_outcomes_fail_closed(self) -> None:
        """Execute the actual aggregate gate for every outcome combination."""
        script = step_script("Require every shard to succeed")
        for shard in ("success", "failure", "cancelled", "skipped", ""):
            with self.subTest(shard=shard):
                result = subprocess.run(["bash", "-e", "-o", "pipefail", "-c", script],
                                        env=dict(os.environ, SHARD_RESULT=shard),
                                        capture_output=True, check=False)
                self.assertEqual(result.returncode == 0, shard == "success")

    def test_real_coverage_gate_rejects_missing_duplicate_and_stale_reports(self) -> None:
        script = step_script("Verify complete live-backend coverage")
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            for directory in ("scripts", "specs", "go"):
                (root / directory).symlink_to(ROOT / directory)
            subprocess.run(["git", "init", "-q", str(root)], check=True)
            subprocess.run(["git", "-C", str(root), "-c", "user.name=Fixture", "-c",
                            "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "fixture"], check=True)
            head = subprocess.check_output(["git", "-C", str(root), "rev-parse", "HEAD"], text=True).strip()
            deploy_dir = root / "deploy" / "compose"
            deploy_dir.mkdir(parents=True)
            (deploy_dir / "docker-compose.live-backend-neo4j.yml").write_text("services: {}\n")
            plan = subprocess.check_output(
                ["bash", str(ROOT / "scripts/run/live-backend-tests.sh")],
                env=dict(os.environ, ESHU_LIVE_RUNNER_SELFTEST="plan", ESHU_DEPLOY_CHECKOUT=str(root / "deploy")),
                text=True,
            )
            plan_path = root / "full.plan"
            plan_path.write_text(plan)
            helper = ROOT / "scripts/lib/live_backend_shards.py"
            # Shard 1/4 is the NornicDB leg, off by owner order (2026-11-05):
            # CI runs and uploads only shards 2/4 to 4/4.
            for shard in range(2, 5):
                selected = subprocess.check_output(["python3", str(helper), "plan", "--shard", f"{shard}/4"],
                                                   input=plan, text=True).splitlines()
                events = root / f"{shard}.jsonl"
                events.write_text("".join(json.dumps({"run": line, "status": 0, "setup_seconds": 0,
                                                       "test_seconds": 0, "cleanup_seconds": 0}) + "\n" for line in selected))
                report = root / "live-backend-reports" / str(shard) / "live-backend-result.json"
                subprocess.run(["python3", str(helper), "report", "--head", head, "--shard", f"{shard}/4",
                                "--plan", str(plan_path), "--events", str(events), "--output", str(report)],
                               check=True, capture_output=True)
            report = root / "live-backend-reports/4/live-backend-result.json"
            original = report.read_text()
            def invoke() -> subprocess.CompletedProcess[str]:
                return subprocess.run(["bash", "-e", "-o", "pipefail", "-c", script], cwd=root,
                                      capture_output=True, text=True, check=False)
            self.assertEqual(invoke().returncode, 0)
            report.unlink()
            self.assertNotEqual(invoke().returncode, 0)
            report.write_text(original)
            for field, value in (("head", "a" * 40), ("shard", "3/4"), ("runs", []), ("ok", False)):
                with self.subTest(field=field):
                    bad = json.loads(original)
                    bad[field] = value
                    report.write_text(json.dumps(bad))
                    self.assertNotEqual(invoke().returncode, 0)
            report.write_text(original)
            self.assertEqual(invoke().returncode, 0)
            # A stray report for the skipped NornicDB shard is a rejected
            # candidate: it cannot stand in for an active shard, so removing
            # shard 4/4 with the stray present still fails.
            stray = root / "live-backend-reports/1/live-backend-result.json"
            stray.parent.mkdir(parents=True)
            stray.write_text(original.replace('"shard": "4/4"', '"shard": "1/4"'))
            report.unlink()
            self.assertNotEqual(invoke().returncode, 0)
            report.write_text(original)
            stray.unlink()
            self.assertEqual(invoke().returncode, 0)


if __name__ == "__main__":
    unittest.main()
