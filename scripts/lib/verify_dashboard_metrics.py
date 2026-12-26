#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Validate Grafana dashboard metric references against compiled Go registrations."""

from __future__ import annotations

import json
import os
import re
import sys
from pathlib import Path

SKIP_DIRS = {".git", "testdata", "fixtures", "vendor", "node_modules"}

OTEL_HISTOGRAMS = {"Int64Histogram", "Float64Histogram"}
OTEL_COUNTERS = {
    "Int64Counter",
    "Float64Counter",
    "Int64ObservableCounter",
    "Float64ObservableCounter",
}
OTEL_GAUGES = {
    "Int64UpDownCounter",
    "Float64UpDownCounter",
    "Int64Gauge",
    "Float64Gauge",
    "Int64ObservableUpDownCounter",
    "Float64ObservableUpDownCounter",
    "Int64ObservableGauge",
    "Float64ObservableGauge",
}
OTEL_ALL = OTEL_HISTOGRAMS | OTEL_COUNTERS | OTEL_GAUGES

OTEL_CALL_RE = re.compile(
    r"\.\s*(" + "|".join(sorted(OTEL_ALL)) + r")\s*\("
)
PROM_OPTS_RE = re.compile(
    r"\bprometheus\.(Histogram|Summary|Counter|Gauge|Untyped)(?:Vec)?Opts\s*\{"
)
CONST_ASSIGN_RE = re.compile(
    r"\b([A-Za-z_][A-Za-z0-9_]*)\s*(?:string\s*)?=\s*\"(eshu_[A-Za-z0-9_]+)\""
)
WITH_UNIT_RE = re.compile(r'WithUnit\(\s*"([^"]+)"\s*\)')
RUNTIME_WRITE_RE = re.compile(r'\bwrite(?:Gauge|Counter)\(\s*"(eshu_runtime_[A-Za-z0-9_]+)"')
LABEL_VALUES_RE = re.compile(r"label_values\(\s*([A-Za-z_:][A-Za-z0-9_:]*)")
ESHU_IDENT_RE = re.compile(r"(?<![A-Za-z0-9_:$])(eshu_[A-Za-z0-9_]+)\b(?!\s*(?:=|!=|=~|!~))")


def strip_go_comments(src: str) -> str:
    """Remove // and /* */ comments while preserving string/raw/rune literals."""
    out: list[str] = []
    i = 0
    n = len(src)
    while i < n:
        c = src[i]
        if c == '"':
            j = i + 1
            while j < n:
                if src[j] == "\\" and j + 1 < n:
                    j += 2
                    continue
                if src[j] == '"':
                    j += 1
                    break
                j += 1
            out.append(src[i:j])
            i = j
        elif c == "`":
            j = src.find("`", i + 1)
            j = n if j == -1 else j + 1
            out.append(src[i:j])
            i = j
        elif c == "'":
            j = i + 1
            while j < n:
                if src[j] == "\\" and j + 1 < n:
                    j += 2
                    continue
                if src[j] == "'":
                    j += 1
                    break
                j += 1
            out.append(src[i:j])
            i = j
        elif c == "/" and i + 1 < n and src[i + 1] == "/":
            j = src.find("\n", i + 2)
            i = n if j == -1 else j
        elif c == "/" and i + 1 < n and src[i + 1] == "*":
            j = src.find("*/", i + 2)
            i = n if j == -1 else j + 2
            out.append(" ")
        else:
            out.append(c)
            i += 1
    return "".join(out)


def extract_balanced(src: str, open_idx: int, open_ch: str, close_ch: str) -> str:
    """Return substring inside matching delimiters starting at open_idx."""
    depth = 0
    i = open_idx
    n = len(src)
    while i < n:
        c = src[i]
        if c == '"':
            i += 1
            while i < n:
                if src[i] == "\\" and i + 1 < n:
                    i += 2
                    continue
                if src[i] == '"':
                    i += 1
                    break
                i += 1
            continue
        if c == "`":
            j = src.find("`", i + 1)
            i = n if j == -1 else j + 1
            continue
        if c == open_ch:
            depth += 1
        elif c == close_ch:
            depth -= 1
            if depth == 0:
                return src[open_idx + 1 : i]
        i += 1
    return src[open_idx + 1 :]


