#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Scale evidence driver for the #7127 PR-3a changed-since link writer.

Builds the 1.0x fixture in a disposable PostgreSQL 18 container, then runs
TestLinkScaleEvidence (go/internal/storage/postgres/freshness/links) against
it while sampling the anonymous RSS of every Postgres backend in the
container every 0.1 s. It writes the combined result to
7127-link-writer-scale-results.json beside this driver.

Schema: 001_baseline.sql from the repository, with secondary fact_records
indexes and non-changed_since triggers on fact_records/ingestion_scopes/
scope_generations dropped before bulk load to keep the 10M-row fixture load
tractable; after the load only the two fact_records indexes the link
statement can use (fact_records_scope_generation_idx and
fact_records_scope_generation_keyset_idx) are built. Gate G3's plan-shape
test runs on the full bootstrap instead.

Usage (from the repository root):
    go/internal/storage/postgres/freshness/links/testdata/7127-link-writer-scale.py --container NAME --port PORT [--start-container]
        [--skip-load] [--rounds N] [--g7-only | --g8-only] [--valid-rounds 10 --deadline 8h]

The test binary is built once at start (go test -c), so later edits to the
tree cannot change what runs. --g7-only runs gate G7 alone and waits out a
loaded host: a round counts only when the host's 1-minute load at its start
is below the CPU count, and the run ends at --valid-rounds valid rounds or
after --deadline. That mode is meant to run unattended, e.g. overnight:

    go/internal/storage/postgres/freshness/links/testdata/7127-link-writer-scale.py --container eshu-7127-g7 --port 25472 \
        --start-container --g7-only --valid-rounds 10 --deadline 8h

--g8-only runs gate G8 alone under the same load rule: rounds of 1, 2 and 4
concurrent 1.0x links (n rotated per round), each window waiting for the load
to fall below the CPU count, until every n has --valid-rounds valid windows
or --deadline passes. RssAnon is sampled per window.

--proof p3|p8b|p8c runs one proof of arbiter ruling arb-7127-g8 through
TestLinkScaleProof (--statement current|prefix selects the fixed statement
or the frozen pre-fix one); results go to
7127-link-writer-proof-<proof>-<statement>.json.

