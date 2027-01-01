"""Run and shard metadata plus measurement helpers for the refit evidence driver.

Pure data access over run directories (run.json, jobs.json, shard logs) with
no driver state, so the evidence subcommands share one fail-closed reader.
Every refusal raises ValueError naming the run; operators diagnose from the
message, not a traceback.
"""

from __future__ import annotations

import datetime as dt
import json
import math
import re
import statistics
import sys
from collections import defaultdict
from collections.abc import Sequence
from pathlib import Path
from typing import Any

sys.path.insert(0, "scripts/lib")
# pylint: disable=wrong-import-position,import-error
import live_postgres_readiness_refresh_v2 as r2  # noqa: E402
import live_postgres_readiness_v2 as v2  # noqa: E402
import live_postgres_readiness_weights as wt  # noqa: E402

# The readiness shard job name, as matched by fetch.sh. Key shard jobs by the
# shard number this parses, not by a character offset: two-digit shard counts
# such as "shard (10/12)" break fixed-offset keying.
SHARD_JOB_RE = re.compile(r"live-postgres-readiness \(postgres18\) shard \((\d+)/(\d+)\)")
CPU_MODEL_RE = re.compile(r"Model name:\s*(.+)")
RESTORE_STEP = "Restore Go build cache"
PROOF_STEP = "Run live readiness proofs"
HOLDOUT_JOB_RATIO_BOUND = 1.15


def job_wall(job: dict[str, Any]) -> float:
    """Returns a job's wall time in seconds from its start and completion."""
    def parse(value: str) -> dt.datetime:
        """Returns the time of a GitHub API timestamp ending in Z."""
        return dt.datetime.fromisoformat(value.replace("Z", "+00:00"))
    return (parse(job["completed_at"]) - parse(job["started_at"])).total_seconds()


def shard_jobs(run_dir: Path) -> dict[str, dict[str, Any]]:
    """Returns the run's readiness shard jobs keyed by shard number."""
    jobs = json.loads((run_dir / "jobs.json").read_text())["jobs"]
    keyed: dict[str, dict[str, Any]] = {}
    for job in jobs:
        if match := SHARD_JOB_RE.fullmatch(job["name"]):
            keyed[match.group(1)] = job
    return keyed


def measured_seconds(log: str) -> dict[str, float]:
    """Returns measured test seconds keyed by "package|test" for one shard log."""
    seen: dict[str, float] = {}
    pending: list[tuple[str, float]] = []
    for line in log.splitlines():
        if match := r2.TEST_RE.fullmatch(line):
            pending.append((match.group(2), float(match.group(3))))
        elif match := r2.PACKAGE_RE.fullmatch(line):
            for test, seconds in pending:
                seen[f"{match.group(2)}|{test}"] = seconds
            pending = []
    return seen


def run_head_sha(run_dir: Path) -> str:
    """Returns the run's head SHA, preferring run.json over jobs.json.

    The archived inputs predate run.json for some runs (#10388), so a run
    without one falls back to the jobs listing. Every job of a run shares
    its head SHA; anything else fails closed instead of guessing.
    """
    run_file = run_dir / "run.json"
    if run_file.exists():
        try:
            payload = json.loads(run_file.read_text())
        except (OSError, json.JSONDecodeError) as error:
            raise ValueError(f"{run_dir.name}: run.json is unavailable or malformed") from error
        sha = payload.get("head_sha") if isinstance(payload, dict) else None
        if not isinstance(sha, str) or not sha:
            raise ValueError(f"{run_dir.name}: run.json lacks head_sha")
        return sha
    try:
        payload = json.loads((run_dir / "jobs.json").read_text())
    except (OSError, json.JSONDecodeError) as error:
        raise ValueError(f"{run_dir.name}: jobs.json is unavailable or malformed") from error
    jobs = payload.get("jobs") if isinstance(payload, dict) else None
    if not isinstance(jobs, list):
        raise ValueError(f"{run_dir.name}: jobs.json is malformed")
    shas = set()
    for job in jobs:
        sha = job.get("head_sha") if isinstance(job, dict) else None
        if not isinstance(sha, str) or not sha:
            raise ValueError(f"{run_dir.name}: a jobs.json job lacks head_sha")
        shas.add(sha)
    if len(shas) != 1:
        raise ValueError(f"{run_dir.name}: no run.json and jobs disagree on head_sha: {sorted(shas)}")
    return shas.pop()


