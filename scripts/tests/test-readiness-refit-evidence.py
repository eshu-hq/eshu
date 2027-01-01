#!/usr/bin/env python3
"""Contract tests for the readiness refit evidence driver (#10388).

Run from the repository root: ``python3 scripts/tests/test-readiness-refit-evidence.py``.
"""

from __future__ import annotations

import contextlib
import io
import json
import sys
import tempfile
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from typing import Any

sys.path.insert(0, str(Path(__file__).parents[1] / "dev" / "readiness-refit-evidence"))
sys.path.insert(0, str(Path(__file__).parents[1] / "lib"))
import refit_evidence as driver  # noqa: E402
import live_postgres_readiness_refresh_v2_provenance as provenance  # noqa: E402


def _write_run(root: Path, jobs: list[dict[str, Any]],
               run: dict[str, Any] | None = None) -> Path:
    """Writes a minimal run directory with jobs.json and optional run.json."""
    run_dir = root / "42420000001"
    run_dir.mkdir()
    (run_dir / "jobs.json").write_text(json.dumps({"jobs": jobs}))
    if run is not None:
        (run_dir / "run.json").write_text(json.dumps(run))
    (run_dir / "shard1.log").write_text("log")
    return run_dir


def _job(sha: str) -> dict[str, Any]:
    """Returns a minimal jobs.json entry pinned to one head SHA."""
    return {"head_sha": sha, "name": "live-postgres-readiness (postgres18) shard (1/1)"}


def _old_lib() -> SimpleNamespace:
    """Returns a refresher stub predating excused-skip support (#10388)."""
    return SimpleNamespace(
        provenance=SimpleNamespace(
            source_inventory=lambda root, sha: ["p|t1"],
            source_rows=lambda root, sha, plan, count: {1: [frozenset({"p|t1"})]}),
        _parse_shard=lambda log, number, total: ([], [], ((), ""), []))


class RunHeadShaCases(unittest.TestCase):
    """The driver resolves a run's head SHA without requiring run.json."""

    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def test_prefers_run_json(self) -> None:
        """run.json wins when both metadata files name a SHA."""
        run_dir = _write_run(self.root, [_job("b" * 40)], {"head_sha": "a" * 40})
        self.assertEqual(driver.run_head_sha(run_dir), "a" * 40)

    def test_falls_back_to_unanimous_jobs(self) -> None:
        """Unanimous jobs.json head SHAs identify runs archived without run.json."""
        run_dir = _write_run(self.root, [_job("c" * 40), _job("c" * 40)])
        self.assertEqual(driver.run_head_sha(run_dir), "c" * 40)

    def test_rejects_disagreeing_jobs(self) -> None:
        """Jobs disagreeing on head SHA fail closed instead of guessing."""
        run_dir = _write_run(self.root, [_job("c" * 40), _job("d" * 40)])
        with self.assertRaisesRegex(ValueError, "disagree on head_sha"):
            driver.run_head_sha(run_dir)

    def test_rejects_empty_jobs(self) -> None:
        """A jobs listing with no jobs cannot identify the run."""
        run_dir = _write_run(self.root, [])
        with self.assertRaisesRegex(ValueError, "head_sha"):
            driver.run_head_sha(run_dir)

    def test_rejects_run_json_without_head_sha(self) -> None:
        """A run.json without head_sha fails closed naming the run, not KeyError."""
        run_dir = _write_run(self.root, [_job("c" * 40)], {"conclusion": "success"})
        with self.assertRaisesRegex(ValueError, run_dir.name):
            driver.run_head_sha(run_dir)

    def test_rejects_run_json_list_payload(self) -> None:
        """A non-dict run.json fails closed naming the run, not TypeError."""
        run_dir = self.root / "42420000001"
        run_dir.mkdir()
        (run_dir / "jobs.json").write_text(json.dumps({"jobs": [_job("c" * 40)]}))
        (run_dir / "run.json").write_text("[1, 2]")
        with self.assertRaisesRegex(ValueError, run_dir.name):
            driver.run_head_sha(run_dir)

    def test_rejects_empty_head_sha(self) -> None:
        """An empty head_sha is malformed, not a usable SHA."""
        run_dir = _write_run(self.root, [_job("c" * 40)], {"head_sha": ""})
        with self.assertRaisesRegex(ValueError, run_dir.name):
            driver.run_head_sha(run_dir)

    def test_rejects_run_json_malformed_text(self) -> None:
        """Unparseable run.json fails closed naming the run."""
        run_dir = _write_run(self.root, [_job("c" * 40)], {"head_sha": "a" * 40})
        (run_dir / "run.json").write_text("{nope")
        with self.assertRaisesRegex(ValueError, run_dir.name):
            driver.run_head_sha(run_dir)

    def test_rejects_jobs_list_payload(self) -> None:
        """A non-dict jobs.json fails closed naming the run, not TypeError."""
        run_dir = self.root / "42420000001"
        run_dir.mkdir()
        (run_dir / "jobs.json").write_text(json.dumps([_job("c" * 40)]))
        with self.assertRaisesRegex(ValueError, run_dir.name):
            driver.run_head_sha(run_dir)

    def test_rejects_non_dict_job_entry(self) -> None:
        """A non-dict jobs.json entry fails closed naming the run."""
        run_dir = self.root / "42420000001"
        run_dir.mkdir()
        (run_dir / "jobs.json").write_text(
            json.dumps({"jobs": [_job("c" * 40), "not-a-job"]}))
        with self.assertRaisesRegex(ValueError, run_dir.name):
            driver.run_head_sha(run_dir)

    def test_rejects_missing_jobs_json(self) -> None:
        """A run with neither metadata file fails closed naming the run."""
        run_dir = self.root / "42420000001"
        run_dir.mkdir()
        with self.assertRaisesRegex(ValueError, run_dir.name):
            driver.run_head_sha(run_dir)


