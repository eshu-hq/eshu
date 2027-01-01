#!/usr/bin/env python3
"""Focused contract tests for live-postgres-readiness shard coverage.

Partitioning itself is exercised on synthetic flat plans; every TSV-level
check runs against the live `list-packages` output, so enrollment changes
cannot stale these tests. The v1 time-balance and weights-refresh cases live
in `lib/live_postgres_readiness_balance_cases.py`; the budget and drift gates
on the model CI cuts live in `lib/live_postgres_readiness_weights_budget_cases.py`;
the clock-timed row admission (#9348) lives in
`lib/live_postgres_readiness_row_clock_cases.py`. All run here too.
"""

from __future__ import annotations

import importlib.util
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest


LIB = Path(__file__).parents[1] / "lib"
SCRIPT = LIB / "live_postgres_readiness_shards.py"
SPEC = importlib.util.spec_from_file_location("live_postgres_readiness_shards", SCRIPT)
assert SPEC is not None and SPEC.loader is not None
shards = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = shards
SPEC.loader.exec_module(shards)
sys.path.insert(0, str(LIB))
from live_postgres_readiness_balance_cases import (  # noqa: E402,F401
    BalanceContractTest, RefreshTest, synthetic_v1_document)
from live_postgres_readiness_v2_cases import (  # noqa: E402,F401
    ActiveDefaultTest, V2ModelTest, V2ReportTest)
from live_postgres_readiness_v2_planner_cases import (  # noqa: E402,F401
    V2PlannerEquivalenceTest)
from live_postgres_readiness_weights_budget_cases import (  # noqa: E402,F401
    ActiveBudgetContractTest)
from live_postgres_readiness_row_clock_cases import (  # noqa: E402,F401
    RowClockAdmissionTest)
from live_postgres_readiness_weights_delta_cases import (  # noqa: E402,F401
    BaseResolutionTest, ChangeDriftNoticeTest, DeltaGateTest, LoadBaseDriftTest,
    PoolSignalAnnotationTest, WorkflowWiringTest)
import live_postgres_readiness_row_split as row_split  # noqa: E402
import live_postgres_readiness_v2 as v2  # noqa: E402
import live_postgres_readiness_weights as wt  # noqa: E402

HEAD = "a" * 40


def run(package: str, test: str) -> str:
    """Build one canonical flat plan line."""
    return f"{package}|{test}"