def percentile(values: Sequence[float], quantile: float) -> float:
    """Returns a percentile by linear interpolation, inclusive method."""
    if len(values) == 1:
        return float(values[0])
    return statistics.quantiles(values, n=100, method="inclusive")[round(quantile * 100) - 1]


def cpu_sku(log: str) -> str:
    """Extracts the runner CPU model name from lscpu output, or 'unknown'."""
    match = CPU_MODEL_RE.search(log)
    return match.group(1).strip() if match else "unknown"


def step_duration(job: dict[str, Any], step_name: str) -> float | None:
    """Returns one step's wall duration in seconds, or None if absent.

    Fails closed if the step is duplicated, lacks timestamps, or has a
    negative duration.
    """
    steps = job.get("steps")
    if not isinstance(steps, list):
        return None
    matches = [step for step in steps
               if isinstance(step, dict) and step.get("name") == step_name]
    if not matches:
        return None
    if len(matches) != 1:
        raise ValueError(f"step {step_name!r} appears {len(matches)} times")
    step = matches[0]
    started, completed = step.get("started_at"), step.get("completed_at")
    if not isinstance(started, str) or not isinstance(completed, str) or not started or not completed:
        raise ValueError(f"step {step_name!r} lacks started_at or completed_at")
    delta = (dt.datetime.fromisoformat(completed.replace("Z", "+00:00"))
             - dt.datetime.fromisoformat(started.replace("Z", "+00:00"))).total_seconds()
    if delta < 0:
        raise ValueError(f"step {step_name!r} has negative duration: {delta:.3f}s")
    return delta


def shard_test_measurements(log: str) -> tuple[list[str], dict[str, float]]:
    """Returns ordered 'package|test' keys and elapsed seconds for scoring.

    Unlike the refit parser, this accepts green runs whose parallel test
    elapsed sum slightly exceeds the log-timestamp row wall gap, while still
    failing closed on unclosed or empty test logs.
    """
    tests: list[str] = []
    measured: dict[str, float] = {}
    pending: list[tuple[str, float]] = []
    for line in log.splitlines():
        if match := r2.TEST_RE.fullmatch(line):
            pending.append((match.group(2), float(match.group(3))))
        elif match := r2.PACKAGE_RE.fullmatch(line):
            package = match.group(2)
            for test, seconds in pending:
                key = f"{package}|{test}"
                tests.append(key)
                measured[key] = seconds
            pending = []
    if pending:
        raise ValueError("shard log has unclosed passing test rows")
    if not tests:
        raise ValueError("shard log has no passing test rows")
    return tests, measured


def pearson_r(xs: Sequence[float], ys: Sequence[float]) -> float | None:
    """Returns Pearson correlation between xs and ys, or None if undefined."""
    if len(xs) < 3 or len(xs) != len(ys):
        return None
    mx, my = statistics.mean(xs), statistics.mean(ys)
    dx = sum((x - mx) ** 2 for x in xs)
    dy = sum((y - my) ** 2 for y in ys)
    if dx <= 0 or dy <= 0:
        return None
    return sum((x - mx) * (y - my) for x, y in zip(xs, ys)) / math.sqrt(dx * dy)


def _fmt_opt(value: float | None, fmt: str) -> str:
    """Formats an optional float or returns '-' when absent."""
    return "-" if value is None else format(value, fmt)