class PoolcheckContractCases(unittest.TestCase):
    """poolcheck refuses runs without run.json instead of crashing."""

    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def test_rejects_run_without_run_json(self) -> None:
        """A run dir without run.json fails closed with a named reason."""
        from argparse import Namespace
        run_dir = self.root / "42420000001"
        run_dir.mkdir()
        with self.assertRaisesRegex(ValueError, "requires run.json"):
            driver.cmd_poolcheck(Namespace(runs=[run_dir]))


class OldLibCompatCases(unittest.TestCase):
    """The driver evaluates refresher commits that predate excuse support."""

    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.real_r2 = driver.r2
        self.addCleanup(setattr, driver, "r2", self.real_r2)

    def test_shard_excuses_empty_without_excuse_api(self) -> None:
        """An old evaluated lib yields empty excuses and no git reads."""
        driver.r2 = _old_lib()
        run_dir = _write_run(self.root, [_job("c" * 40)], {"head_sha": "c" * 40})
        self.assertEqual(driver.shard_excuses(run_dir, 1), {1: frozenset()})

    def test_parse_shard_uses_old_signature(self) -> None:
        """An old evaluated parser is called without the excuses argument."""
        seen: list[tuple] = []
        lib = _old_lib()

        def fake(log: str, number: int, total: int) -> tuple:
            seen.append((log, number, total))
            return ([], [], ((), ""), [])

        lib._parse_shard = fake
        driver.r2 = lib
        driver.parse_shard("log", 1, 1, frozenset())
        self.assertEqual(seen, [("log", 1, 1)])

    def test_parse_shard_rejects_excuses_for_old_lib(self) -> None:
        """Excuses under an old evaluated lib fail closed, never silently dropped."""
        driver.r2 = _old_lib()
        with self.assertRaisesRegex(ValueError, "predates excused-skip"):
            driver.parse_shard("log", 1, 1, frozenset({"t1"}))

    def test_shard_excuses_wires_new_lib_attribution(self) -> None:
        """A new evaluated lib attributes excuses through the run's own-SHA plan."""
        calls: dict[str, Any] = {}

        def inventory(root: Path, sha: str) -> list[str]:
            calls["sha"] = sha
            return ["p|t1", "p|t2"]

        lib = SimpleNamespace(
            provenance=SimpleNamespace(
                source_inventory=inventory,
                source_rows=lambda root, sha, plan, count: {1: [frozenset({"p|t1"})]},
                run_excuse=lambda logs, run_id, plan: frozenset({"t1"}),
                shard_excused_runs=lambda rows, excuse: frozenset({"p|t1"})),
            _parse_shard=lambda log, number, total, excused=frozenset(), excused_packages=frozenset(): ([], [], ((), ""), []))
        driver.r2 = lib
        run_dir = _write_run(self.root, [_job("c" * 40)], {"head_sha": "c" * 40})
        self.assertEqual(driver.shard_excuses(run_dir, 1), {1: frozenset({"t1"})})
        self.assertEqual(calls["sha"], "c" * 40)