Results go to 7127-link-writer-scale-results.json (7127-link-writer-g7-results.json
with --g7-only, 7127-link-writer-g8-results.json with --g8-only). Remove the
container afterwards: docker rm -f -v NAME.
"""

import argparse
import json
import os
import subprocess
import tempfile
import threading
import time

HERE = os.path.dirname(os.path.abspath(__file__))


def _repo_root():
    """Return the repository root, following the script through moves."""
    try:
        out = subprocess.run(["git", "-C", HERE, "rev-parse", "--show-toplevel"],
                             capture_output=True, text=True, check=True)
        root = out.stdout.strip()
        if root:
            return root
    except (subprocess.CalledProcessError, OSError):
        pass
    root = HERE
    for _ in range(7):
        root = os.path.dirname(root)
    return root


ROOT = _repo_root()
MIGRATIONS = os.path.join(ROOT, "go/internal/storage/postgres/migrations")
FIXTURE = os.path.join(HERE, "7127-link-writer-fixture.sql")
RESULTS = os.path.join(HERE, "7127-link-writer-scale-results.json")
G7_RESULTS = os.path.join(HERE, "7127-link-writer-g7-results.json")
G8_RESULTS = os.path.join(HERE, "7127-link-writer-g8-results.json")
CONTAINER_ARGS = ["-e", "POSTGRES_PASSWORD=pw", "-e", "POSTGRES_DB=eshu", "--memory", "12g", "--shm-size", "2g",
                  "postgres:18-alpine", "-c", "shared_buffers=1GB", "-c", "work_mem=64MB",
                  "-c", "maintenance_work_mem=1GB", "-c", "effective_cache_size=6GB", "-c", "random_page_cost=1.1",
                  "-c", "synchronous_commit=off", "-c", "max_wal_size=8GB", "-c", "log_temp_files=0",
                  "-c", "track_io_timing=on"]
DB = "cs7127_scale"
INDEXES = [
    "CREATE INDEX IF NOT EXISTS fact_records_scope_generation_idx"
    " ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)",
    "CREATE INDEX IF NOT EXISTS fact_records_scope_generation_keyset_idx"
    " ON fact_records (scope_id, generation_id, observed_at, fact_id)",
]
SAMPLER = r'''while :; do echo SWEEP; for p in /proc/[0-9]*; do c=$(tr '\0' ' ' < $p/cmdline 2>/dev/null); case "$c" in "postgres: postgres cs7127_scale"*) echo "${p#/proc/} $(awk '/^RssAnon/{print $2}' $p/status 2>/dev/null)";; esac; done; sleep 0.1; done'''


def psql(container, sql, db=DB):
    """Runs sql through psql in the container and fails on any error."""
    subprocess.run(["docker", "exec", "-i", container, "psql", "-v", "ON_ERROR_STOP=1", "-q", "-U", "postgres",
                    "-d", db], input=sql, text=True, check=True)


DROP_FACT_RECORDS_SECONDARY_INDEXES_AND_TRIGGERS_SQL = (
    "DO $do$ DECLARE r record; BEGIN FOR r IN "
    "SELECT idx.oid::regclass::text AS name FROM pg_index i "
    "JOIN pg_class idx ON idx.oid = i.indexrelid "
    "JOIN pg_class tbl ON tbl.oid = i.indrelid "
    "WHERE NOT i.indisprimary AND NOT EXISTS "
    "(SELECT 1 FROM pg_constraint c WHERE c.conindid = i.indexrelid) "
    "AND NOT EXISTS (SELECT 1 FROM pg_inherits ih WHERE ih.inhrelid = i.indexrelid) "
    "AND (tbl.oid = to_regclass($t$fact_records$t$) OR tbl.oid IN "
    "(SELECT inhrelid FROM pg_inherits WHERE inhparent = to_regclass($t$fact_records$t$))) "
    "ORDER BY (tbl.relkind = $k$p$k$) DESC, idx.relname "
    "LOOP EXECUTE $d$DROP INDEX $d$ || r.name; END LOOP; "
    "FOR r IN SELECT tgrelid::regclass::text AS tbl, quote_ident(tgname) AS name FROM pg_trigger "
    "WHERE NOT tgisinternal AND tgname NOT LIKE $l$%changed_since%$l$ "
    "AND tgrelid IN (to_regclass($t$fact_records$t$), to_regclass($t$ingestion_scopes$t$), "
    "to_regclass($t$scope_generations$t$)) "
    "LOOP EXECUTE $dt$DROP TRIGGER $dt$ || r.name || $on$ ON $on$ || r.tbl; END LOOP; "
    "END $do$;\n"
)


def load(container):
    psql(container, f"DROP DATABASE IF EXISTS {DB} WITH (FORCE);\nCREATE DATABASE {DB};\n", db="postgres")
    psql(container, open(os.path.join(MIGRATIONS, "001_baseline.sql")).read())
    psql(container, DROP_FACT_RECORDS_SECONDARY_INDEXES_AND_TRIGGERS_SQL)
    started = time.time()
    psql(container, open(FIXTURE).read())
    loaded = time.time()
    psql(container, ";\n".join(INDEXES) + ";\nANALYZE;\n")
    return {"load_seconds": round(loaded - started, 1), "index_seconds": round(time.time() - loaded, 1)}


def sample(container, sweeps, stop):
    """Collects (time, {pid: RssAnon kB}) sweeps until stop is set."""
    proc = subprocess.Popen(["docker", "exec", container, "sh", "-c", SAMPLER], stdout=subprocess.PIPE, text=True)
    current = None
    for line in proc.stdout:
        if stop.is_set():
            break
        line = line.strip()
        if line == "SWEEP":
            if current is not None:
                sweeps.append(current)
            current = (time.time(), {})
        elif current is not None:
            parts = line.split()
            if len(parts) == 2 and parts[1].isdigit():
                current[1][parts[0]] = int(parts[1])
    proc.terminate()


def window_peak(sweeps, start, end):
    """Peak single-backend and summed RssAnon (kB) over backends above 20 MB."""
    single, total = 0, 0
    for ts, rss in sweeps:
        if start <= ts <= end:
            busy = [kb for kb in rss.values() if kb > 20000]
            single = max([single] + busy)
            total = max(total, sum(busy))
    return single, total


def start_container(name, port):
    subprocess.run(["docker", "run", "-d", "--name", name, "-p", f"127.0.0.1:{port}:5432"] + CONTAINER_ARGS,
                   check=True, stdout=subprocess.DEVNULL)
    # The image's entrypoint runs a temporary server for initdb and then
    # restarts; wait for the init to complete before trusting pg_isready.
    for _ in range(120):
        logs = subprocess.run(["docker", "logs", name], capture_output=True, text=True)
        if "PostgreSQL init process complete" in logs.stdout + logs.stderr and subprocess.run(
                ["docker", "exec", name, "pg_isready", "-U", "postgres"], stdout=subprocess.DEVNULL).returncode == 0:
            return
        time.sleep(1)
    raise SystemExit("container did not become ready")


def median(values):
    ordered = sorted(values)
    mid = len(ordered) // 2
    return ordered[mid] if len(ordered) % 2 else (ordered[mid - 1] + ordered[mid]) / 2


def g8_summary(events):
    """Per n over valid windows: median of the slowest link's wall, median and
    max summed RssAnon, median probe p95."""
    ends = {(e["n"], e["round"]): e for e in events if e["event"] == "window_end"}
    summary = {}
    for n in (1, 2, 4):
        rounds = [e for e in events if e["event"] == "incremental" and e["n"] == n and e.get("valid")]
        if not rounds:
            continue
        rss = [ends[(n, e["round"])]["peak_summed_rssanon_kb"] for e in rounds if (n, e["round"]) in ends]
        summary[str(n)] = {
            "valid_rounds": len(rounds),
            "median_slowest_wall_seconds": median([max(e["walls_seconds"]) for e in rounds]),
            "median_summed_rssanon_kb": median(rss) if rss else None,
            "max_summed_rssanon_kb": max(rss) if rss else None,
            "median_probe_p95_seconds": median([e["probe_p95_seconds"] for e in rounds]),
            "temp_files": sum(e["temp_files"] for e in rounds),
        }
    return summary


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--container", required=True)
    parser.add_argument("--port", required=True)
    parser.add_argument("--start-container", action="store_true")
    parser.add_argument("--skip-load", action="store_true")
    parser.add_argument("--rounds", default="6")
    parser.add_argument("--g7-only", action="store_true")
    parser.add_argument("--g8-only", action="store_true")
    parser.add_argument("--proof", choices=["p3", "p8b", "p8c"])
    parser.add_argument("--statement", choices=["current", "prefix"], default="current")
    parser.add_argument("--valid-rounds", default="10")
    parser.add_argument("--deadline", default="8h")
    args = parser.parse_args()
    env = dict(os.environ)
    env.pop("GOROOT", None)
    binary = os.path.join(tempfile.mkdtemp(prefix="cs7127-"), "links.test")
    subprocess.run(["go", "test", "-c", "-o", binary, "./internal/storage/postgres/freshness/links"],
                   cwd=os.path.join(ROOT, "go"), env=env, check=True)
    if args.start_container:
        start_container(args.container, args.port)
    result = {"fixture": None if args.skip_load else load(args.container), "events": []}
    sweeps, stop = [], threading.Event()
    sampler = threading.Thread(target=sample, args=(args.container, sweeps, stop), daemon=True)
    sampler.start()
    env.update(ESHU_CHANGED_SINCE_LINK_SCALE_DSN=(
        f"postgres://postgres:pw@127.0.0.1:{args.port}/{DB}?sslmode=disable"))
    if args.proof:
        env.update(ESHU_CHANGED_SINCE_LINK_SCALE_PROOF=args.proof, ESHU_CHANGED_SINCE_LINK_SCALE_STATEMENT=args.statement,
                   ESHU_CHANGED_SINCE_LINK_SCALE_ROUNDS=args.rounds)
    elif args.g8_only:
        env.update(ESHU_CHANGED_SINCE_LINK_SCALE_G8_ONLY="1", ESHU_CHANGED_SINCE_LINK_SCALE_VALID_ROUNDS=args.valid_rounds,
                   ESHU_CHANGED_SINCE_LINK_SCALE_DEADLINE=args.deadline)
    elif args.g7_only:
        env.update(ESHU_CHANGED_SINCE_LINK_SCALE_G7_ONLY="1", ESHU_CHANGED_SINCE_LINK_SCALE_ROUNDS="0",
                   ESHU_CHANGED_SINCE_LINK_SCALE_VALID_ROUNDS=args.valid_rounds,
                   ESHU_CHANGED_SINCE_LINK_SCALE_DEADLINE=args.deadline)
    else:
        env.update(ESHU_CHANGED_SINCE_LINK_SCALE_ROUNDS=args.rounds)
    test = subprocess.Popen([binary, "-test.run", "TestLinkScaleProof" if args.proof else "TestLinkScaleEvidence", "-test.count=1", "-test.v",
                             "-test.timeout", "12h"],
                            cwd=os.path.join(ROOT, "go/internal/storage/postgres/freshness/links"), env=env,
                            stdout=subprocess.PIPE, text=True)
    starts = {}
    for line in test.stdout:
        print(line, end="", flush=True)
        if not line.startswith("EVIDENCE "):
            continue
        event = json.loads(line[len("EVIDENCE "):])
        window = (event.get("n"), event.get("round", 0))
        if event["event"] == "window_start":
            starts[window] = event["unix"]
        if event["event"] == "window_end":
            single, total = window_peak(sweeps, starts[window], event["unix"])
            event["peak_backend_rssanon_kb"] = single
            event["peak_summed_rssanon_kb"] = total
        result["events"].append(event)
    result["go_test_rc"] = test.wait()
    stop.set()
    valid = [e["ratio"] for e in result["events"] if e.get("event") == "g7_round" and e.get("valid")]
    roots = [e["root_ratio"] for e in result["events"] if e.get("event") == "g7_round" and e.get("valid")]
    if valid:
        result["g7_valid_rounds"] = len(valid)
        result["g7_median_l1b_over_bare_b"] = sorted(valid)[len(valid) // 2] if len(valid) % 2 else \
            (sorted(valid)[len(valid) // 2 - 1] + sorted(valid)[len(valid) // 2]) / 2
        result["g7_max_root_over_bare_b"] = max(roots)
    if args.g8_only:
        result["g8_summary"] = g8_summary(result["events"])
    out = G8_RESULTS if args.g8_only else G7_RESULTS if args.g7_only else RESULTS
    if args.proof:
        out = os.path.join(HERE, "7127-link-writer-proof-%s-%s.json" % (args.proof, args.statement))
    json.dump(result, open(out, "w"), indent=1, sort_keys=True)
    open(out, "a").write("\n")
    os.remove(binary)
    print("wrote", out, "go test rc", result["go_test_rc"])
    return result["go_test_rc"]


if __name__ == "__main__":
    raise SystemExit(main())
