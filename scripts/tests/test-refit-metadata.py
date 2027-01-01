#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/dev/readiness-refit-evidence/refit_metadata.py.

Run from the repository root: ``python3 scripts/tests/test-refit-metadata.py``.
"""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).parents[1] / "dev" / "readiness-refit-evidence"))
sys.path.insert(0, str(Path(__file__).parents[1] / "lib"))
import live_postgres_readiness_v2 as v2  # noqa: E402
import refit_metadata as meta  # noqa: E402


class RefitMetadataTelemetryCases(unittest.TestCase):
    """Pure extraction, correlation, and fail-closed validation in refit_metadata."""

    def test_cpu_sku_parses_lscpu_and_defaults_to_unknown(self) -> None:
        """cpu_sku strips whitespace and returns unknown when Model name is absent."""
        log = ("2027-01-01T00:00:01Z Architecture:         x86_64\n"
               "2027-01-01T00:00:01Z Model name:           Intel(R) Xeon(R) Platinum 8370C CPU @ 2.80GHz \r\n")
        self.assertEqual(meta.cpu_sku(log), "Intel(R) Xeon(R) Platinum 8370C CPU @ 2.80GHz")
        self.assertEqual(meta.cpu_sku("no lscpu output\n"), "unknown")

    def test_step_duration_handles_valid_missing_and_malformed_steps(self) -> None:
        """step_duration computes seconds, returns None if absent, and fails closed."""
        job = {"steps": [
            {"name": meta.RESTORE_STEP,
             "started_at": "2027-01-01T00:00:10Z",
             "completed_at": "2027-01-01T00:03:50Z"},
        ]}
        self.assertEqual(meta.step_duration(job, meta.RESTORE_STEP), 220.0)
        self.assertIsNone(meta.step_duration(job, meta.PROOF_STEP))
        self.assertIsNone(meta.step_duration({}, meta.RESTORE_STEP))

        dup = {"steps": [job["steps"][0], job["steps"][0]]}
        with self.assertRaisesRegex(ValueError, "appears 2 times"):
            meta.step_duration(dup, meta.RESTORE_STEP)

        missing_ts = {"steps": [{"name": meta.RESTORE_STEP, "started_at": ""}]}
        with self.assertRaisesRegex(ValueError, "lacks started_at or completed_at"):
            meta.step_duration(missing_ts, meta.RESTORE_STEP)

        inverted = {"steps": [
            {"name": meta.RESTORE_STEP,
             "started_at": "2027-01-01T00:03:50Z",
             "completed_at": "2027-01-01T00:00:10Z"},
        ]}
        with self.assertRaisesRegex(ValueError, "negative duration"):
            meta.step_duration(inverted, meta.RESTORE_STEP)

    def test_shard_test_measurements_and_fail_closed_guards(self) -> None:
        """shard_test_measurements parses PASS rows and rejects unclosed or empty logs."""
        log = ("2027-01-01T00:10:00Z TestOne: PASS elapsed=40.50s\n"
               "2027-01-01T00:10:00Z TestTwo: PASS elapsed=48.41s\n"
               "2027-01-01T00:10:00Z live-postgres-readiness: ./pkg/a 2/2 PASS\n")
        tests, measured = meta.shard_test_measurements(log)
        self.assertEqual(tests, ["./pkg/a|TestOne", "./pkg/a|TestTwo"])
        self.assertAlmostEqual(measured["./pkg/a|TestOne"], 40.50)
        self.assertAlmostEqual(measured["./pkg/a|TestTwo"], 48.41)
        with self.assertRaisesRegex(ValueError, "unclosed"):
            meta.shard_test_measurements("2027-01-01T00:10:00Z TestOne: PASS elapsed=1.00s\n")
        with self.assertRaisesRegex(ValueError, "no passing test"):
            meta.shard_test_measurements("no tests\n")

    def test_pearson_r_and_single_element_percentile(self) -> None:
        """pearson_r handles negative/positive/degenerate series; percentile handles n=1."""
        r_neg = meta.pearson_r([120.0, 200.0, 260.0], [1.23, 0.90, 0.72])
        self.assertIsNotNone(r_neg)
        assert r_neg is not None
        self.assertLess(r_neg, -0.95)
        self.assertIsNone(meta.pearson_r([1.0, 2.0], [1.0, 2.0]))
        self.assertIsNone(meta.pearson_r([1.0, 1.0, 1.0], [1.0, 2.0, 3.0]))
        self.assertEqual(meta.percentile([1.148], 0.95), 1.148)

    def test_format_telemetry_rejects_invalid_bound_and_baseline(self) -> None:
        """format_telemetry fails closed on non-positive bound or negative baseline."""
        weights = v2.weights_from_json({
            "schema_version": 2,
            "source_runs": ["100", "101", "102"],
            "shard_count": 8,
            "fixed_job_seconds": 250.0,
            "cold_cache_seconds": 10.0,
            "default_test_seconds": 5.0,
            "default_package_first_seconds": 20.0,
            "default_package_repeat_seconds": 5.0,
            "package_first_seconds": {"./pkg/a": 20.0},
            "package_repeat_seconds": {"./pkg/a": 5.0},
            "test_seconds": {"./pkg/a|TestOne": 500.0},
        })
        with tempfile.TemporaryDirectory() as tmp:
            run_dir = Path(tmp) / "53143586243"
            run_dir.mkdir()
            (run_dir / "jobs.json").write_text(json.dumps({"jobs": []}))
            with self.assertRaisesRegex(ValueError, "bound must be positive"):
                meta.format_telemetry(weights, [run_dir], bound=0.0)
            with self.assertRaisesRegex(ValueError, "restore baseline must be non-negative"):
                meta.format_telemetry(weights, [run_dir], restore_baseline_seconds=-1.0)
            with self.assertRaisesRegex(ValueError, "no readiness shard jobs"):
                meta.format_telemetry(weights, [run_dir])

    def test_format_telemetry_rejects_missing_shard_non_success_and_names_run_shard(self) -> None:
        """format_telemetry requires 1..N success shards and names run/shard on errors."""
        weights = v2.weights_from_json({
            "schema_version": 2,
            "source_runs": ["100", "101", "102"],
            "shard_count": 8,
            "fixed_job_seconds": 250.0,
            "cold_cache_seconds": 10.0,
            "default_test_seconds": 5.0,
            "default_package_first_seconds": 20.0,
            "default_package_repeat_seconds": 5.0,
            "package_first_seconds": {"./pkg/a": 20.0},
            "package_repeat_seconds": {"./pkg/a": 5.0},
            "test_seconds": {"./pkg/a|TestOne": 500.0},
        })
        with tempfile.TemporaryDirectory() as tmp:
            # Missing shard 2 of 2
            missing = Path(tmp) / "53145688517"
            missing.mkdir()
            (missing / "jobs.json").write_text(json.dumps({"jobs": [{
                "name": "live-postgres-readiness (postgres18) shard (1/2)",
                "conclusion": "success",
                "started_at": "2027-01-01T00:00:00Z",
                "completed_at": "2027-01-01T00:10:00Z",
            }]}))
            (missing / "shard1.log").write_text(
                "2027-01-01T00:10:00Z TestOne: PASS elapsed=500.00s\n"
                "2027-01-01T00:10:00Z live-postgres-readiness: ./pkg/a 1/1 PASS\n"
            )
            with self.assertRaisesRegex(ValueError, r"53145688517.*missing shard"):
                meta.format_telemetry(weights, [missing])

            # Non-success shard conclusion (cancelled)
            cancelled = Path(tmp) / "53145688518"
            cancelled.mkdir()
            (cancelled / "jobs.json").write_text(json.dumps({"jobs": [{
                "name": "live-postgres-readiness (postgres18) shard (1/1)",
                "conclusion": "cancelled",
                "started_at": "2027-01-01T00:00:00Z",
                "completed_at": "2027-01-01T00:10:00Z",
            }]}))
            (cancelled / "shard1.log").write_text(
                "2027-01-01T00:10:00Z TestOne: PASS elapsed=500.00s\n"
                "2027-01-01T00:10:00Z live-postgres-readiness: ./pkg/a 1/1 PASS\n"
            )
            with self.assertRaisesRegex(ValueError, r"53145688518 shard 1.*cancelled"):
                meta.format_telemetry(weights, [cancelled])

            # Truncated shard log names run and shard
            truncated = Path(tmp) / "53143586243"
            truncated.mkdir()
            (truncated / "jobs.json").write_text(json.dumps({"jobs": [{
                "name": "live-postgres-readiness (postgres18) shard (1/1)",
                "conclusion": "success",
                "started_at": "2027-01-01T00:00:00Z",
                "completed_at": "2027-01-01T00:10:00Z",
            }]}))
            (truncated / "shard1.log").write_text(
                "2027-01-01T00:10:00Z TestOne: PASS elapsed=500.00s\n"
            )
            with self.assertRaisesRegex(ValueError, r"53143586243 shard 1:.*unclosed"):
                meta.format_telemetry(weights, [truncated])


if __name__ == "__main__":
    unittest.main()