def apply_otel_unit(name: str, body: str) -> str:
    m = WITH_UNIT_RE.search(body)
    if not m:
        return name
    unit = m.group(1)
    if unit == "s" and not name.endswith("_seconds"):
        return name + "_seconds"
    if unit == "By" and not name.endswith("_bytes"):
        return name + "_bytes"
    return name


def collect_go_metrics(go_dir: Path) -> tuple[set[str], set[str]]:
    """Return (valid_prometheus_metrics, bare_histogram_names) from compiled Go files."""
    valid: set[str] = set()
    histograms: set[str] = set()
    files_by_dir: dict[Path, list[tuple[Path, str]]] = {}

    for root, dirs, files in os.walk(go_dir):
        dirs[:] = [d for d in dirs if d not in SKIP_DIRS and not d.startswith(".")]
        root_path = Path(root)
        for fname in files:
            if not fname.endswith(".go") or fname.endswith("_test.go"):
                continue
            fpath = root_path / fname
            cleaned = strip_go_comments(fpath.read_text(encoding="utf-8"))
            files_by_dir.setdefault(root_path, []).append((fpath, cleaned))

    for pkg_dir, entries in files_by_dir.items():
        pkg_consts: dict[str, str] = {}
        for _, cleaned in entries:
            for cm in CONST_ASSIGN_RE.finditer(cleaned):
                pkg_consts[cm.group(1)] = cm.group(2)

        for fpath, cleaned in entries:
            for m in OTEL_CALL_RE.finditer(cleaned):
                method = m.group(1)
                args = extract_balanced(cleaned, m.end() - 1, "(", ")")
                first_arg = args.split(",", 1)[0].strip()
                name = ""
                if first_arg.startswith('"') and first_arg.endswith('"'):
                    name = first_arg[1:-1]
                elif first_arg in pkg_consts:
                    name = pkg_consts[first_arg]
                if not name:
                    continue
                base = apply_otel_unit(name, args)
                if method in OTEL_HISTOGRAMS:
                    histograms.add(base)
                    valid.update((f"{base}_bucket", f"{base}_sum", f"{base}_count"))
                elif method in OTEL_COUNTERS:
                    valid.add(base if base.endswith("_total") else f"{base}_total")
                else:
                    valid.add(base)

            for m in PROM_OPTS_RE.finditer(cleaned):
                kind = m.group(1)
                body = extract_balanced(cleaned, m.end() - 1, "{", "}")
                parts = []
                for field in ("Namespace", "Subsystem", "Name"):
                    fm = re.search(rf'\b{field}\s*:\s*"([^"]+)"', body)
                    if fm:
                        parts.append(fm.group(1))
                if not parts:
                    continue
                full = "_".join(parts)
                if kind == "Histogram":
                    histograms.add(full)
                    valid.update((f"{full}_bucket", f"{full}_sum", f"{full}_count"))
                elif kind == "Summary":
                    valid.update((full, f"{full}_sum", f"{full}_count"))
                else:
                    valid.add(full)

            if fpath.as_posix().endswith("internal/runtime/metrics.go"):
                for rm in RUNTIME_WRITE_RE.finditer(cleaned):
                    valid.add(rm.group(1))

    return valid, histograms


def strip_promql_strings(expr: str) -> str:
    """Replace quoted string literals in PromQL so label values are not scanned."""
    return re.sub(r'"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\])*\'|`[^`]*`', '""', expr)