class ExcuseRegexCases(unittest.TestCase):
    """The excuse line matcher accepts the emitter forms and nothing else."""

    def test_accepts_both_emitter_forms(self) -> None:
        """The runner and env-var excuse spellings both parse."""
        log = ("2026-10-26T00:00:00Z live-postgres-readiness: extra skip excuse: TestOne TestTwo\n"
               "2026-10-26T00:00:00Z   LIVE_READINESS_EXTRA_SKIP: TestThree\n")
        self.assertEqual(provenance.excused_names(log),
                         frozenset({"TestOne", "TestTwo", "TestThree"}))

    def test_rejects_malformed_excuse_lines(self) -> None:
        """Double spaces, leading spaces, and non-Test tokens excuse nothing."""
        for line in ("2026-10-26T00:00:00Z   LIVE_READINESS_EXTRA_SKIP: TestOne  TestTwo\n",
                     "2026-10-26T00:00:00Z   LIVE_READINESS_EXTRA_SKIP:  TestOne\n",
                     "2026-10-26T00:00:00Z   LIVE_READINESS_EXTRA_SKIP: TestOne nope\n",
                     "2026-10-26T00:00:00Z   LIVE_READINESS_EXTRA_SKIP: \n"):
            self.assertEqual(provenance.excused_names(line), frozenset(),
                             f"line excuses unexpectedly: {line!r}")

    def test_packed_names_complete_fast(self) -> None:
        """Packed Test-prefixed names cannot stall the matcher (ReDoS guard)."""
        evil = ("2026-10-26T00:00:00Z   LIVE_READINESS_EXTRA_SKIP: "
                + "TestA" * 128 + "!\n")
        start = time.monotonic()
        names = provenance.excused_names(evil)
        elapsed = time.monotonic() - start
        self.assertEqual(names, frozenset())
        self.assertLess(elapsed, 5.0)

    def test_poolcheck_accepts_allowed_events_and_rejects_pull_request(self) -> None:
        """poolcheck honors provenance.ALLOWED_EVENTS and rejects pull_request."""
        orig_r2 = driver.r2
        try:
            driver.r2 = SimpleNamespace(
                provenance=SimpleNamespace(ALLOWED_EVENTS=provenance.ALLOWED_EVENTS),
                _parse_shard=lambda log, number, total, excused=frozenset(), excused_packages=frozenset(): (
                    ["p|t1"], [], (("ubuntu-24.04",), "20261129.29.1"), [frozenset({"p|t1"})]),
            )
            with tempfile.TemporaryDirectory() as tmp:
                base = Path(tmp)
                for event, want_rc in (("push", 0), ("schedule", 0), ("workflow_dispatch", 0), ("pull_request", 1)):
                    run_dir = base / f"1000{want_rc}{len(event)}"
                    run_dir.mkdir(exist_ok=True)
                    (run_dir / "jobs.json").write_text(json.dumps({
                        "jobs": [{"name": "live-postgres-readiness (postgres18) shard (1/1)",
                                  "head_sha": "a" * 40, "conclusion": "success"}]
                    }))
                    (run_dir / "run.json").write_text(json.dumps({
                        "head_sha": "a" * 40, "head_branch": "main", "event": event,
                        "conclusion": "success", "run_attempt": 1,
                    }))
                    (run_dir / "shard1.log").write_text("")
                    buf = io.StringIO()
                    with contextlib.redirect_stdout(buf):
                        rc = driver.cmd_poolcheck(SimpleNamespace(runs=[run_dir]))
                    self.assertEqual(rc, want_rc, f"event={event} out={buf.getvalue()}")
        finally:
            driver.r2 = orig_r2


def _weights_v2_json() -> dict[str, Any]:
    """Returns a minimal valid 8-shard v2 weights document for telemetry tests."""
    return {
        "schema_version": 2,
        "source_runs": ["100", "101", "102"],
        "shard_count": 8,
        "fixed_job_seconds": 250.0,
        "cold_cache_seconds": 10.0,
        "default_test_seconds": 5.0,
        "default_package_first_seconds": 20.0,
        "default_package_repeat_seconds": 5.0,
        "package_first_seconds": {"./pkg/a": 20.0, "./pkg/b": 20.0},
        "package_repeat_seconds": {"./pkg/a": 5.0},
        "test_seconds": {"./pkg/a|TestOne": 500.0, "./pkg/b|TestTwo": 500.0},
    }


