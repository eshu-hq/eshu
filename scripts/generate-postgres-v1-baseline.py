#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Generate the Wave 2A v1.0 Postgres baselines (001/002 + deferred variant).

Driven by scripts/generate-postgres-v1-baseline.sh, which replays the
pre-squash migrations from a git ref on a digest-pinned Postgres 18 and
hands this program two databases: gen_np (only non-PublicOnly files,
minus 558) and gen_full (every file). This program:

* transforms the gen_np schema dump into idempotent, unqualified
  001_baseline.sql (IF NOT EXISTS / OR REPLACE / guarded DO blocks for
  constraints, partition attaches, and identity columns; the pg_trgm
  extension is left unpinned so it lands in the current schema),
* carries reference/singleton seed rows (C10 bucket 1) from gen_np via
  pg_dump --data-only with replay timestamps normalized to
  clock_timestamp() so regeneration is byte-identical,
* derives 001_baseline.deferred.sql by dropping the four trigram GIN
  index statements and forcing the content-substring singleton to
  'not_built',
* concatenates the 37 PublicOnly files verbatim into
  002_baseline_public_only.sql (top-level seed INSERTs gain
  ON CONFLICT DO NOTHING when absent; environment-capturing statements
  stay verbatim and run at apply time),
* appends sequence setval pins captured from the replay databases.

Reads/writes use newline='' throughout: one shipped check constraint
contains literal U+2028/U+2029 whitespace, which Python's universal
newline handling would otherwise corrupt.
"""

import os
import re
import subprocess
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "lib"))

from generate_baseline_search_path import converge_search_path  # noqa: E402

CONTAINER = os.environ["GEN_PG_CONTAINER"]
NP_DB = os.environ["GEN_NP_DB"]
FULL_DB = os.environ["GEN_FULL_DB"]
SRC_REF = os.environ["GEN_SRC_REF"]
IMAGE_DIGEST = os.environ["GEN_IMAGE_DIGEST"]
OUT_DIR = sys.argv[1]
TMP = sys.argv[2]

TRI_INDEXES = [
    "content_files_content_trgm_idx",
    "content_entities_source_trgm_idx",
    "content_entities_name_trgm_idx",
    "content_files_relative_path_trgm_idx",
]
STATE_SEED = """INSERT INTO content_substring_index_state (singleton, state, build_completed_at, updated_at)
VALUES (TRUE, CASE WHEN eshu_content_substring_indexes_valid() THEN 'ready' ELSE 'not_built' END, CASE WHEN eshu_content_substring_indexes_valid() THEN clock_timestamp() ELSE NULL END, clock_timestamp())
ON CONFLICT (singleton) DO NOTHING;

UPDATE content_substring_index_state
SET state = 'not_built', build_completed_at = NULL, updated_at = clock_timestamp()
WHERE singleton = TRUE AND state = 'ready' AND NOT eshu_content_substring_indexes_valid();