def check_metric_ref(
    metric: str,
    location: str,
    valid: set[str],
    histograms: set[str],
    errors: list[str],
) -> None:
    if not metric.startswith("eshu_"):
        return
    if metric in histograms:
        errors.append(
            f"{location}: bare histogram metric '{metric}' "
            f"(use {metric}_bucket, {metric}_count, or {metric}_sum)"
        )
    elif metric not in valid:
        errors.append(f"{location}: unregistered metric '{metric}'")


def walk_panels(
    panels: list[dict],
    rel: str,
    valid: set[str],
    histograms: set[str],
    errors: list[str],
) -> int:
    refs = 0
    for panel in panels:
        pid = panel.get("id", "?")
        title = panel.get("title", "")
        for target in panel.get("targets") or []:
            expr = target.get("expr")
            if not isinstance(expr, str) or not expr:
                continue
            cleaned = strip_promql_strings(expr)
            for m in ESHU_IDENT_RE.finditer(cleaned):
                refs += 1
                check_metric_ref(
                    m.group(1),
                    f"{rel}: panel {pid} ({title})",
                    valid,
                    histograms,
                    errors,
                )
        nested = panel.get("panels")
        if isinstance(nested, list) and nested:
            refs += walk_panels(nested, rel, valid, histograms, errors)
    return refs


def validate_repo(repo_root: Path) -> int:
    go_dir = repo_root / "go"
    dash_dir = repo_root / "docs" / "dashboards"
    if not go_dir.is_dir():
        print(f"verify-dashboard-metrics: missing {go_dir}", file=sys.stderr)
        return 1
    if not dash_dir.is_dir():
        print(f"verify-dashboard-metrics: missing {dash_dir}", file=sys.stderr)
        return 1

    dashboards = sorted(dash_dir.glob("*.json"))
    if not dashboards:
        print(f"verify-dashboard-metrics: no dashboard JSON files in {dash_dir}", file=sys.stderr)
        return 1

    valid, histograms = collect_go_metrics(go_dir)
    errors: list[str] = []
    total_refs = 0

    for dpath in dashboards:
        rel = dpath.relative_to(repo_root).as_posix()
        try:
            data = json.loads(dpath.read_text(encoding="utf-8"))
        except Exception as exc:
            errors.append(f"{rel}: invalid JSON: {exc}")
            continue

        total_refs += walk_panels(data.get("panels") or [], rel, valid, histograms, errors)

        for var in (data.get("templating") or {}).get("list") or []:
            if var.get("type") == "datasource":
                continue
            q = var.get("query")
            if isinstance(q, dict):
                q = q.get("query", "")
            if not isinstance(q, str) or not q:
                continue
            vname = var.get("name", "?")
            for lm in LABEL_VALUES_RE.finditer(q):
                metric = lm.group(1)
                if metric.startswith("eshu_"):
                    total_refs += 1
                    check_metric_ref(
                        metric,
                        f"{rel}: template variable '{vname}' label_values()",
                        valid,
                        histograms,
                        errors,
                    )

    if errors:
        for err in errors:
            print(f"verify-dashboard-metrics: FAIL: {err}", file=sys.stderr)
        print(
            f"verify-dashboard-metrics: FAILED ({len(errors)} violation(s) across {len(dashboards)} dashboard(s))",
            file=sys.stderr,
        )
        return 1

    print(
        f"verify-dashboard-metrics: PASS ({len(dashboards)} dashboards, "
        f"{total_refs} metric references validated against {len(valid)} registered metrics)"
    )
    return 0


def main() -> int:
    env_root = os.environ.get("ESHU_DASHBOARD_METRICS_REPO_ROOT")
    if len(sys.argv) > 1:
        repo_root = Path(sys.argv[1]).resolve()
    elif env_root:
        repo_root = Path(env_root).resolve()
    else:
        repo_root = Path(__file__).resolve().parents[2]
    return validate_repo(repo_root)


if __name__ == "__main__":
    raise SystemExit(main())