def _telemetry_run(root: Path, run_id: str, shard_specs: list[dict[str, Any]]) -> Path:
    """Writes a synthetic run directory with lscpu, step timings, and test rows."""
    run_dir = root / run_id
    run_dir.mkdir()
    jobs = []
    total = len(shard_specs)
    for spec in shard_specs:
        num = spec["shard"]
        start = "2027-01-01T00:00:00Z"
        wall = int(spec["wall"])
        end = f"2027-01-01T{wall // 3600:02d}:{(wall % 3600) // 60:02d}:{wall % 60:02d}Z"
        steps = []
        if spec.get("restore") is not None:
            rsec = int(spec["restore"])
            steps.append({
                "name": "Restore Go build cache",
                "started_at": "2027-01-01T00:00:10Z",
                "completed_at": f"2027-01-01T{(10 + rsec) // 3600:02d}:{((10 + rsec) % 3600) // 60:02d}:{(10 + rsec) % 60:02d}Z",
            })
        if spec.get("proof") is not None:
            psec = int(spec["proof"])
            steps.append({
                "name": "Run live readiness proofs",
                "started_at": "2027-01-01T00:05:00Z",
                "completed_at": f"2027-01-01T{(300 + psec) // 3600:02d}:{((300 + psec) % 3600) // 60:02d}:{(300 + psec) % 60:02d}Z",
            })
        jobs.append({
            "name": f"live-postgres-readiness (postgres18) shard ({num}/{total})",
            "head_sha": "a" * 40,
            "conclusion": "success",
            "started_at": start,
            "completed_at": end,
            "steps": steps,
        })
        lines = []
        if spec.get("cpu"):
            lines.append(f"2027-01-01T00:00:01Z Model name:           {spec['cpu']}")
        for pkg, test, elapsed in spec["tests"]:
            lines.append(f"2027-01-01T00:10:00Z {test}: PASS elapsed={elapsed:.2f}s")
            lines.append(f"2027-01-01T00:10:00Z live-postgres-readiness: {pkg} 1/1 PASS")
        (run_dir / f"shard{num}.log").write_text("\n".join(lines) + "\n")
    (run_dir / "jobs.json").write_text(json.dumps({"jobs": jobs}))
    return run_dir


class TelemetryMetadataCases(unittest.TestCase):
    """Pure CPU SKU, step-duration, and test-measurement extraction helpers."""

    def test_cpu_sku_extracts_lscpu_model_name_or_unknown(self) -> None:
        """cpu_sku parses timestamped lscpu lines and falls back to unknown."""
        log = ("2027-01-01T00:00:01Z Architecture:         x86_64\n"
               "2027-01-01T00:00:01Z Model name:           AMD EPYC 7763 64-Core Processor  \r\n")
        self.assertEqual(driver.cpu_sku(log), "AMD EPYC 7763 64-Core Processor")
        self.assertEqual(driver.cpu_sku("no cpu info here\n"), "unknown")

    def test_step_duration_computes_seconds_and_fails_closed(self) -> None:
        """step_duration returns seconds, None when absent, and rejects bad data."""
        job = {"steps": [
            {"name": "Restore Go build cache",
             "started_at": "2027-01-01T00:00:10Z",
             "completed_at": "2027-01-01T00:03:50Z"},
        ]}
        self.assertEqual(driver.step_duration(job, "Restore Go build cache"), 220.0)
        self.assertIsNone(driver.step_duration(job, "Run live readiness proofs"))
        inverted = {"steps": [
            {"name": "Restore Go build cache",
             "started_at": "2027-01-01T00:03:50Z",
             "completed_at": "2027-01-01T00:00:10Z"},
        ]}
        with self.assertRaisesRegex(ValueError, "negative duration"):
            driver.step_duration(inverted, "Restore Go build cache")

    def test_shard_test_measurements_accepts_non_refit_parallel_rows_and_rejects_partial(self) -> None:
        """Scoring parser reads PASS rows regardless of negative wall residual."""
        log = ("2027-01-01T00:10:00Z TestOne: PASS elapsed=40.50s\n"
               "2027-01-01T00:10:00Z TestTwo: PASS elapsed=48.41s\n"
               "2027-01-01T00:10:00Z live-postgres-readiness: ./pkg/a 2/2 PASS\n")
        tests, measured = driver.shard_test_measurements(log)
        self.assertEqual(tests, ["./pkg/a|TestOne", "./pkg/a|TestTwo"])
        self.assertAlmostEqual(measured["./pkg/a|TestOne"], 40.50)
        self.assertAlmostEqual(measured["./pkg/a|TestTwo"], 48.41)
        with self.assertRaisesRegex(ValueError, "unclosed"):
            driver.shard_test_measurements("2027-01-01T00:10:00Z TestOne: PASS elapsed=1.00s\n")
        with self.assertRaisesRegex(ValueError, "no passing test"):
            driver.shard_test_measurements("empty\n")