UPDATE content_substring_index_state
SET state = 'ready', build_completed_at = coalesce(build_completed_at, clock_timestamp()), failed_at = NULL, failure_class = '', updated_at = clock_timestamp()
WHERE singleton = TRUE AND state <> 'ready' AND eshu_content_substring_indexes_valid();
"""

# pg_dump --no-privileges strips the REVOKE ALL ... FROM PUBLIC statements
# the pre-squash migrations issued after creating these objects, and the
# dump-time default grants EXECUTE on every function to PUBLIC. Re-emit
# the revokes for every revoked pre-squash object that still exists in
# the v1 catalog (supply_chain_impact_finding_supports_mark_dirty is
# absent: migration 545 dropped it, so it stays out).
REVOKE_BLOCK = """-- Revoke PUBLIC privileges stripped by pg_dump --no-privileges: the
-- pre-squash migrations revoked PUBLIC access on these SECURITY
-- DEFINER trigger functions (and the two authority tables) after
-- creation; the dump-time default would otherwise grant EXECUTE on
-- every function to PUBLIC.
REVOKE ALL ON FUNCTION advisory_catalog_capture_generation_change() FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_capture_scope_change() FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_generation_has_facts(TEXT, TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_scope_has_rollup_keys(TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION changed_since_cleanup_deleted_scopes() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_delete() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_insert() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_update() FROM PUBLIC;
REVOKE ALL ON FUNCTION generation_retention_row_count_cache_cleanup() FROM PUBLIC;
REVOKE ALL ON FUNCTION supply_chain_impact_winners_capture_activation() FROM PUBLIC;
REVOKE ALL ON FUNCTION supply_chain_impact_winners_capture_scope_delete() FROM PUBLIC;
REVOKE ALL ON owned_target_slot_progress FROM PUBLIC;
REVOKE ALL ON scanner_image_discovery_cursors FROM PUBLIC;
"""


def split_sql(text):
    """Split SQL into statements, tracking quotes, dollar tags, comments."""
    stmts, i, n, start = [], 0, len(text), 0
    while i < n:
        c = text[i]
        if c == "-" and text[i : i + 2] == "--":
            j = text.find("\n", i)
            i = n if j < 0 else j
            continue
        if c == "/" and text[i : i + 2] == "/*":
            j = text.find("*/", i + 2)
            i = n if j < 0 else j + 2
            continue
        if c == "'":
            i += 1
            while i < n:
                if text[i] == "'":
                    if text[i + 1 : i + 2] == "'":
                        i += 2
                        continue
                    i += 1
                    break
                i += 1
            continue
        if c == '"':
            i += 1
            while i < n and text[i] != '"':
                i += 1
            i += 1
            continue
        if c == "$":
            m = re.match(r"\$([A-Za-z_][A-Za-z0-9_]*)?\$", text[i:])
            if m:
                tag = m.group(0)
                j = text.find(tag, i + len(tag))
                if j < 0:
                    i = n
                    break
                i = j + len(tag)
                continue
        if c == ";":
            stmts.append(text[start : i + 1])
            start = i + 1
        i += 1
    if text[start:].strip():
        stmts.append(text[start:])
    return stmts


def code_only(stmt):
    """Blank quoted/comment/dollar regions (same length) for classification."""
    out = list(stmt)
    i, n = 0, len(stmt)

    def blank(a, b):
        for k in range(a, min(b, n)):
            if out[k] != "\n":
                out[k] = " "

    while i < n:
        c = stmt[i]
        if c == "-" and stmt[i : i + 2] == "--":
            j = stmt.find("\n", i)
            j = n if j < 0 else j
            blank(i, j)
            i = j
            continue
        if c == "/" and stmt[i : i + 2] == "/*":
            j = stmt.find("*/", i + 2)
            j = n if j < 0 else j + 2
            blank(i, j)
            i = j
            continue
        if c == "'":
            j = i + 1
            while j < n:
                if stmt[j] == "'":
                    if stmt[j + 1 : j + 2] == "'":
                        j += 2
                        continue
                    j += 1
                    break
                j += 1
            blank(i, j)
            i = j
            continue
        if c == '"':
            j = i + 1
            while j < n and stmt[j] != '"':
                j += 1
            blank(i, j + 1)
            i = j + 1
            continue
        if c == "$":
            m = re.match(r"\$([A-Za-z_][A-Za-z0-9_]*)?\$", stmt[i:])
            if m:
                tag = m.group(0)
                j = stmt.find(tag, i + len(tag))
                j = n if j < 0 else j + len(tag)
                blank(i, j)
                i = j
                continue
        i += 1
    return "".join(out)


def fix_regclass_literals(stmt):
    """'public.name'::regclass outside dollar bodies -> 'name'::regclass.

    pg_dump artifact only; intentional 'public.' pins inside function
    bodies (dollar-quoted) are preserved verbatim.
    """
    parts = re.split(
        r"(\$[A-Za-z_][A-Za-z0-9_]*\$.*?\$[A-Za-z_][A-Za-z0-9_]*\$|\$\$.*?\$\$)",
        stmt,
        flags=re.S,
    )
    for i in range(0, len(parts), 2):
        parts[i] = re.sub(r"'public\.([A-Za-z0-9_]+)'::regclass", r"'\1'::regclass", parts[i])
    return "".join(parts)


def strip_public(stmt):
    """Remove public. qualification in code regions only."""
    stmt = fix_regclass_literals(stmt)
    code = code_only(stmt)
    res, pos = [], 0
    for m in re.finditer(r'(?<![A-Za-z0-9_".])public\.', code):
        if not re.match(r'[A-Za-z_"]', code[m.end() : m.end() + 1] or ""):
            continue
        res.append(stmt[pos : m.start()])
        pos = m.end()
    res.append(stmt[pos:])
    return "".join(res)


def guard_wrap(core, cond):
    inner = core.rstrip().rstrip(";")
    return f"DO $baseline_guard$ BEGIN IF NOT EXISTS ({cond}) THEN {inner}; END IF; END $baseline_guard$;"


def add_if_not_exists(stmt, pattern):
    code = code_only(stmt)
    m = re.search(pattern, code, re.I)
    if not m:
        return stmt
    return stmt[: m.start()] + m.group(1) + " IF NOT EXISTS " + m.group(2) + stmt[m.end() :]


def transform_dump_stmt(raw):
    code = code_only(raw)
    s = code.strip()
    if not s or s == ";":
        return raw
    head = s.upper()
    if head.startswith("SET ") or "PG_CATALOG.SET_CONFIG" in head.replace(" ", ""):
        return None
    if re.match(r"CREATE\s+EXTENSION\s+IF\s+NOT\s+EXISTS", s):
        return re.sub(r"\s+WITH\s+SCHEMA\s+[\w\".]+", "", strip_public(raw), flags=re.I)
    if re.match(r"CREATE\s+(?:UNLOGGED\s+)?TABLE\s", s) and "IF NOT EXISTS" not in head[:80]:
        return strip_public(add_if_not_exists(raw, r"(CREATE\s+(?:UNLOGGED\s+)?TABLE)\s+([\w\".]+)"))
    if re.match(r"CREATE\s+(?:UNIQUE\s+)?INDEX\s", s) and "IF NOT EXISTS" not in head[:90]:
        return strip_public(add_if_not_exists(raw, r"(CREATE\s+(?:UNIQUE\s+)?INDEX)\s+([\w\".]+)"))
    if re.match(r"CREATE\s+SEQUENCE\s", s) and "IF NOT EXISTS" not in head[:80]:
        return strip_public(add_if_not_exists(raw, r"(CREATE\s+SEQUENCE)\s+([\w\".]+)"))
    if re.match(r"CREATE\s+STATISTICS\s", s) and "IF NOT EXISTS" not in head[:90]:
        return strip_public(add_if_not_exists(raw, r"(CREATE\s+STATISTICS)\s+([\w\".]+)"))
    if re.match(r"CREATE\s+SCHEMA\s", s) and "IF NOT EXISTS" not in head[:80]:
        return strip_public(add_if_not_exists(raw, r"(CREATE\s+SCHEMA)\s+([\w\".]+)"))
    if re.match(r"CREATE\s+TABLE\s", s) or re.match(r"CREATE\s+(?:UNIQUE\s+)?INDEX\s", s):
        return strip_public(raw)
    if re.match(r"CREATE\s+FUNCTION\s", s):
        out = strip_public(re.sub(r"CREATE\s+FUNCTION\s", "CREATE OR REPLACE FUNCTION ", raw, count=1, flags=re.I))
        return converge_search_path(out, code_only(out))
    if re.match(r"CREATE\s+VIEW\s", s):
        return strip_public(re.sub(r"CREATE\s+VIEW\s", "CREATE OR REPLACE VIEW ", raw, count=1, flags=re.I))
    if re.match(r"CREATE\s+TRIGGER\s", s):
        return strip_public(re.sub(r"CREATE\s+TRIGGER\s", "CREATE OR REPLACE TRIGGER ", raw, count=1, flags=re.I))
    m = re.match(r"CREATE\s+CONSTRAINT\s+TRIGGER\s+([\w\"]+)", s)
    if m:
        table = re.search(r"\sON\s+([\w\".]+)", s).group(1)
        name = m.group(1).strip('"')
        return f"DROP TRIGGER IF EXISTS {name} ON {strip_public(table)};\n" + strip_public(raw)
    m = re.match(r"ALTER\s+TABLE\s+(?:ONLY\s+)?([\w\".]+)\s+ADD\s+CONSTRAINT\s+([\w\"]+)", s)
    if m:
        table = strip_public(m.group(1))
        cname = m.group(2).strip('"').replace("'", "''")
        core = strip_public(raw)
        idx = code_only(core).upper().find("ALTER TABLE")
        core = core[idx:] if idx >= 0 else core
        cond = f"SELECT 1 FROM pg_constraint WHERE conname = '{cname}' AND conrelid = '{table}'::regclass"
        return guard_wrap(core, cond) + "\n"
    m = re.match(
        r"ALTER\s+(?:TABLE\s+(?:ONLY\s+)?([\w\".]+)|INDEX\s+([\w\".]+))\s+ATTACH\s+PARTITION\s+([\w\".]+)", s
    )
    if m:
        parent = strip_public(m.group(1) or m.group(2))
        child = strip_public(m.group(3))
        core = strip_public(raw)
        idx = code_only(core).upper().find("ALTER ")
        core = core[idx:] if idx >= 0 else core
        cond = f"SELECT 1 FROM pg_inherits WHERE inhparent = '{parent}'::regclass AND inhrelid = '{child}'::regclass"
        return guard_wrap(core, cond) + "\n"
    m = re.match(r"ALTER\s+TABLE\s+(?:ONLY\s+)?([\w\".]+)\s+ALTER\s+COLUMN\s+([\w\"]+)\s+ADD\s+GENERATED", s)
    if m:
        table = strip_public(m.group(1))
        col = m.group(2).strip('"').replace("'", "''")
        core = strip_public(raw)
        idx = code_only(core).upper().find("ALTER ")
        core = core[idx:] if idx >= 0 else core
        cond = f"SELECT 1 FROM pg_attribute WHERE attrelid = '{table}'::regclass AND attname = '{col}' AND attidentity <> ''"
        return guard_wrap(core, cond) + "\n"
    return strip_public(raw)


def transform_dump(text):
    text = "\n".join(l for l in text.split("\n") if not l.startswith("\\"))
    out = []
    for raw in split_sql(text):
        t = transform_dump_stmt(raw)
        if t is None or not code_only(t).strip().strip(";"):
            continue
        out.append(t.rstrip() + "\n")
    return "\n".join(out)


def transform_002(text):
    out = []
    for raw in split_sql(text):
        code = code_only(raw)
        if not code.strip().strip(";"):
            continue
        stmt = raw.rstrip()
        if re.search(r"\bINSERT\s+INTO\b", code, re.I) and "ON CONFLICT" not in code.upper():
            stmt = stmt[:-1].rstrip() + " ON CONFLICT DO NOTHING;"
        out.append(stmt)
    return "\n\n".join(out) + "\n"


def pg(db, sql):
    r = subprocess.run(
        ["docker", "exec", CONTAINER, "psql", "-U", "postgres", "-d", db, "-At", "-F", "\t", "-c", sql],
        capture_output=True,
        text=True,
    )
    if r.returncode != 0:
        raise RuntimeError(r.stderr)
    return [l for l in r.stdout.splitlines() if l]


def setvals(db, qualified, only_names=None):
    """Forward-only sequence pins: re-applying a baseline never rewinds
    a sequence an older database already advanced. is_called=false
    pins at 1 are fresh-sequence no-ops and are omitted entirely."""
    out = []
    for row in pg(db, "SELECT schemaname, sequencename FROM pg_sequences ORDER BY 1,2"):
        sch, name = row.split("\t")
        if only_names is not None and name not in only_names:
            continue
        lv, called = pg(db, f'SELECT last_value, is_called FROM "{sch}"."{name}"')[0].split("\t")
        is_called = called == "t"
        if not is_called and int(lv) == 1:
            continue
        ref = f"{sch}.{name}" if qualified else name
        if is_called:
            guard = f"NOT ic OR lv < {lv}"
            flag = "true"
        else:
            guard = f"lv < {lv}"
            flag = "false"
        out.append(
            "DO $baseline_guard$ DECLARE lv bigint; ic boolean; BEGIN "
            f"SELECT last_value, is_called INTO lv, ic FROM {ref}; "
            f"IF {guard} THEN PERFORM setval('{ref}', {lv}, {flag}); END IF; "
            "END $baseline_guard$;"
        )
    return "\n".join(out)


def seed_tables(db):
    rows = pg(
        db,
        "SELECT c.relname FROM pg_class c "
        "JOIN pg_namespace n ON n.oid = c.relnamespace "
        "WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') ORDER BY 1",
    )
    tables = []
    for name in rows:
        has_rows = pg(db, f'SELECT EXISTS (SELECT 1 FROM public."{name}" LIMIT 1)')[0]
        if has_rows == "t":
            tables.append(name)
    return tables


def dump_data(db, tables):
    args = ["docker", "exec", CONTAINER, "pg_dump", "-U", "postgres", "-d", db,
            "--data-only", "--column-inserts", "--no-owner", "--no-privileges"]
    for t in tables:
        args += ["-t", f"public.{t}"]
    r = subprocess.run(args, capture_output=True)
    if r.returncode != 0:
        raise RuntimeError(r.stderr.decode())
    return r.stdout.decode()


def normalize_ts(text):
    def rep(m):
        return m.group(0) if "infinity" in m.group(0) else "clock_timestamp()"

    text = re.sub(r"'(?:[^']|'')*'::timestamp with(?:out)? time zone", rep, text)
    return re.sub(
        r"'\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}(?::?\d{2})?|Z)?'",
        "clock_timestamp()",
        text,
    )


def seed_section(db):
    tables = [t for t in seed_tables(db) if t != "content_substring_index_state"]
    seeds = normalize_ts(dump_data(db, tables))
    seeds = "\n".join(l for l in seeds.split("\n") if not l.startswith("\\"))
    kept = []
    for raw in split_sql(seeds):
        code = code_only(raw)
        s = code.strip()
        if not s or s == ";" or s.upper().startswith(("SET ", "SELECT PG_CATALOG.")):
            continue
        stmt = strip_public(raw).rstrip()
        if "ON CONFLICT" not in code.upper():
            stmt = stmt[:-1].rstrip() + " ON CONFLICT DO NOTHING;"
        kept.append(stmt)
    disable = "\n".join(f"ALTER TABLE {t} DISABLE TRIGGER USER;" for t in tables)
    enable = "\n".join(f"ALTER TABLE {t} ENABLE TRIGGER USER;" for t in tables)
    return disable + "\n\n" + "\n".join(kept) + "\n" + enable + "\n"


def header(title, extra):
    return (
        "-- SPDX-License-Identifier: MIT\n"
        "-- Copyright (c) 2025-2026 eshu-hq\n"
        "--\n"
        f"-- {title}\n"
        f"-- Source ref {SRC_REF} (archive tag archive/pre-v1-migrations-598);\n"
        f"-- Postgres image {IMAGE_DIGEST}.\n"
        "-- Generated by scripts/generate-postgres-v1-baseline.sh; do not\n"
        "-- hand-edit (regenerate instead). Idempotent: safe to re-apply.\n"
        f"{extra}"
    )


def main():
    body001 = transform_dump(open(os.path.join(TMP, "np_dump.sql"), newline="").read())
    body002 = transform_002(open(os.path.join(TMP, "pubonly_concat.sql"), newline="").read())
    h1 = header(
        "Wave 2A v1.0 baseline (Option A squash of the pre-squash migrations).",
        "-- Objects are unqualified so the file applies under any search_path;\n"
        "-- literal 'public.' strings inside function bodies are intentional.\n",
    )
    full001 = (
        h1
        + "SET check_function_bodies = false;\n\n"
        + body001
        + "\n-- Seed rows (reference/singleton census, C10 bucket 1).\n"
        + seed_section(NP_DB)
        + "\n"
        + STATE_SEED
        + "\n-- Sequence last_values carried from the pre-squash replay.\n"
        + setvals(NP_DB, qualified=False)
        + "\n\n"
        + REVOKE_BLOCK
        + "\nSET check_function_bodies = true;\n"
    )
    with open(os.path.join(OUT_DIR, "001_baseline.sql"), "w", newline="") as f:
        f.write(full001)
    kept = []
    for raw in split_sql(full001):
        if re.search(r"CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?(" + "|".join(TRI_INDEXES) + r")\b", code_only(raw)):
            continue
        kept.append(raw)
    deferred = "".join(kept)
    deferred = deferred.replace(
        "CASE WHEN eshu_content_substring_indexes_valid() THEN 'ready' ELSE 'not_built' END", "'not_built'"
    ).replace(
        "CASE WHEN eshu_content_substring_indexes_valid() THEN clock_timestamp() ELSE NULL END", "NULL"
    )
    if "'not_built'" not in deferred:
        raise RuntimeError("deferred variant derivation failed")
    deferred = deferred.rstrip("\n") + "\n"
    with open(os.path.join(OUT_DIR, "001_baseline.deferred.sql"), "w", newline="") as f:
        f.write(deferred)
    h2 = header(
        "Wave 2A v1.0 PublicOnly authority baseline (37 publicOnly files verbatim).",
        "-- PublicOnly: applies only in the public schema. Apply-time\n"
        "-- environment-capturing statements are preserved verbatim and\n"
        "-- execute at apply time, never frozen generation-DB literals.\n",
    )
    seq002 = set(
        re.findall(
            r"CREATE\s+SEQUENCE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:\w+\.)?\"?(\w+)\"?",
            body002,
            re.I,
        )
    )
    full002 = (
        h2
        + body002
        + "\n-- Sequence last_values carried from the full pre-squash replay.\n"
        + setvals(FULL_DB, qualified=True, only_names=seq002)
        + "\n"
    )
    with open(os.path.join(OUT_DIR, "002_baseline_public_only.sql"), "w", newline="") as f:
        f.write(full002)
    print("wrote 001_baseline.sql, 001_baseline.deferred.sql, 002_baseline_public_only.sql")


if __name__ == "__main__":
    main()