def format_telemetry(weights: Any, run_dirs: Sequence[Path], *,
                     bound: float = HOLDOUT_JOB_RATIO_BOUND,
                     restore_baseline_seconds: float | None = None) -> tuple[str, bool]:
    """Computes CPU SKU, cache-restore, and candidate holdout metrics.

    Returns the formatted report and whether every shard meets the operative
    job-wall ratio bound (default 1.15).
    """
    if bound <= 0:
        raise ValueError(f"holdout bound must be positive, got {bound}")
    if restore_baseline_seconds is not None and restore_baseline_seconds < 0:
        raise ValueError(f"restore baseline must be non-negative, got {restore_baseline_seconds}")
    rows: list[dict[str, Any]] = []
    for run_dir in run_dirs:
        jobs = shard_jobs(run_dir)
        ordered = sorted((int(num), job) for num, job in jobs.items())
        if not ordered:
            raise ValueError(f"{run_dir.name}: no readiness shard jobs found")
        totals = set()
        for number, job in ordered:
            match = SHARD_JOB_RE.fullmatch(job["name"])
            if match is None:
                raise ValueError(f"{run_dir.name} shard {number}: unexpected job name {job['name']!r}")
            totals.add(int(match.group(2)))
            conclusion = job.get("conclusion")
            if conclusion != "success":
                raise ValueError(
                    f"{run_dir.name} shard {number}: job conclusion is {conclusion!r}, want 'success'"
                )
        if len(totals) != 1:
            raise ValueError(f"{run_dir.name}: inconsistent shard totals {sorted(totals)}")
        total = totals.pop()
        present = [number for number, _ in ordered]
        expected = list(range(1, total + 1))
        if present != expected:
            missing = sorted(set(expected) - set(present))
            raise ValueError(
                f"{run_dir.name}: missing shard(s) {missing} (present {present}, expected 1..{total})"
            )
        plan: list[str] = []
        bounds = [0]
        per_shard: list[tuple[int, dict[str, Any], str, float]] = []
        for number, job in ordered:
            try:
                log = (run_dir / f"shard{number}.log").read_text(encoding="utf-8")
                tests, measured = shard_test_measurements(log)
            except (OSError, ValueError) as error:
                raise ValueError(f"{run_dir.name} shard {number}: {error}") from error
            plan.extend(tests)
            bounds.append(len(plan))
            per_shard.append((number, job, log, sum(measured[k] for k in tests)))
        scorer = v2.Scorer(plan, weights)
        fixed_s = weights.fixed / wt.UNIT
        for idx, (number, job, log, measured_tests) in enumerate(per_shard):
            low, high = bounds[idx], bounds[idx + 1]
            pred_job = scorer.cost(low, high) / wt.UNIT
            pred_tests = sum(weights.test.get(k, weights.default_test)
                             for k in plan[low:high]) / wt.UNIT
            pred_proof = pred_job - fixed_s
            try:
                wall = job_wall(job)
                restore = step_duration(job, RESTORE_STEP)
                proof = step_duration(job, PROOF_STEP)
            except (KeyError, ValueError) as error:
                raise ValueError(f"{run_dir.name} shard {number}: {error}") from error
            rows.append({
                "run": run_dir.name,
                "shard": number,
                "cpu": cpu_sku(log),
                "restore_s": restore,
                "proof_s": proof,
                "wall_s": wall,
                "pred_job_s": pred_job,
                "job_ratio": wall / pred_job,
                "tests_ratio": measured_tests / pred_tests,
                "proof_ratio": (proof / pred_proof) if (proof is not None and pred_proof > 0) else None,
            })
    restores = [row["restore_s"] for row in rows if row["restore_s"] is not None]
    baseline = (restore_baseline_seconds if restore_baseline_seconds is not None
                else (statistics.mean(restores) if restores else None))
    for row in rows:
        restore = row["restore_s"]
        if restore is not None and baseline is not None and row["pred_job_s"] > baseline:
            row["non_restore_ratio"] = (row["wall_s"] - restore) / (row["pred_job_s"] - baseline)
        else:
            row["non_restore_ratio"] = None
    lines = [
        "run | shard | cpu | restore s | proof s | job wall s | predicted job s | "
        "job ratio | tests ratio | proof ratio | non-restore ratio"
    ]
    for row in rows:
        lines.append(
            f"{row['run']} | {row['shard']} | {row['cpu']} | {_fmt_opt(row['restore_s'], '.0f')} | "
            f"{_fmt_opt(row['proof_s'], '.0f')} | {row['wall_s']:.0f} | {row['pred_job_s']:.1f} | "
            f"{row['job_ratio']:.3f} | {row['tests_ratio']:.3f} | "
            f"{_fmt_opt(row['proof_ratio'], '.3f')} | {_fmt_opt(row['non_restore_ratio'], '.3f')}"
        )
    job_ratios = [row["job_ratio"] for row in rows]
    job_over = sum(r > bound for r in job_ratios)
    passed = job_over == 0
    lines.append(
        f"job ratio (gate <={bound:.2f}): n={len(job_ratios)} "
        f"p50={statistics.median(job_ratios):.3f} p95={percentile(job_ratios, 0.95):.3f} "
        f"max={max(job_ratios):.3f} over={job_over}/{len(job_ratios)} "
        f"status={'PASS' if passed else 'FAIL'}"
    )
    test_ratios = [row["tests_ratio"] for row in rows]
    lines.append(
        f"tests ratio (Option B): n={len(test_ratios)} "
        f"p50={statistics.median(test_ratios):.3f} p95={percentile(test_ratios, 0.95):.3f} "
        f"max={max(test_ratios):.3f} over={sum(r > bound for r in test_ratios)}/{len(test_ratios)}"
    )
    proof_ratios = [row["proof_ratio"] for row in rows if row["proof_ratio"] is not None]
    if proof_ratios:
        lines.append(
            f"proof ratio (Option B-proof): n={len(proof_ratios)} "
            f"p50={statistics.median(proof_ratios):.3f} p95={percentile(proof_ratios, 0.95):.3f} "
            f"max={max(proof_ratios):.3f} over={sum(r > bound for r in proof_ratios)}/{len(proof_ratios)}"
        )
    nr_ratios = [row["non_restore_ratio"] for row in rows if row["non_restore_ratio"] is not None]
    if nr_ratios and baseline is not None:
        lines.append(
            f"non-restore ratio (Option C, baseline={baseline:.1f}s): n={len(nr_ratios)} "
            f"p50={statistics.median(nr_ratios):.3f} p95={percentile(nr_ratios, 0.95):.3f} "
            f"max={max(nr_ratios):.3f} over={sum(r > bound for r in nr_ratios)}/{len(nr_ratios)}"
        )
    if restores:
        lines.append(
            f"restore step s: n={len(restores)} min={min(restores):.0f} "
            f"p50={statistics.median(restores):.1f} mean={statistics.mean(restores):.1f} "
            f"p95={percentile(restores, 0.95):.1f} max={max(restores):.0f}"
        )
        paired = [(row["restore_s"], row["tests_ratio"])
                  for row in rows if row["restore_s"] is not None]
        corr = pearson_r([p[0] for p in paired], [p[1] for p in paired])
        if corr is not None:
            lines.append(f"restore vs tests_ratio correlation: r={corr:.3f} (n={len(paired)})")
    else:
        lines.append("restore step s: n=0")
    by_cpu: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for row in rows:
        by_cpu[row["cpu"]].append(row)
    lines.append(
        "cpu | n | restore p50 s | restore max s | job ratio p50 | job ratio max | "
        "tests ratio p50 | tests ratio max"
    )
    for sku in sorted(by_cpu):
        items = by_cpu[sku]
        sku_rest = [item["restore_s"] for item in items if item["restore_s"] is not None]
        sku_jr = [item["job_ratio"] for item in items]
        sku_tr = [item["tests_ratio"] for item in items]
        rest_p50 = f"{statistics.median(sku_rest):.0f}" if sku_rest else "-"
        rest_max = f"{max(sku_rest):.0f}" if sku_rest else "-"
        lines.append(
            f"{sku} | {len(items)} | {rest_p50} | {rest_max} | "
            f"{statistics.median(sku_jr):.3f} | {max(sku_jr):.3f} | "
            f"{statistics.median(sku_tr):.3f} | {max(sku_tr):.3f}"
        )
    return "\n".join(lines), passed
