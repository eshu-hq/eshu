#!/usr/bin/env python3
"""Aggregate 1-stack vs 2-stacks-per-runner A/B trial metrics into report.json
and summary.md for scripts/run/bench-ifa-two-stacks.sh (issue #8791)."""

from __future__ import annotations

import argparse
import json
import pathlib
import re
import statistics
from typing import Any


CELL_WALL_RE = re.compile(r"^([a-z0-9_-]+):\s+cell wall time:\s+(\d+)s$", re.M)


def parse_cell_walls(log_paths: list[pathlib.Path]) -> dict[str, list[int]]:
    walls: dict[str, list[int]] = {}
    for p in log_paths:
        if not p.is_file():
            continue
        text = p.read_text(encoding="utf-8", errors="replace")
        for label, secs in CELL_WALL_RE.findall(text):
            walls.setdefault(label, []).append(int(secs))
    return walls


def parse_telemetry(tsv_path: pathlib.Path) -> dict[str, Any]:
    if not tsv_path.is_file():
        return {"samples": 0}
    lines = [ln.strip() for ln in tsv_path.read_text(encoding="utf-8", errors="replace").splitlines() if ln.strip()]
    if len(lines) < 2:
        return {"samples": 0}
    headers = lines[0].split("\t")
    rows = [dict(zip(headers, ln.split("\t"))) for ln in lines[1:]]

    def num_series(col: str) -> list[float]:
        out: list[float] = []
        for r in rows:
            val = r.get(col, "")
            try:
                out.append(float(val))
            except ValueError:
                pass
        return out

    def summarize(vals: list[float]) -> dict[str, float] | None:
        if not vals:
            return None
        return {
            "min": round(min(vals), 2),
            "mean": round(statistics.mean(vals), 2),
            "max": round(max(vals), 2),
        }

    return {
        "samples": len(rows),
        "cpu_busy_pct": summarize(num_series("cpu_busy_pct")),
        "cpu_iowait_pct": summarize(num_series("cpu_iowait_pct")),
        "mem_used_mib": summarize(num_series("mem_used_mib")),
        "mem_avail_mib": summarize(num_series("mem_avail_mib")),
        "swap_used_mib": summarize(num_series("swap_used_mib")),
        "disk_io_util_pct": summarize(num_series("disk_io_util_pct")),
        "disk_rw_kib_s": summarize(num_series("disk_rw_kib_s")),
        "docker_containers": summarize(num_series("docker_containers")),
    }


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--meta", required=True)
    ap.add_argument("--one-stack-log", required=True)
    ap.add_argument("--two-stack-slot0-log", required=True)
    ap.add_argument("--two-stack-slot1-log", required=True)
    ap.add_argument("--telemetry-1stack", required=True)
    ap.add_argument("--telemetry-2stack", required=True)
    ap.add_argument("--isolation-json", required=True)
    ap.add_argument("--out-json", required=True)
    ap.add_argument("--out-md", required=True)
    args = ap.parse_args()

    meta = json.loads(pathlib.Path(args.meta).read_text(encoding="utf-8"))
    isolation = (
        json.loads(pathlib.Path(args.isolation_json).read_text(encoding="utf-8"))
        if pathlib.Path(args.isolation_json).is_file()
        else {"passed": False, "reason": "isolation file missing"}
    )

    walls_1 = parse_cell_walls([pathlib.Path(args.one_stack_log)])
    walls_2 = parse_cell_walls(
        [pathlib.Path(args.two_stack_slot0_log), pathlib.Path(args.two_stack_slot1_log)]
    )

    all_labels = sorted(set(walls_1) | set(walls_2))
    per_cell: list[dict[str, Any]] = []
    max_regression_pct = 0.0
    for label in all_labels:
        v1 = max(walls_1[label]) if label in walls_1 else None
        v2 = max(walls_2[label]) if label in walls_2 else None
        delta_s = (v2 - v1) if (v1 is not None and v2 is not None) else None
        delta_pct = round((delta_s / v1) * 100.0, 1) if (delta_s is not None and v1 and v1 > 0) else None
        if delta_pct is not None and delta_pct > max_regression_pct:
            max_regression_pct = delta_pct
        per_cell.append(
            {
                "cell": label,
                "one_stack_s": v1,
                "two_stack_s": v2,
                "delta_s": delta_s,
                "delta_pct": delta_pct,
                "one_stack_runs": walls_1.get(label, []),
                "two_stack_runs": walls_2.get(label, []),
            }
        )

    w1 = int(meta["one_stack_wall_s"])
    w2 = int(meta["two_stack_wall_s"])
    speedup_pct = round(((w1 - w2) / w1) * 100.0, 1) if w1 > 0 else 0.0
    both_ok = int(meta["one_stack_rc"]) == 0 and int(meta["two_stack_slot0_rc"]) == 0 and int(meta["two_stack_slot1_rc"]) == 0
    iso_ok = bool(isolation.get("passed"))
    cells_measured = len(walls_1) > 0 and set(walls_1) == set(walls_2)

    if both_ok and iso_ok and cells_measured and speedup_pct >= 15.0 and max_regression_pct <= 25.0:
        verdict = "RECOMMEND_ADOPT"
        verdict_reason = f"2-stack improved shard wall time by {speedup_pct}% ({w1}s -> {w2}s) with max per-cell delta {max_regression_pct}% and clean isolation"
    else:
        verdict = "KEEP_1_STACK_DEFAULT"
        reasons = []
        if not both_ok:
            reasons.append("non-zero leg exit status")
        if not iso_ok:
            reasons.append("isolation check failed")
        if not walls_1:
            reasons.append("no per-cell wall times parsed from 1-stack log")
        elif set(walls_1) != set(walls_2):
            reasons.append(f"measured cell sets differ between legs (1-stack={len(walls_1)}, 2-stack={len(walls_2)})")
        if speedup_pct < 15.0:
            reasons.append(f"wall-time improvement {speedup_pct}% below 15% adoption floor")
        if max_regression_pct > 25.0:
            reasons.append(f"max per-cell slowdown {max_regression_pct}% exceeded 25% guard")
        verdict_reason = "; ".join(reasons)

    report = {
        "meta": meta,
        "summary": {
            "one_stack_wall_s": w1,
            "two_stack_wall_s": w2,
            "wall_delta_s": w2 - w1,
            "speedup_pct": speedup_pct,
            "max_per_cell_regression_pct": max_regression_pct,
            "verdict": verdict,
            "verdict_reason": verdict_reason,
        },
        "per_cell": per_cell,
        "telemetry": {
            "one_stack": parse_telemetry(pathlib.Path(args.telemetry_1stack)),
            "two_stack": parse_telemetry(pathlib.Path(args.telemetry_2stack)),
        },
        "isolation": isolation,
    }

    pathlib.Path(args.out_json).write_text(json.dumps(report, indent=2, sort_keys=True) + "\n", encoding="utf-8")

    md = [
        "# Ifá Fault-Injection 1-Stack vs 2-Stacks-Per-Runner Trial (#8791)",
        "",
        f"- **HEAD**: `{meta.get('head_sha', 'unknown')}`",
        f"- **Host**: `{meta.get('host_os', 'unknown')}` / `{meta.get('host_cpus', '?')}` vCPU / `{meta.get('host_mem_mib', '?')}` MiB RAM",
        f"- **Tuning (identical on both legs)**: `ESHU_PG_SHARED_BUFFERS={meta.get('pg_shared_buffers')}`, `ESHU_NEO4J_HEAP_MAX_SIZE={meta.get('neo4j_heap')}`, `ESHU_NEO4J_PAGECACHE_SIZE={meta.get('neo4j_pagecache')}`",
        f"- **Slice**: `{meta.get('slice_label')}` ({len(meta.get('all_cells', []))} cells; slot0={len(meta.get('slot0_cells', []))}, slot1={len(meta.get('slot1_cells', []))})",
        f"- **Verdict**: **{verdict}** — {verdict_reason}",
        "",
        "## Shard Wall Time",
        "",
        "| Leg | Total Wall Time (s) | Exit Code(s) |",
        "| --- | ---: | --- |",
        f"| 1-stack (sequential) | {w1} | {meta.get('one_stack_rc')} |",
        f"| 2-stacks (concurrent) | {w2} | slot0={meta.get('two_stack_slot0_rc')}, slot1={meta.get('two_stack_slot1_rc')} (slot0={meta.get('two_stack_slot0_wall_s')}s, slot1={meta.get('two_stack_slot1_wall_s')}s) |",
        f"| **Delta / Speedup** | **{w2 - w1:+d}s ({speedup_pct:+.1f}%)** | |",
        "",
        "## Per-Cell Wall Time",
        "",
        "| Cell | 1-Stack (s) | 2-Stack (s) | Delta (s) | Delta (%) |",
        "| --- | ---: | ---: | ---: | ---: |",
    ]
    for row in per_cell:
        v1_s = str(row["one_stack_s"]) if row["one_stack_s"] is not None else "n/a"
        v2_s = str(row["two_stack_s"]) if row["two_stack_s"] is not None else "n/a"
        ds = f"{row['delta_s']:+d}" if row["delta_s"] is not None else "n/a"
        dp = f"{row['delta_pct']:+.1f}%" if row["delta_pct"] is not None else "n/a"
        md.append(f"| `{row['cell']}` | {v1_s} | {v2_s} | {ds} | {dp} |")

    t1 = report["telemetry"]["one_stack"]
    t2 = report["telemetry"]["two_stack"]
    md.extend(["", "## Host Telemetry (CPU / Memory / Disk I/O)", "", "| Metric | 1-Stack (mean / max) | 2-Stack (mean / max) |", "| --- | --- | --- |"])
    for key, label in [
        ("cpu_busy_pct", "CPU busy %"),
        ("cpu_iowait_pct", "CPU iowait %"),
        ("mem_used_mib", "Memory used (MiB)"),
        ("mem_avail_mib", "Memory available (MiB)"),
        ("swap_used_mib", "Swap used (MiB)"),
        ("disk_io_util_pct", "Disk I/O util %"),
        ("disk_rw_kib_s", "Disk R/W (KiB/s)"),
        ("docker_containers", "Running Docker containers"),
    ]:
        s1 = f"{t1[key]['mean']} / {t1[key]['max']}" if t1.get(key) else "n/a"
        s2 = f"{t2[key]['mean']} / {t2[key]['max']}" if t2.get(key) else "n/a"
        md.append(f"| {label} | {s1} | {s2} |")

    md.extend(
        [
            "",
            "## Isolation Verification",
            "",
            f"- **Passed**: `{iso_ok}`",
            f"- **Distinct projects**: `{isolation.get('slot0_project')}` vs `{isolation.get('slot1_project')}`",
            f"- **Distinct ports**: `{isolation.get('slot0_ports')}` vs `{isolation.get('slot1_ports')}`",
            f"- **Simultaneous live stacks observed**: `{isolation.get('simultaneous_observed', False)}`",
            f"- **Shared volumes / networks / containers**: `{isolation.get('overlap_count', 'unknown')}`",
            f"- **Leftover containers / volumes after teardown**: `{isolation.get('leftover_count', 'unknown')}`",
            "",
        ]
    )

    pathlib.Path(args.out_md).write_text("\n".join(md), encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
