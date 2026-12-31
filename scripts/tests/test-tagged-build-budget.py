#!/usr/bin/env python3
"""Exercise the nightly tagged-build workflow's cold-cache lifecycle budget."""

import json
import math
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from typing import Any


ROOT = Path(__file__).resolve().parents[2]
WORKFLOW = ROOT / ".github/workflows/maintenance.yml"
# Job 114394988120: full vet sweep passed before cache saving crossed 30m.
OBSERVED_GATE_SECONDS = 1531
MINIMUM_RESERVE_SECONDS = max(300, math.ceil(OBSERVED_GATE_SECONDS / 4))


def load_workflow() -> dict[str, Any]:
    """Read the actual Actions workflow with its production yq parser."""
    return json.loads(subprocess.check_output(
        ["yq", "-o=json", ".", str(WORKFLOW)], text=True
    ))


class TaggedBuildBudgetTest(unittest.TestCase):
    """The nightly workflow preserves the historical timeline reserve."""

    def test_failed_run_timeline_has_restore_and_cleanup_reserve(self) -> None:
        """The real job deadline covers the observed cold gate and reserve."""
        wf = load_workflow()
        self.assertIn("schedule", wf["on"])
        self.assertIn("workflow_dispatch", wf["on"])
        self.assertNotIn("pull_request", wf["on"])
        job = wf["jobs"]["tagged-builds"]
        # maintenance-scheduled.yml carries `on.push` for warm-go-race-cache, so
        # tagged-builds must stay fenced strictly to its cron or manual dispatch.
        self.assertEqual(
            job["if"],
            "${{ (github.event_name != 'workflow_run') && "
            "((github.event_name == 'workflow_dispatch' && (inputs.task == 'all' || inputs.task == 'tagged-builds')) || "
            "github.event.schedule == '15 7 * * *') }}",
        )
        required = OBSERVED_GATE_SECONDS + 120 + 300 + MINIMUM_RESERVE_SECONDS
        self.assertGreaterEqual(job["timeout-minutes"] * 60, required)
        sweep = next(
            step for step in job["steps"]
            if step.get("name") == "Run tagged-builds sweep"
        )
        self.assertEqual(sweep["run"], "bash scripts/verify/tagged-builds.sh --all")
        self.assertEqual(sweep["timeout-minutes"], 35)

    def test_tagged_cache_is_restore_only_and_bounded(self) -> None:
        """Cache transport is optional; proof steps remain blocking."""
        job = load_workflow()["jobs"]["tagged-builds"]
        self.assertFalse(job.get("continue-on-error", False))
        steps = job["steps"]
        restores = [step for step in steps if step.get("id") == "tagged-cache"]
        self.assertEqual(len(restores), 1, "tagged cache needs one bounded restore")
        restore = restores[0]
        self.assertTrue(
            restore["uses"].startswith("actions/cache/restore@"),
            restore["uses"],
        )
        self.assertEqual(restore["timeout-minutes"], 2)
        self.assertTrue(restore["continue-on-error"])
        saves = [step for step in steps
                 if step.get("uses", "").startswith("actions/cache/save")]
        self.assertEqual(len(saves), 0, "nightly tagged-builds must not save cache")
        for step in steps:
            if step.get("name") in ("Pre-warm Go modules", "Run tagged-builds sweep"):
                self.assertNotIn("if", step)
                self.assertFalse(step.get("continue-on-error", False))

    def test_registry_declares_nightly_workflow(self) -> None:
        """specs/ci/gates.d tracks maintenance-scheduled.yml and tagged-builds is cron-wired."""
        tracked = set()
        for fragment in (ROOT / "specs/ci/gates.d").glob("gates-*.yaml"):
            doc = json.loads(subprocess.check_output(
                ["yq", "-o=json", ".", str(fragment)],
                text=True,
            ))
            for gate in doc.get("gates", []):
                wf = gate.get("ci", {}).get("workflow")
                if wf:
                    tracked.add(wf)
        self.assertIn("maintenance.yml", tracked)
        wf = load_workflow()
        crons = [entry.get("cron") for entry in wf["on"]["schedule"]]
        self.assertIn("15 7 * * *", crons)
        job = wf["jobs"]["tagged-builds"]
        self.assertEqual(
            job["if"],
            "${{ (github.event_name != 'workflow_run') && "
            "((github.event_name == 'workflow_dispatch' && (inputs.task == 'all' || inputs.task == 'tagged-builds')) || "
            "github.event.schedule == '15 7 * * *') }}",
        )
        self.assertIn("tagged-builds", wf["on"]["workflow_dispatch"]["inputs"]["task"]["options"])

    def test_restore_outcomes_preserve_or_discard_partial_cache(self) -> None:
        """Execute the real diagnostic step on isolated partial-cache fixtures."""
        steps = load_workflow()["jobs"]["tagged-builds"]["steps"]
        reports = [step for step in steps
                   if step.get("id") == "tagged-cache-outcome"]
        self.assertEqual(len(reports), 1, "cache fallback needs a visible disposition")
        report = reports[0]
        self.assertIn("!cancelled()", report["if"])
        for outcome, hit in (("success", "true"), ("success", ""),
                             ("failure", ""), ("cancelled", "")):
            with self.subTest(outcome=outcome, hit=hit), tempfile.TemporaryDirectory() as temp:
                cache_dirs = [Path(temp) / "build", Path(temp) / "modules"]
                for directory in cache_dirs:
                    directory.mkdir()
                    (directory / "partial").write_text("fixture", encoding="utf-8")
                    directory.chmod(0o555)
                output = subprocess.check_output(
                    ["bash", "-euo", "pipefail", "-c", report["run"]], text=True,
                    env={**os.environ, "CACHE_OUTCOME": outcome, "CACHE_HIT": hit,
                         "GOCACHE": str(cache_dirs[0]), "GOMODCACHE": str(cache_dirs[1])},
                )
                for directory in cache_dirs:
                    self.assertEqual(directory.exists(), outcome == "success")
                    if directory.exists():
                        directory.chmod(0o755)
                if outcome != "success":
                    self.assertIn("::warning::", output)
                    self.assertIn("full cold proof", output)
                elif hit != "true":
                    self.assertIn("::notice::", output)


if __name__ == "__main__":
    unittest.main()