class ShardContractTest(unittest.TestCase):
    """Exercise planner and fail-closed shard accounting."""

    def test_failed_package_upload_includes_hidden_streams(self) -> None:
        """Keep failure logs discoverable without widening the upload path."""
        workflow = (SCRIPT.parents[2] / ".github/workflows/postgres-and-concurrency.yml").read_text(
            encoding="utf-8")
        owner = workflow.split("\n  live-postgres-readiness-shards:\n", 1)[1]
        owner = owner.split("\n  live-postgres-readiness:\n", 1)[0]
        marker = "\n      - name: Upload failed-package event streams\n"
        self.assertEqual(owner.count(marker), 1)
        step = owner.split(marker, 1)[1].split("\n      - name:", 1)[0]
        self.assertIn("        uses: ./.github/actions/retry-upload-artifact\n", step)
        wrapper = (SCRIPT.parents[2] / ".github/actions/retry-upload-artifact/action.yml").read_text(
            encoding="utf-8")
        uses = re.findall(r"(?m)^      uses: (\S+)", wrapper)
        self.assertEqual(
            uses,
            ["actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9"] * 3,
            "every retry attempt must pin upload-artifact@v7.0.2",
        )
        self.assertEqual(
            len(re.findall(r"(?m)^        path: \$\{\{ inputs\.path \}\}\n", wrapper)),
            3,
            "every retry attempt must forward the upload path",
        )
        self.assertEqual(
            len(
                re.findall(
                    r"(?m)^        include-hidden-files: \$\{\{ inputs\.include-hidden-files \}\}\n",
                    wrapper,
                )
            ),
            3,
            "every retry attempt must forward include-hidden-files",
        )
        self.assertRegex(step, r"(?m)^        if: .*(failure\(\)|!cancelled\(\))")
        with_block = step.split("\n        with:\n", 1)[1]
        with_block = re.split(r"\n        \S", with_block, maxsplit=1)[0]
        inputs = dict(re.findall(r"(?m)^          ([a-z-]+): ([^\n]+)$", with_block))
        self.assertEqual(inputs.get("path"), ".readiness-debug/")
        self.assertIn(inputs.get("include-hidden-files"), ("true", "'true'"))

    @classmethod
    def setUpClass(cls) -> None:
        proc = subprocess.run([sys.executable, str(LIB / "live_postgres_readiness_results.py"),
                               "list-packages"], text=True, capture_output=True, check=False,
                              cwd=Path(__file__).parent)
        assert proc.returncode == 0, proc.stderr
        cls.full_tsv_text = proc.stdout
        cls.full_rows = proc.stdout.splitlines()
        cls.full_tests: dict[str, list[str]] = {}
        for row in cls.full_rows:
            package, _, names = row.split("\t")
            cls.full_tests[package] = names.split(" ")
        cls.flat = [f"{package}|{test}" for package, tests in cls.full_tests.items()
                    for test in tests]
        cls.document = synthetic_v1_document(cls.flat)
        cls.weights = wt.weights_from_json(cls.document)

    def setUp(self) -> None:
        self.plan = [run("./internal/query", f"TestShard{letter}Live")
                     for letter in "ABCDEFGH"]
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.legacy_weights_path = self.directory / "legacy.json"
        self.legacy_weights_path.write_text(json.dumps(self.document), encoding="utf-8")

    def invoke(self, *args: str, input_text: str | None = None) -> subprocess.CompletedProcess[str]:
        """Run the public command line against the legacy model under test."""
        arguments = list(args)
        if "--weights" not in arguments:
            arguments[1:1] = ["--weights", str(self.legacy_weights_path)]
        return subprocess.run([sys.executable, str(SCRIPT), *arguments], input=input_text,
                              text=True, capture_output=True, check=False)

    def write_full_tsv(self) -> Path:
        """Write the live full list-packages TSV."""
        path = self.directory / "full.tsv"
        path.write_text(self.full_tsv_text, encoding="utf-8")
        return path

    def manifest_text(self, shard: str, statuses: dict[str, int] | None = None) -> str:
        """Render a runner manifest for the shard's live assigned tests."""
        selected = shards.partition_runs(self.flat, shard, self.weights)
        by_package: dict[str, list[str]] = {}
        for line in selected:
            package, test = line.split("|")
            by_package.setdefault(package, []).append(test)
        statuses = statuses or {}
        return "".join(
            f"{package}|{statuses.get(package, 0)}|{','.join(tests)}\n"
            for package, tests in by_package.items())

    def write_manifest(self, shard: str, statuses: dict[str, int] | None = None) -> Path:
        """Write a runner manifest for the shard's live assigned tests."""
        path = self.directory / f"manifest-{shard[0]}.tsv"
        path.write_text(self.manifest_text(shard, statuses), encoding="utf-8")
        return path

    def write_report(self, shard: str, statuses: dict[str, int] | None = None,
                     head: str = HEAD) -> Path:
        """Run the report CLI and leave parseable evidence even on failure."""
        report_path = self.directory / f"{shard[0]}-report.json"
        result = self.invoke("report", "--head", head, "--shard", shard,
                             "--plan", str(self.write_full_tsv()),
                             "--manifest", str(self.write_manifest(shard, statuses)),
                             "--output", str(report_path))
        self.assertTrue(report_path.exists(), result.stderr)
        return report_path

    def good_reports(self) -> list[Path]:
        """Create successful evidence for all four shards."""
        return [self.write_report(shard)
                for shard in ("1/4", "2/4", "3/4", "4/4")]

    def verify(self, reports: list[Path]) -> subprocess.CompletedProcess[str]:
        """Invoke the aggregate coverage gate."""
        return self.invoke("verify", "--head", HEAD, "--plan", str(self.write_full_tsv()),
                           *[str(report) for report in reports])

    def subset_tests(self, shard: str) -> list[str]:
        """Read back the shard TSV subset as flat package|test lines."""
        result = self.invoke("plan", "--shard", shard, input_text=self.full_tsv_text)
        self.assertEqual(result.returncode, 0, result.stderr)
        flat: list[str] = []
        for row in result.stdout.splitlines():
            package, pattern, names = row.split("\t")
            tests = names.split(" ")
            self.assertEqual(pattern, f"^({'|'.join(tests)})$")
            full = self.full_tests[package]
            positions = [full.index(test) for test in tests]
            self.assertEqual(positions, sorted(positions))
            flat.extend(f"{package}|{test}" for test in tests)
        return flat

    def test_equal_cost_runs_split_evenly_into_contiguous_shards(self) -> None:
        """Eight runs priced alike cut into four adjacent pairs, the one optimum."""
        self.assertEqual(shards.partition_runs(self.plan, "all", self.weights), self.plan)
        self.assertEqual(shards.partition_runs(self.plan, "1/4", self.weights), self.plan[0:2])
        self.assertEqual(shards.partition_runs(self.plan, "2/4", self.weights), self.plan[2:4])
        self.assertEqual(shards.partition_runs(self.plan, "3/4", self.weights), self.plan[4:6])
        self.assertEqual(shards.partition_runs(self.plan, "4/4", self.weights), self.plan[6:8])

    def test_partition_union_covers_plan_for_uneven_counts(self) -> None:
        for extra in range(4, 9):
            expanded = [*self.plan, *(run("./internal/query", f"TestFuture{i}Live")
                                       for i in range(extra))]
            assigned = [line for shard in ("1/4", "2/4", "3/4", "4/4")
                        for line in shards.partition_runs(expanded, shard, self.weights)]
            self.assertCountEqual(assigned, expanded)

    def test_degenerate_plan_fails_closed_instead_of_running_three_shards(self) -> None:
        tiny = self.plan[:3]
        with self.assertRaises(ValueError):
            shards.partition_runs(tiny, "4/4", self.weights)

    def test_invalid_plan_and_shard_fail(self) -> None:
        for plan, shard in (([], "all"), (self.plan * 2, "all"),
                            (["bad"], "all"), (["./x|bad-name"], "all"),
                            (self.plan, "5/4")):
            with self.subTest(plan=plan, shard=shard), self.assertRaises(ValueError):
                shards.partition_runs(plan, shard, self.weights)

    def test_plan_cli_partitions_live_tsv_without_loss(self) -> None:
        assigned = [line for shard in ("1/4", "2/4", "3/4", "4/4")
                    for line in self.subset_tests(shard)]
        self.assertCountEqual(assigned, self.flat)

    def test_plan_cli_rejects_drift_and_bad_shard(self) -> None:
        drifted = self.full_tsv_text.replace(self.flat[0].split("|")[1], "TestDriftLive", 1)
        self.assertNotEqual(
            self.invoke("plan", "--shard", "1/4", input_text=drifted).returncode, 0)
        self.assertNotEqual(
            self.invoke("plan", "--shard", "0/4", input_text=self.full_tsv_text).returncode, 0)
        self.assertNotEqual(
            self.invoke("plan", "--shard", "1/4", input_text="bad\trow\n").returncode, 0)

    def over_budget_weights(self, runs: list[str], seconds: float) -> "wt.Weights":
        import live_postgres_readiness_weights as weights_lib
        return weights_lib.Weights(
            source_runs=(), fixed=0, cold=0, default_test=10, default_package=0,
            package={}, test={line: int(seconds * 10) for line in runs})

    def test_over_budget_package_row_splits_with_union_and_order(self) -> None:
        runs = [run("./internal/storage/postgres", f"TestHeavy{letter}Live")
                for letter in "ABCD"]
        weights = self.over_budget_weights(runs, 300.0)
        rows = shards.subset_tsv(runs, "all", weights)
        self.assertEqual(len(rows), 2)
        flat: list[str] = []
        for row in rows:
            package, pattern, names = row.split("\t")
            tests = names.split(" ")
            self.assertEqual(package, "./internal/storage/postgres")
            self.assertEqual(pattern, f"^({'|'.join(tests)})$")
            flat.extend(f"{package}|{test}" for test in tests)
        self.assertEqual(flat, runs)

    def test_under_budget_package_stays_single_row(self) -> None:
        runs = [run("./internal/query", f"TestLight{letter}Live") for letter in "ABCD"]
        weights = self.over_budget_weights(runs, 1.0)
        rows = shards.subset_tsv(runs, "all", weights)
        self.assertEqual(len(rows), 1)

    def test_single_over_budget_test_stays_whole(self) -> None:
        runs = [run("./internal/query", "TestGiantLive")]
        weights = self.over_budget_weights(runs, 1000.0)
        rows = shards.subset_tsv(runs, "all", weights)
        self.assertEqual(len(rows), 1)

    def test_live_shard_postgres_row_splits(self) -> None:
        weights = wt.load_weights()
        weights_arg = str(wt.WEIGHTS_PATH)
        postgres_rows: list[str] = []
        for shard in [f"{index}/{weights.shard_count}"
                      for index in range(1, weights.shard_count + 1)]:
            rows = self.invoke("plan", "--weights", weights_arg,
                               "--shard", shard,
                               input_text=self.full_tsv_text)
            self.assertEqual(rows.returncode, 0, rows.stderr)
            shard_rows = rows.stdout.splitlines()
            shard_postgres = [
                row for row in shard_rows
                if row.startswith("./internal/storage/postgres\t")
            ]
            if shard_postgres:
                flat = [
                    f"{row.split(chr(9))[0]}|{test}"
                    for row in shard_rows
                    for test in row.split(chr(9))[2].split(" ")
                ]
                expected = shards.partition_runs(
                    self.flat, shard, weights)
                self.assertCountEqual(flat, expected)
                self.assertEqual(flat, expected)
                postgres_rows.extend(shard_postgres)
        self.assertGreaterEqual(len(postgres_rows), 1)
        for row in postgres_rows:
            tests = row.split(chr(9))[2].split(" ")
            lines = [f"./internal/storage/postgres|{test}" for test in tests]
            self.assertLessEqual(
                v2.row_cost_tenths(lines, weights),
                v2.ROW_BUDGET)
        # With balanced 8-way sharding after #13785 extracted facts/store, each
        # shard carries under 608 s of ./internal/storage/postgres test time;
        # verify the unsharded live TSV under the committed v2 weights still
        # splits ./internal/storage/postgres (>608 s) into multiple rows.
        all_rows = self.invoke("plan", "--weights", weights_arg,
                               "--shard", "all",
                               input_text=self.full_tsv_text)
        self.assertEqual(all_rows.returncode, 0, all_rows.stderr)
        all_postgres = [
            row for row in all_rows.stdout.splitlines()
            if row.startswith("./internal/storage/postgres\t")
        ]
        self.assertGreaterEqual(len(all_postgres), 2)
        all_postgres_tests = [
            test for row in all_postgres
            for test in row.split(chr(9))[2].split(" ")
        ]
        self.assertEqual(all_postgres_tests,
                         self.full_tests["./internal/storage/postgres"])
        for row in all_postgres:
            tests = row.split(chr(9))[2].split(" ")
            lines = [f"./internal/storage/postgres|{test}" for test in tests]
            self.assertLessEqual(
                v2.row_cost_tenths(lines, weights),
                v2.ROW_BUDGET)

    def test_report_accepts_split_package_manifest(self) -> None:
        result = self.invoke("plan", "--shard", "3/4",
                             input_text=self.full_tsv_text)
        self.assertEqual(result.returncode, 0, result.stderr)
        rows = result.stdout.splitlines()
        self.assertGreater(len(rows), 1)
        manifest = self.directory / "manifest-split.tsv"
        manifest.write_text("".join(
            f"{row.split(chr(9))[0]}|0|{row.split(chr(9))[2].replace(' ', ',')}\n"
            for row in rows), encoding="utf-8")
        report_path = self.directory / "split-report.json"
        result = self.invoke("report", "--head", HEAD, "--shard", "3/4",
                             "--plan", str(self.write_full_tsv()),
                             "--manifest", str(manifest),
                             "--output", str(report_path))
        self.assertEqual(result.returncode, 0, result.stderr)
        report = json.loads(report_path.read_text(encoding="utf-8"))
        self.assertTrue(report["ok"], report.get("errors"))
        self.assertEqual(report["observed_count"], report["expected_count"])

    def test_report_and_verify_green(self) -> None:
        reports = self.good_reports()
        self.assertEqual(self.verify(reports).returncode, 0, self.verify(reports).stderr)
        result = json.loads(reports[1].read_text(encoding="utf-8"))
        expected_second = shards.partition_runs(self.flat, "2/4", self.weights)
        self.assertEqual(result["expected_runs"], expected_second)
        self.assertEqual(result["observed_count"], len(expected_second))

    def test_missing_failed_and_unexpected_tests_fail_report(self) -> None:
        selected = shards.partition_runs(self.flat, "2/4", self.weights)
        package, first = selected[0].split("|")
        rest = ",".join(line.split("|")[1] for line in selected[1:]
                        if line.split("|")[0] == package)
        others = "".join(f"{line.split('|')[0]}|0|{line.split('|')[1]}\n" for line in selected
                         if line.split("|")[0] != package)
        cases = [
            others,
            others + f"{package}|0|{rest}\n",
            others + f"{package}|1|{first}{',' + rest if rest else ''}\n",
            others + f"{package}|0|{first}{',' + rest if rest else ''},TestNopeLive\n",
        ]
        for index, body in enumerate(cases):
            with self.subTest(index=index):
                manifest_path = self.directory / "events.tsv"
                manifest_path.write_text(body, encoding="utf-8")
                output = self.directory / "result.json"
                result = self.invoke("report", "--head", HEAD, "--shard", "2/4",
                                     "--plan", str(self.write_full_tsv()),
                                     "--manifest", str(manifest_path),
                                     "--output", str(output))
                self.assertNotEqual(result.returncode, 0, body)
                self.assertFalse(json.loads(output.read_text(encoding="utf-8"))["ok"])

    def test_verify_rejects_stale_head_missing_and_duplicate_shards(self) -> None:
        reports = self.good_reports()
        self.assertNotEqual(self.verify(reports[:-1]).returncode, 0)
        absent = self.directory / "cancelled-shard.json"
        self.assertNotEqual(self.verify([*reports[:3], absent]).returncode, 0)
        self.assertNotEqual(self.verify([*reports[:3], reports[0]]).returncode, 0)
        stale = self.write_report("4/4", head="b" * 40)
        self.assertNotEqual(self.verify([*reports[:3], stale]).returncode, 0)

    def test_verify_rejects_duplicated_ok_run_covering_an_omission(self) -> None:
        forged = self.directory / "forged-4-report.json"
        forged.write_text(self.write_report("4/4").read_text(encoding="utf-8"),
                          encoding="utf-8")
        expected = shards.partition_runs(self.flat, "4/4", self.weights)
        raw = json.loads(forged.read_text(encoding="utf-8"))
        raw["runs"] = [{"run": line, "status": 0} for line in
                       [*expected[:-1], expected[0]]]
        raw["observed_count"] = len(expected)
        forged.write_text(json.dumps(raw), encoding="utf-8")
        first_three = self.good_reports()[:3]
        retry = self.invoke("verify", "--head", HEAD, "--plan", str(self.write_full_tsv()),
                            *[str(p) for p in first_three], str(forged))
        self.assertNotEqual(retry.returncode, 0)

    def test_verify_rejects_failed_shard_report(self) -> None:
        reports = self.good_reports()
        package = shards.partition_runs(self.flat, "4/4", self.weights)[0].split("|")[0]
        failed = self.write_report("4/4", {package: 1})
        self.assertNotEqual(self.verify([*reports[:3], failed]).returncode, 0)

    def test_duplicate_json_keys_fail_verify(self) -> None:
        first_three = self.good_reports()[:3]
        tampered = self.directory / "tampered-4-report.json"
        tampered.write_text(self.write_report("4/4").read_text(encoding="utf-8"),
                            encoding="utf-8")
        raw = tampered.read_text(encoding="utf-8")
        tampered.write_text(raw[:-2] + ',"ok":true}\n', encoding="utf-8")
        retry = self.invoke("verify", "--head", HEAD, "--plan", str(self.write_full_tsv()),
                            *[str(p) for p in first_three], str(tampered))
        self.assertNotEqual(retry.returncode, 0)

    def layout_report(self, shard: str, attempt: int,
                      statuses: dict[str, int] | None = None,
                      run_id: int = 39652375048, head: str = HEAD) -> Path:
        """Write a report under a CI-shaped rerun artifact directory."""
        artifact = self.directory / f"readiness-shard-{run_id}-{attempt}-{shard[0]}"
        artifact.mkdir(parents=True, exist_ok=True)
        manifest = artifact / "manifest.tsv"
        manifest.write_text(self.manifest_text(shard, statuses), encoding="utf-8")
        report_path = artifact / "readiness-shard-report.json"
        result = self.invoke("report", "--head", head, "--shard", shard,
                             "--plan", str(self.write_full_tsv()),
                             "--manifest", str(manifest),
                             "--output", str(report_path))
        self.assertTrue(report_path.exists(), result.stderr)
        return report_path

    def select(self, reports: list[Path]) -> tuple[subprocess.CompletedProcess[str], list[Path]]:
        """Run newest-valid selection into a fresh directory per call."""
        self.select_calls = getattr(self, "select_calls", 0) + 1
        out = self.directory / f"selected-{self.select_calls}"
        result = self.invoke("select", "--head", HEAD, "--plan", str(self.write_full_tsv()),
                             "--output-dir", str(out),
                             *[str(report) for report in reports])
        return result, sorted(out.glob("*.json")) if out.is_dir() else []

    def mixed_attempt_layout(self) -> list[Path]:
        """Three attempt-1 greens plus a failed then rerun-green shard 2/4."""
        package = shards.partition_runs(self.flat, "2/4", self.weights)[0].split("|")[0]
        layout = [self.layout_report(shard, 1) for shard in ("1/4", "3/4", "4/4")]
        layout.append(self.layout_report("2/4", 1, {package: 1}))
        layout.append(self.layout_report("2/4", 2))
        return layout

    def test_verify_still_demands_exactly_four_reports(self) -> None:
        """Raw verify keeps the completeness rule: a rerun layout trips it."""
        result = self.verify(self.mixed_attempt_layout())
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("expected exactly four shard reports, got 5", result.stderr)

    def test_select_mixed_attempts_verifies_green(self) -> None:
        """Rerun-green shard 2/4 reunites with attempt-1 greens (#8724)."""
        layout = self.mixed_attempt_layout()
        result, selected = self.select(layout)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(len(selected), 4)
        winners = [line for line in result.stdout.splitlines()
                   if line.startswith("readiness select: ") and " <- " in line]
        self.assertEqual(len(winners), 4)
        rerun = str(layout[-1])
        self.assertTrue(any(line.endswith(f"2/4 <- {rerun}") for line in winners))
        self.assertEqual(self.verify(selected).returncode, 0)

    def test_select_rejects_stale_newest_report(self) -> None:
        """A shard whose rerun report is stale keeps the aggregate red."""
        package = shards.partition_runs(self.flat, "2/4", self.weights)[0].split("|")[0]
        others = [self.layout_report(shard, 1) for shard in ("1/4", "3/4", "4/4")]
        failed = self.layout_report("2/4", 1, {package: 1})
        stale = self.layout_report("2/4", 2, head="b" * 40)
        result, _ = self.select([*others, failed, stale])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("no valid report for shard 2/4", result.stderr)

    def test_select_rejects_missing_shard(self) -> None:
        """A genuinely absent shard still fails selection."""
        present = [report for report in self.mixed_attempt_layout()
                   if not str(report.parent.name).endswith("-4")]
        result, _ = self.select(present)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("missing shards: ['4/4']", result.stderr)
        self.assertNotEqual(self.verify(present).returncode, 0)


if __name__ == "__main__":
    unittest.main()