class TelemetrySubcommandCases(unittest.TestCase):
    """The telemetry subcommand emits CPU/restore breakdown and checks 1.15."""

    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.weights = self.root / "weights.v2.json"
        self.weights.write_text(json.dumps(_weights_v2_json()))

    def test_telemetry_reports_compensating_cpu_and_restore_and_passes_check(self) -> None:
        """Slow CPU + fast restore stays <= 1.15 on job wall even when tests > 1.15."""
        # Each shard predicted: fixed 250 + cold 10 + first 20 + test 500 = 780.0 s.
        # Shard 1 (EPYC 7763): tests 610s (1.220x), restore 130s -> wall 870s (1.115x <= 1.15).
        # Shard 2 (EPYC 9V45): tests 380s (0.760x), restore 220s -> wall 680s (0.872x <= 1.15).
        run_dir = _telemetry_run(self.root, "53143586243", [
            {"shard": 1, "cpu": "AMD EPYC 7763 64-Core Processor", "restore": 130,
             "proof": 640, "wall": 870, "tests": [("./pkg/a", "TestOne", 610.0)]},
            {"shard": 2, "cpu": "AMD EPYC 9V45 96-Core Processor", "restore": 220,
             "proof": 410, "wall": 680, "tests": [("./pkg/b", "TestTwo", 380.0)]},
        ])
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = driver.main(["telemetry", "--check", "--restore-baseline-seconds", "185",
                              str(self.weights), str(run_dir)])
        out = buf.getvalue()
        self.assertEqual(rc, 0, out)
        self.assertIn("AMD EPYC 7763 64-Core Processor", out)
        self.assertIn("AMD EPYC 9V45 96-Core Processor", out)
        self.assertIn("job ratio (gate <=1.15): n=2", out)
        self.assertIn("max=1.115 over=0/2 status=PASS", out)
        self.assertIn("tests ratio (Option B): n=2", out)
        self.assertIn("max=1.220 over=1/2", out)
        self.assertIn("non-restore ratio (Option C, baseline=185.0s): n=2", out)
        self.assertIn("max=1.244 over=1/2", out)
        self.assertIn("restore step s: n=2 min=130", out)

    def test_telemetry_check_fails_when_job_ratio_exceeds_bound(self) -> None:
        """--check returns non-zero when any shard job wall ratio exceeds 1.15."""
        # Predicted = 780.0 s; wall = 920 s -> 1.179 > 1.15.
        run_dir = _telemetry_run(self.root, "53122516282", [
            {"shard": 1, "cpu": "AMD EPYC 9V74 80-Core Processor", "restore": 268,
             "proof": 580, "wall": 920, "tests": [("./pkg/a", "TestOne", 510.0)]},
        ])
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = driver.main(["telemetry", "--check", str(self.weights), str(run_dir)])
        out = buf.getvalue()
        self.assertEqual(rc, 1, out)
        self.assertIn("max=1.179 over=1/1 status=FAIL", out)

    def test_telemetry_handles_cold_era_without_restore_or_lscpu(self) -> None:
        """Runs without Restore Go build cache or lscpu emit unknown/- cleanly."""
        run_dir = _telemetry_run(self.root, "40899888098", [
            {"shard": 1, "cpu": None, "restore": None, "proof": None,
             "wall": 780, "tests": [("./pkg/a", "TestOne", 500.0)]},
        ])
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = driver.main(["telemetry", str(self.weights), str(run_dir)])
        out = buf.getvalue()
        self.assertEqual(rc, 0, out)
        self.assertIn("unknown", out)
        self.assertIn("restore step s: n=0", out)
        self.assertIn("status=PASS", out)


if __name__ == "__main__":
    unittest.main()
