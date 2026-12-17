-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR4b: atomic fact_records LIST-partition cutover.
--
-- Promotes 517's shadow parent to live fact_records inside one guarded
-- idempotent DO block (a single statement, so the migrator's one-message
-- implicit transaction holds it atomically). Pure DDL: zero bulk row
-- writes, so #7961's lock-shape gate stays green. NEVER edit 001-517b.
--
-- Two paths, chosen by a pre-lock emptiness probe of live fact_records:
--
-- A. Populated DB (rows present): fail closed unless the online backfill
--    converged. Pre-checks run BEFORE the ACCESS EXCLUSIVE lock: the
--    fact_records_partition_shadow_ready_v1 marker must exist, the
--    fact_records_partition_delta log must hold zero rows, both outbound
--    foreign keys must exist on the shadow parent validated, the shadow
--    must carry exactly the 8 fixed leaves with the sole PRIMARY KEY
--    (domain_family, fact_id) and no DEFAULT partition, and every valid
--    non-PK secondary index on live fact_records must have its planned
--    shadow index(es) present and valid (parent-attached globals versus
--    leaf-local per owning family, the exact partitionbackfill routing).
--    Any miss raises and the transaction rolls back with live untouched.
--    After the lock, the zero-delta probe repeats: a delta row that landed
--    between the pre-check and the grant aborts the cutover instead of
--    stranding a live row the shadow never saw.
--
-- B. Fresh empty DB: lock, re-probe emptiness (a row that raced in aborts
--    onto the populated path on retry), then clone every valid non-PK live
--    secondary index onto the shadow parent/leaves from pg_index plus
--    pg_get_indexdef with the exact partitionbackfill routing, naming,
--    reloptions, and 63-byte truncation rules, and attach both outbound
--    foreign keys validated (instant on an empty table). No literal index
--    names appear here: dynamic cloning keeps the index-replay guards
--    green and guarantees parity with the Go Phase 2 build.
--
-- The shared swap then runs under the same ACCESS EXCLUSIVE grant: capture
-- live grants (table via relacl plus column via attacl, preserving raw
-- grantor/grantee/privilege/grant-option with PUBLIC), the 8 non-internal
-- row triggers via pg_get_triggerdef (never the delta capture trigger),
-- the 6 extended statistics objects via pg_get_statisticsobjdef, the exact
-- 478 view text of container_image_identity_current_supports, and the 264
-- authorizer body (public only: isolated runs never touch the shared
-- database-global function); drop the delta capture trigger; swap the
-- shadow into place (SET SCHEMA on public, RENAME on isolated schemas);
-- align parent-plus-8-leaf ownership to the pre-swap owner; replay grants
-- in grant-option-first passes as each recorded grantor (a stalled pass
-- fails closed) and verify the replayed relacl/attacl set equals the
-- captured pre-swap set; then replay triggers, the view
-- (security_invoker preserved, still no domain_family predicate: reader
-- roles lack that column grant until PR4d), statistics, and the authorizer
-- refresh that rebinds its fact_records rowtype.
--
-- Lock profile: one LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE with
-- SET LOCAL lock_timeout = '5s' (55P03 on contention; the migrator
-- retries). Catalog-only work besides that grant: renames, moves, and
-- empty-table index/stats creation. Quiesce the online backfill before a
-- populated cutover: a pass caught mid-flight errors loudly on the moved
-- shadow and converges on retry through the ready marker.
--
-- Operator cutover sequence (flag-day arbiter change: pre-cutover writers
-- use ON CONFLICT (fact_id) while post-cutover writers use ON CONFLICT
-- (domain_family, fact_id); mixing binary and schema versions across the
-- boundary fails with SQLSTATE 42P10, and /readyz fails closed until 522
-- commits):
--   1. Pause all fact_records writers (ingester, reducer, eshu-api
--      suppression write path) and verify boatsgroup/iac-eks-eshu#1025 and
--      #1028 column grants (SELECT (domain_family)) are synced.
--   2. Run the online partition backfill to convergence until
--      fact_records_partition_shadow_ready_v1 is recorded and
--      fact_records_partition_delta holds zero rows, then quiesce backfill.
--   3. Run the 522 bootstrap Job (single atomic swap under ACCESS EXCLUSIVE)
--      and roll out the post-522 eshu services and coordinated eshu-api PR4c
--      binary together.
--   4. Resume writers; on failure before resuming writers, roll back by
--      swapping eshu_partition_cutover_old.fact_records back into place.
--
-- Rollback soak: on a populated public cutover the pre-cutover heap stays
-- readable at eshu_partition_cutover_old.fact_records (isolated: as
-- fact_records_cutover_old with its indexes and constraints renamed aside
-- plus its statistics objects renamed aside) until a follow-up migration
-- reaps the staging objects. Fresh bootstraps drop the empty rollback heap
-- at once. Isolated shadow indexes rename to their exact canonical 63-byte
-- names from the pre-swap (shadow -> canonical) mapping recorded while the
-- verify/build loops run, so 61-63 byte names match public byte for byte
-- instead of keeping the tail the sh_ prefix truncated off.
--
-- Operator note: the 6 recreated statistics objects start empty (ANALYZE
-- inside this transaction would scan the heap under ACCESS EXCLUSIVE).
-- Run ANALYZE fact_records right after the cutover commit so the CVE and
-- enrichment probes plan from real expression statistics at once instead
-- of waiting for autovacuum.

DO $partition_cutover$
DECLARE
    v_live_schema TEXT;
    v_shadow_schema TEXT;
    v_shadow_parent TEXT;
    v_leaf_prefix TEXT;
    v_isolated BOOLEAN;
    v_old_oid OID;
    v_shadow_oid OID;
    v_new_oid OID;
    v_populated BOOLEAN;
    v_fresh BOOLEAN;
    v_executor TEXT;
    v_cur_role TEXT;
    v_old_owner TEXT;
    v_count INTEGER;
    v_def TEXT;
    v_viewdef TEXT;
    v_funcdef TEXT;
    v_rest TEXT;
    v_head TEXT;
    v_where TEXT;
    v_head_nowith TEXT;
    v_with TEXT;
    v_tablespace TEXT;
    v_wheresql TEXT;
    v_live_ns_oid OID;
    v_old_owner_oid OID;
    v_old_relacl_empty BOOLEAN := FALSE;
    v_applied BOOLEAN;
    v_ddl TEXT;
    v_target TEXT;
    v_base TEXT;
    v_new TEXT;
    v_lit TEXT;
    v_unescaped TEXT;
    v_fam TEXT;
    v_canon TEXT;
    v_key TEXT;
    v_c TEXT;
    v_prev TEXT;
    v_after TEXT;
    v_trgdefs TEXT[] := '{}';
    v_statnames TEXT[] := '{}';
    v_statdefs TEXT[] := '{}';
    v_stat_base TEXT;
    v_grant_grantor TEXT[] := '{}';
    v_grant_grantee TEXT[] := '{}';
    v_grant_priv TEXT[] := '{}';
    v_grant_opt BOOLEAN[] := '{}';
    v_grant_done BOOLEAN[] := '{}';
    v_col_grantor TEXT[] := '{}';
    v_col_grantee TEXT[] := '{}';
    v_col_name TEXT[] := '{}';
    v_col_priv TEXT[] := '{}';
    v_col_opt BOOLEAN[] := '{}';
    v_col_done BOOLEAN[] := '{}';
    v_pending INTEGER;
    v_progress BOOLEAN;
    v_seen TEXT[] := '{}';
    v_lits TEXT[] := '{}';
    v_families TEXT[] := '{}';
    v_tmp TEXT[] := '{}';
    v_idx_shadow TEXT[] := '{}';
    v_idx_canon TEXT[] := '{}';
    v_old_keys TEXT[] := '{}';
    v_new_keys TEXT[] := '{}';
    v_ordered TEXT[] := ARRAY['code', 'documentation', 'cloud_infra', 'identity_secrets', 'kubernetes_runtime', 'supply_chain', 'operations', 'reducer_derived'];
    v_live RECORD;
    v_row RECORD;
    v_match TEXT[];
    v_parent_attached BOOLEAN;
    v_inquote BOOLEAN;
    v_inspan BOOLEAN;
    v_i INTEGER;
    v_j INTEGER;
    v_k INTEGER;
    v_len INTEGER;
    v_depth INTEGER;
    v_spanstart INTEGER;
BEGIN
    -- 1. Post-cutover re-apply is a zero-lock no-op. The live table
    -- resolves in the caller's own schema only: a bare
    -- 'fact_records'::regclass would silently bind another schema's table
    -- (e.g. public's) when this schema's is absent.
    v_old_oid := to_regclass(quote_ident(current_schema()) || '.fact_records');
    IF v_old_oid IS NULL THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: %.fact_records is absent (apply the fact_records migrations before the cutover)', current_schema();
    END IF;
    IF (SELECT relkind FROM pg_class WHERE oid = v_old_oid) = 'p' THEN
        RETURN;
    END IF;
    IF (SELECT relkind FROM pg_class WHERE oid = v_old_oid) <> 'r' THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: live fact_records has relkind %, want a plain heap', (SELECT relkind FROM pg_class WHERE oid = v_old_oid);
    END IF;

    -- 2. Fail closed fast on contention; the migrator retries 55P03.
    SET LOCAL lock_timeout = '5s';

    -- 3. Resolve the shadow target exactly like 517.
    v_live_schema := current_schema();
    SELECT oid INTO v_live_ns_oid FROM pg_namespace WHERE nspname = v_live_schema;
    IF v_live_schema = 'public' THEN
        v_shadow_schema := 'eshu_partition_stage';
        v_shadow_parent := 'fact_records';
        v_leaf_prefix := 'fact_records_';
        v_isolated := FALSE;
    ELSE
        v_shadow_schema := v_live_schema;
        v_shadow_parent := 'fact_records_partition_shadow';
        v_leaf_prefix := 'fact_records_partition_shadow_';
        v_isolated := TRUE;
    END IF;
    v_shadow_oid := to_regclass(quote_ident(v_shadow_schema) || '.' || quote_ident(v_shadow_parent));
    IF v_shadow_oid IS NULL THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: shadow parent %.% is absent (apply migration 517 first; while 515/516/517/517b defer during the domain_family backfill, 522 always refuses here)', v_shadow_schema, v_shadow_parent;
    END IF;
    IF (SELECT relkind FROM pg_class WHERE oid = v_shadow_oid) <> 'p' THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: shadow %.% has relkind %, want partitioned', v_shadow_schema, v_shadow_parent, (SELECT relkind FROM pg_class WHERE oid = v_shadow_oid);
    END IF;

    -- Shadow shape on both paths: exactly the 8 fixed leaves, no DEFAULT
    -- partition, and the sole PRIMARY KEY (domain_family, fact_id).
    SELECT count(*) INTO v_count FROM pg_inherits WHERE inhparent = v_shadow_oid;
    IF v_count <> 8 THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: shadow %.% carries % leaves, want 8', v_shadow_schema, v_shadow_parent, v_count;
    END IF;
    SELECT count(*) INTO v_count
    FROM pg_class c JOIN pg_inherits i ON i.inhrelid = c.oid
    WHERE i.inhparent = v_shadow_oid AND pg_get_expr(c.relpartbound, c.oid) ILIKE '%DEFAULT%';
    IF v_count <> 0 THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: shadow %.% carries a DEFAULT partition', v_shadow_schema, v_shadow_parent;
    END IF;
    SELECT count(*) INTO v_count FROM pg_constraint WHERE conrelid = v_shadow_oid AND contype IN ('p', 'u');
    IF v_count <> 1 THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: shadow %.% holds % primary/unique constraints, want the sole primary key', v_shadow_schema, v_shadow_parent, v_count;
    END IF;
    SELECT pg_get_constraintdef(oid) INTO v_def FROM pg_constraint WHERE conrelid = v_shadow_oid AND contype = 'p';
    IF v_def IS NULL OR v_def NOT LIKE '%PRIMARY KEY (domain_family, fact_id)%' THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: shadow %.% primary key is %, want (domain_family, fact_id)', v_shadow_schema, v_shadow_parent, COALESCE(v_def, '<absent>');
    END IF;

    -- 4. Populated versus fresh, probed before any table lock.
    SELECT EXISTS (SELECT 1 FROM fact_records LIMIT 1) INTO v_populated;
    v_fresh := NOT v_populated;

    IF v_populated THEN
        -- A.1 Pre-checks BEFORE taking ACCESS EXCLUSIVE; any miss aborts
        -- with live fact_records untouched.
        IF NOT EXISTS (SELECT 1 FROM fact_records_partition_backfill_markers WHERE marker_name = 'fact_records_partition_shadow_ready_v1') THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: ready marker fact_records_partition_shadow_ready_v1 is absent; the shadow backfill has not converged';
        END IF;
        IF EXISTS (SELECT 1 FROM fact_records_partition_delta LIMIT 1) THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: fact_records_partition_delta still holds rows; drain it via the shadow backfill first';
        END IF;
        PERFORM 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_scope_id_fkey' AND contype = 'f' AND confdeltype = 'c' AND convalidated;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: shadow foreign key fact_records_scope_id_fkey is absent, not cascading, or not validated';
        END IF;
        PERFORM 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_generation_id_fkey' AND contype = 'f' AND confdeltype = 'c' AND convalidated;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: shadow foreign key fact_records_generation_id_fkey is absent, not cascading, or not validated';
        END IF;
        -- Every valid non-PK live secondary index must have its planned
        -- shadow index(es) present and valid, routed exactly like
        -- partitionbackfill (kept line-parallel with the fresh-path build
        -- loop below; the live parity proof judges both against Go).
        FOR v_live IN
            SELECT c.oid AS idx_oid, c.relname AS idx_name, pg_get_indexdef(c.oid) AS idx_def,
                   COALESCE(array_to_string(c.reloptions, ','), '') AS idx_opts,
                   i.indisunique AS idx_unique, (i.indisvalid AND i.indisready) AS idx_ok
            FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
            WHERE i.indrelid = v_old_oid AND NOT i.indisprimary
            ORDER BY c.relname
        LOOP
            IF v_live.idx_unique THEN
                RAISE EXCEPTION 'fact_records partition cutover refused: live index % is unique; a leaf-local rebuild cannot preserve it', v_live.idx_name;
            END IF;
            IF NOT v_live.idx_ok THEN
                CONTINUE;
            END IF;
            v_rest := regexp_replace(v_live.idx_def, '^\s*CREATE\s+INDEX\s+\S+\s+ON\s+\S+\s+', '', 'i');
            IF v_rest = v_live.idx_def THEN
                RAISE EXCEPTION 'fact_records partition cutover refused: live index % has an unparseable definition', v_live.idx_name;
            END IF;
            v_head := v_rest;
            v_where := '';
            v_len := length(v_rest);
            v_depth := 0;
            v_inquote := FALSE;
            v_i := 1;
            WHILE v_i <= v_len LOOP
                v_c := substring(v_rest FROM v_i FOR 1);
                IF v_inquote THEN
                    IF v_c = '''' THEN
                        IF substring(v_rest FROM v_i + 1 FOR 1) = '''' THEN
                            v_i := v_i + 1;
                        ELSE
                            v_inquote := FALSE;
                        END IF;
                    END IF;
                ELSIF v_c = '''' THEN
                    v_inquote := TRUE;
                ELSIF v_c = '(' THEN
                    v_depth := v_depth + 1;
                ELSIF v_c = ')' THEN
                    IF v_depth > 0 THEN
                        v_depth := v_depth - 1;
                    END IF;
                ELSIF v_depth = 0 AND upper(substring(v_rest FROM v_i FOR 5)) = 'WHERE' THEN
                    IF v_i = 1 THEN v_prev := ' '; ELSE v_prev := substring(v_rest FROM v_i - 1 FOR 1); END IF;
                    IF v_i + 5 > v_len THEN v_after := ' '; ELSE v_after := substring(v_rest FROM v_i + 5 FOR 1); END IF;
                    IF (v_prev NOT SIMILAR TO '[A-Za-z0-9_$]') AND (v_after NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                        v_head := substring(v_rest FROM 1 FOR v_i - 1);
                        v_where := substring(v_rest FROM v_i + 5);
                        EXIT;
                    END IF;
                END IF;
                v_i := v_i + 1;
            END LOOP;
            IF v_where ~* '\yfact_kind\s*(<>|!=)' OR v_where ~* '\yfact_kind\s+NOT\s+IN\y' THEN
                RAISE EXCEPTION 'fact_records partition cutover refused: live index % uses an unsupported fact_kind negation', v_live.idx_name;
            END IF;
            v_lits := '{}';
            FOR v_match IN SELECT m FROM regexp_matches(v_where, '\yfact_kind\s*=\s*''(([^'']|'''')+)''', 'gi') AS m LOOP
                v_lits := v_lits || v_match[1];
            END LOOP;
            FOR v_match IN SELECT m FROM regexp_matches(v_where, '\yfact_kind\s*=\s*ANY\s*\(\s*ARRAY\s*\[([^\]]*)\]', 'gi') AS m LOOP
                FOR v_row IN SELECT m2[1] AS lit FROM regexp_matches(v_match[1], '''(([^'']|'''')+)''', 'g') AS m2 LOOP
                    v_lits := v_lits || v_row.lit;
                END LOOP;
            END LOOP;
            FOR v_match IN SELECT m FROM regexp_matches(v_where, '\yfact_kind\s+IN\s*\(([^()]*)\)', 'gi') AS m LOOP
                FOR v_row IN SELECT m2[1] AS lit FROM regexp_matches(v_match[1], '''(([^'']|'''')+)''', 'g') AS m2 LOOP
                    v_lits := v_lits || v_row.lit;
                END LOOP;
            END LOOP;
            v_len := length(v_where);
            v_inquote := FALSE;
            v_inspan := FALSE;
            v_spanstart := 1;
            v_i := 1;
            WHILE v_i <= v_len LOOP
                v_c := substring(v_where FROM v_i FOR 1);
                IF v_inquote THEN
                    IF v_c = '''' THEN
                        IF substring(v_where FROM v_i + 1 FOR 1) = '''' THEN
                            v_i := v_i + 1;
                        ELSE
                            v_inquote := FALSE;
                        END IF;
                    END IF;
                ELSIF v_c = '''' THEN
                    v_inquote := TRUE;
                ELSIF v_i = 1 OR substring(v_where FROM v_i - 1 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]' THEN
                    IF upper(substring(v_where FROM v_i FOR 4)) = 'CASE' AND (v_i + 4 > v_len OR substring(v_where FROM v_i + 4 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                        v_j := v_i + 4;
                        WHILE v_j <= v_len AND substring(v_where FROM v_j FOR 1) IN (' ', chr(9), chr(10), chr(13), chr(11), chr(12)) LOOP
                            v_j := v_j + 1;
                        END LOOP;
                        IF upper(substring(v_where FROM v_j FOR 9)) = 'FACT_KIND' AND (v_j + 9 > v_len OR substring(v_where FROM v_j + 9 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                            v_inspan := TRUE;
                            v_spanstart := v_j + 9;
                        END IF;
                    ELSIF v_inspan AND upper(substring(v_where FROM v_i FOR 3)) = 'END' AND (v_i + 3 > v_len OR substring(v_where FROM v_i + 3 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                        v_inspan := FALSE;
                        FOR v_match IN SELECT m FROM regexp_matches(substring(v_where FROM v_spanstart FOR v_i - v_spanstart), '\yWHEN\s+''(([^'']|'''')+)''', 'gi') AS m LOOP
                            v_lits := v_lits || v_match[1];
                        END LOOP;
                    END IF;
                END IF;
                v_i := v_i + 1;
            END LOOP;
            v_parent_attached := FALSE;
            IF v_where ~* '\yfact_kind\s*(NOT\s+LIKE|!~~)\s*''reducer\\_%''' THEN
                IF coalesce(array_length(v_lits, 1), 0) > 0 THEN
                    RAISE EXCEPTION 'fact_records partition cutover refused: live index % mixes NOT LIKE reducer with positive fact_kind literals', v_live.idx_name;
                END IF;
                v_families := ARRAY['code', 'documentation', 'cloud_infra', 'identity_secrets', 'kubernetes_runtime', 'supply_chain', 'operations'];
            ELSIF coalesce(array_length(v_lits, 1), 0) = 0 THEN
                IF v_live.idx_name IN ('fact_records_scope_generation_idx', 'fact_records_collector_status_active_idx', 'fact_records_scope_generation_keyset_idx') THEN
                    v_parent_attached := TRUE;
                ELSE
                    RAISE EXCEPTION 'fact_records partition cutover refused: live index % carries no fact_kind predicate and is not a known global', v_live.idx_name;
                END IF;
            ELSE
                v_families := '{}';
                FOR v_i IN 1 .. array_length(v_lits, 1) LOOP
                    v_unescaped := replace(v_lits[v_i], '''''', '''');
                    BEGIN
                        SELECT fact_domain_family(v_unescaped) INTO v_fam;
                    EXCEPTION WHEN OTHERS THEN
                        RAISE EXCEPTION 'fact_records partition cutover refused: live index % names unmapped fact_kind %', v_live.idx_name, v_lits[v_i];
                    END;
                    IF v_families = '{}' OR NOT (v_fam = ANY (v_families)) THEN
                        v_families := v_families || v_fam;
                    END IF;
                END LOOP;
                IF coalesce(array_length(v_families, 1), 0) = 8 THEN
                    v_parent_attached := TRUE;
                ELSE
                    v_tmp := '{}';
                    FOR v_j IN 1 .. 8 LOOP
                        IF v_ordered[v_j] = ANY (v_families) THEN
                            v_tmp := v_tmp || v_ordered[v_j];
                        END IF;
                    END LOOP;
                    v_families := v_tmp;
                END IF;
            END IF;
            IF v_parent_attached THEN
                v_base := v_live.idx_name;
                IF v_isolated THEN
                    v_base := 'sh_' || v_base;
                END IF;
                WHILE octet_length(v_base) > 63 LOOP
                    v_base := substring(v_base FROM 1 FOR char_length(v_base) - 1);
                END LOOP;
                -- v_canon is the exact name public carries for this build (no
                -- sh_ prefix, same 63-byte cap); the isolated post-swap
                -- rename maps v_base back to it byte for byte.
                v_canon := v_live.idx_name;
                WHILE octet_length(v_canon) > 63 LOOP
                    v_canon := substring(v_canon FROM 1 FOR char_length(v_canon) - 1);
                END LOOP;
                v_idx_shadow := v_idx_shadow || v_base;
                v_idx_canon := v_idx_canon || v_canon;
                PERFORM 1 FROM pg_index WHERE indexrelid = to_regclass(quote_ident(v_shadow_schema) || '.' || quote_ident(v_base)) AND indrelid = v_shadow_oid AND indisvalid AND indisready;
                IF NOT FOUND THEN
                    RAISE EXCEPTION 'fact_records partition cutover refused: planned parent index % for live index % is absent or invalid on the shadow', v_base, v_live.idx_name;
                END IF;
            ELSE
                FOR v_j IN 1 .. coalesce(array_length(v_families, 1), 0) LOOP
                    v_fam := v_families[v_j];
                    IF coalesce(array_length(v_families, 1), 0) > 1 THEN
                        v_base := v_live.idx_name || '_' || v_fam;
                    ELSE
                        v_base := v_live.idx_name;
                    END IF;
                    IF v_isolated THEN
                        v_base := 'sh_' || v_base;
                    END IF;
                    WHILE octet_length(v_base) > 63 LOOP
                        v_base := substring(v_base FROM 1 FOR char_length(v_base) - 1);
                    END LOOP;
                    v_target := v_leaf_prefix || v_fam;
                    IF coalesce(array_length(v_families, 1), 0) > 1 THEN
                        v_canon := v_live.idx_name || '_' || v_fam;
                    ELSE
                        v_canon := v_live.idx_name;
                    END IF;
                    WHILE octet_length(v_canon) > 63 LOOP
                        v_canon := substring(v_canon FROM 1 FOR char_length(v_canon) - 1);
                    END LOOP;
                    v_idx_shadow := v_idx_shadow || v_base;
                    v_idx_canon := v_idx_canon || v_canon;
                    PERFORM 1 FROM pg_index WHERE indexrelid = to_regclass(quote_ident(v_shadow_schema) || '.' || quote_ident(v_base)) AND indrelid = to_regclass(quote_ident(v_shadow_schema) || '.' || quote_ident(v_target)) AND indisvalid AND indisready;
                    IF NOT FOUND THEN
                        RAISE EXCEPTION 'fact_records partition cutover refused: planned leaf index % for live index % is absent or invalid on %', v_base, v_live.idx_name, v_target;
                    END IF;
                END LOOP;
            END IF;
        END LOOP;
        -- A.2 Take the cutover lock, then re-probe the delta log: a row
        -- that landed between the pre-check and the grant aborts here.
        LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE;
        IF EXISTS (SELECT 1 FROM fact_records_partition_delta LIMIT 1) THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: fact_records_partition_delta gained a row after the cutover lock; retry once the backfill drains it';
        END IF;
    ELSE
        -- B.1 Lock, then re-probe emptiness under the grant: a row that
        -- raced in aborts here and the retry takes the populated path.
        LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE;
        IF EXISTS (SELECT 1 FROM fact_records LIMIT 1) THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: live fact_records gained a row after the pre-lock probe; retry takes the populated path';
        END IF;
        -- B.3 Clone every valid non-PK live secondary index onto the shadow
        -- from pg_index plus pg_get_indexdef, routed exactly like
        -- partitionbackfill (line-parallel with the verify loop above).
        -- Index names stay expressions throughout: no literal index name
        -- ever sits beside index-build text, so the index-replay guards
        -- cannot mistake dynamic cloning for a static rebuild.
        v_seen := '{}';
        FOR v_live IN
            SELECT c.oid AS idx_oid, c.relname AS idx_name, pg_get_indexdef(c.oid) AS idx_def,
                   COALESCE(array_to_string(c.reloptions, ','), '') AS idx_opts,
                   i.indisunique AS idx_unique, (i.indisvalid AND i.indisready) AS idx_ok
            FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
            WHERE i.indrelid = v_old_oid AND NOT i.indisprimary
            ORDER BY c.relname
        LOOP
            IF v_live.idx_unique THEN
                RAISE EXCEPTION 'fact_records partition cutover refused: live index % is unique; a leaf-local rebuild cannot preserve it', v_live.idx_name;
            END IF;
            IF NOT v_live.idx_ok THEN
                CONTINUE;
            END IF;
            v_rest := regexp_replace(v_live.idx_def, '^\s*CREATE\s+INDEX\s+\S+\s+ON\s+\S+\s+', '', 'i');
            IF v_rest = v_live.idx_def THEN
                RAISE EXCEPTION 'fact_records partition cutover refused: live index % has an unparseable definition', v_live.idx_name;
            END IF;
            v_head := v_rest;
            v_where := '';
            v_len := length(v_rest);
            v_depth := 0;
            v_inquote := FALSE;
            v_i := 1;
            WHILE v_i <= v_len LOOP
                v_c := substring(v_rest FROM v_i FOR 1);
                IF v_inquote THEN
                    IF v_c = '''' THEN
                        IF substring(v_rest FROM v_i + 1 FOR 1) = '''' THEN
                            v_i := v_i + 1;
                        ELSE
                            v_inquote := FALSE;
                        END IF;
                    END IF;
                ELSIF v_c = '''' THEN
                    v_inquote := TRUE;
                ELSIF v_c = '(' THEN
                    v_depth := v_depth + 1;
                ELSIF v_c = ')' THEN
                    IF v_depth > 0 THEN
                        v_depth := v_depth - 1;
                    END IF;
                ELSIF v_depth = 0 AND upper(substring(v_rest FROM v_i FOR 5)) = 'WHERE' THEN
                    IF v_i = 1 THEN v_prev := ' '; ELSE v_prev := substring(v_rest FROM v_i - 1 FOR 1); END IF;
                    IF v_i + 5 > v_len THEN v_after := ' '; ELSE v_after := substring(v_rest FROM v_i + 5 FOR 1); END IF;
                    IF (v_prev NOT SIMILAR TO '[A-Za-z0-9_$]') AND (v_after NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                        v_head := substring(v_rest FROM 1 FOR v_i - 1);
                        v_where := substring(v_rest FROM v_i + 5);
                        EXIT;
                    END IF;
                END IF;
                v_i := v_i + 1;
            END LOOP;
            IF v_where ~* '\yfact_kind\s*(<>|!=)' OR v_where ~* '\yfact_kind\s+NOT\s+IN\y' THEN
                RAISE EXCEPTION 'fact_records partition cutover refused: live index % uses an unsupported fact_kind negation', v_live.idx_name;
            END IF;
            v_lits := '{}';
            FOR v_match IN SELECT m FROM regexp_matches(v_where, '\yfact_kind\s*=\s*''(([^'']|'''')+)''', 'gi') AS m LOOP
                v_lits := v_lits || v_match[1];
            END LOOP;
            FOR v_match IN SELECT m FROM regexp_matches(v_where, '\yfact_kind\s*=\s*ANY\s*\(\s*ARRAY\s*\[([^\]]*)\]', 'gi') AS m LOOP
                FOR v_row IN SELECT m2[1] AS lit FROM regexp_matches(v_match[1], '''(([^'']|'''')+)''', 'g') AS m2 LOOP
                    v_lits := v_lits || v_row.lit;
                END LOOP;
            END LOOP;
            FOR v_match IN SELECT m FROM regexp_matches(v_where, '\yfact_kind\s+IN\s*\(([^()]*)\)', 'gi') AS m LOOP
                FOR v_row IN SELECT m2[1] AS lit FROM regexp_matches(v_match[1], '''(([^'']|'''')+)''', 'g') AS m2 LOOP
                    v_lits := v_lits || v_row.lit;
                END LOOP;
            END LOOP;
            v_len := length(v_where);
            v_inquote := FALSE;
            v_inspan := FALSE;
            v_spanstart := 1;
            v_i := 1;
            WHILE v_i <= v_len LOOP
                v_c := substring(v_where FROM v_i FOR 1);
                IF v_inquote THEN
                    IF v_c = '''' THEN
                        IF substring(v_where FROM v_i + 1 FOR 1) = '''' THEN
                            v_i := v_i + 1;
                        ELSE
                            v_inquote := FALSE;
                        END IF;
                    END IF;
                ELSIF v_c = '''' THEN
                    v_inquote := TRUE;
                ELSIF v_i = 1 OR substring(v_where FROM v_i - 1 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]' THEN
                    IF upper(substring(v_where FROM v_i FOR 4)) = 'CASE' AND (v_i + 4 > v_len OR substring(v_where FROM v_i + 4 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                        v_j := v_i + 4;
                        WHILE v_j <= v_len AND substring(v_where FROM v_j FOR 1) IN (' ', chr(9), chr(10), chr(13), chr(11), chr(12)) LOOP
                            v_j := v_j + 1;
                        END LOOP;
                        IF upper(substring(v_where FROM v_j FOR 9)) = 'FACT_KIND' AND (v_j + 9 > v_len OR substring(v_where FROM v_j + 9 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                            v_inspan := TRUE;
                            v_spanstart := v_j + 9;
                        END IF;
                    ELSIF v_inspan AND upper(substring(v_where FROM v_i FOR 3)) = 'END' AND (v_i + 3 > v_len OR substring(v_where FROM v_i + 3 FOR 1) NOT SIMILAR TO '[A-Za-z0-9_$]') THEN
                        v_inspan := FALSE;
                        FOR v_match IN SELECT m FROM regexp_matches(substring(v_where FROM v_spanstart FOR v_i - v_spanstart), '\yWHEN\s+''(([^'']|'''')+)''', 'gi') AS m LOOP
                            v_lits := v_lits || v_match[1];
                        END LOOP;
                    END IF;
                END IF;
                v_i := v_i + 1;
            END LOOP;
            v_parent_attached := FALSE;
            IF v_where ~* '\yfact_kind\s*(NOT\s+LIKE|!~~)\s*''reducer\\_%''' THEN
                IF coalesce(array_length(v_lits, 1), 0) > 0 THEN
                    RAISE EXCEPTION 'fact_records partition cutover refused: live index % mixes NOT LIKE reducer with positive fact_kind literals', v_live.idx_name;
                END IF;
                v_families := ARRAY['code', 'documentation', 'cloud_infra', 'identity_secrets', 'kubernetes_runtime', 'supply_chain', 'operations'];
            ELSIF coalesce(array_length(v_lits, 1), 0) = 0 THEN
                IF v_live.idx_name IN ('fact_records_scope_generation_idx', 'fact_records_collector_status_active_idx', 'fact_records_scope_generation_keyset_idx') THEN
                    v_parent_attached := TRUE;
                ELSE
                    RAISE EXCEPTION 'fact_records partition cutover refused: live index % carries no fact_kind predicate and is not a known global', v_live.idx_name;
                END IF;
            ELSE
                v_families := '{}';
                FOR v_i IN 1 .. array_length(v_lits, 1) LOOP
                    v_unescaped := replace(v_lits[v_i], '''''', '''');
                    BEGIN
                        SELECT fact_domain_family(v_unescaped) INTO v_fam;
                    EXCEPTION WHEN OTHERS THEN
                        RAISE EXCEPTION 'fact_records partition cutover refused: live index % names unmapped fact_kind %', v_live.idx_name, v_lits[v_i];
                    END;
                    IF v_families = '{}' OR NOT (v_fam = ANY (v_families)) THEN
                        v_families := v_families || v_fam;
                    END IF;
                END LOOP;
                IF coalesce(array_length(v_families, 1), 0) = 8 THEN
                    v_parent_attached := TRUE;
                ELSE
                    v_tmp := '{}';
                    FOR v_j IN 1 .. 8 LOOP
                        IF v_ordered[v_j] = ANY (v_families) THEN
                            v_tmp := v_tmp || v_ordered[v_j];
                        END IF;
                    END LOOP;
                    v_families := v_tmp;
                END IF;
            END IF;
            -- Strip the top-level WITH (...) storage clause (like Go's
            -- stripPartitionIndexWith): pg_get_indexdef emits TABLESPACE
            -- after WITH, so extract any trailing TABLESPACE clause and
            -- reattach it AFTER v_with (PostgreSQL rejects TABLESPACE
            -- before WITH with 42601). Uses PG word boundary \y (not \b,
            -- which is ASCII backspace in POSIX regexes).
            v_head_nowith := regexp_replace(v_head, '\s+WITH\s*\([^()]*\)(?=\s*(TABLESPACE\y|$))', '', 'i');
            v_match := regexp_match(v_head_nowith, '(\s+TABLESPACE\s+(?:"[^"]+"|[^\s]+))\s*$', 'i');
            IF v_match IS NOT NULL THEN
                v_tablespace := v_match[1];
                v_head_nowith := regexp_replace(v_head_nowith, '\s+TABLESPACE\s+(?:"[^"]+"|[^\s]+)\s*$', '', 'i');
            ELSE
                v_tablespace := '';
            END IF;
            IF v_live.idx_opts <> '' THEN
                v_with := ' WITH (' || v_live.idx_opts || ')';
            ELSE
                v_with := '';
            END IF;
            IF v_where <> '' THEN
                v_wheresql := ' WHERE ' || v_where;
            ELSE
                v_wheresql := '';
            END IF;
            IF v_parent_attached THEN
                v_base := v_live.idx_name;
                IF v_isolated THEN
                    v_base := 'sh_' || v_base;
                END IF;
                WHILE octet_length(v_base) > 63 LOOP
                    v_base := substring(v_base FROM 1 FOR char_length(v_base) - 1);
                END LOOP;
                IF v_base = ANY (v_seen) THEN
                    RAISE EXCEPTION 'fact_records partition cutover refused: planned shadow index name % collides (live index %)', v_base, v_live.idx_name;
                END IF;
                v_seen := v_seen || v_base;
                v_canon := v_live.idx_name;
                WHILE octet_length(v_canon) > 63 LOOP
                    v_canon := substring(v_canon FROM 1 FOR char_length(v_canon) - 1);
                END LOOP;
                v_idx_shadow := v_idx_shadow || v_base;
                v_idx_canon := v_idx_canon || v_canon;
                v_ddl := 'CREATE INDEX ' || 'IF NOT EXISTS ' || quote_ident(v_base) || ' ON ' || quote_ident(v_shadow_schema) || '.' || quote_ident(v_shadow_parent) || ' ' || v_head_nowith || v_with || v_tablespace || v_wheresql;
                EXECUTE v_ddl;
            ELSE
                FOR v_j IN 1 .. coalesce(array_length(v_families, 1), 0) LOOP
                    v_fam := v_families[v_j];
                    IF coalesce(array_length(v_families, 1), 0) > 1 THEN
                        v_base := v_live.idx_name || '_' || v_fam;
                    ELSE
                        v_base := v_live.idx_name;
                    END IF;
                    IF v_isolated THEN
                        v_base := 'sh_' || v_base;
                    END IF;
                    WHILE octet_length(v_base) > 63 LOOP
                        v_base := substring(v_base FROM 1 FOR char_length(v_base) - 1);
                    END LOOP;
                    v_target := v_leaf_prefix || v_fam;
                    IF v_base = ANY (v_seen) THEN
                        RAISE EXCEPTION 'fact_records partition cutover refused: planned shadow index name % collides (live index %)', v_base, v_live.idx_name;
                    END IF;
                    v_seen := v_seen || v_base;
                    IF coalesce(array_length(v_families, 1), 0) > 1 THEN
                        v_canon := v_live.idx_name || '_' || v_fam;
                    ELSE
                        v_canon := v_live.idx_name;
                    END IF;
                    WHILE octet_length(v_canon) > 63 LOOP
                        v_canon := substring(v_canon FROM 1 FOR char_length(v_canon) - 1);
                    END LOOP;
                    v_idx_shadow := v_idx_shadow || v_base;
                    v_idx_canon := v_idx_canon || v_canon;
                    v_ddl := 'CREATE INDEX ' || 'IF NOT EXISTS ' || quote_ident(v_base) || ' ON ' || quote_ident(v_shadow_schema) || '.' || quote_ident(v_target) || ' ' || v_head_nowith || v_with || v_tablespace || v_wheresql;
                    EXECUTE v_ddl;
                END LOOP;
            END IF;
        END LOOP;
        -- B.4 Attach both outbound foreign keys validated (instant on the
        -- empty shadow). Static text per branch: EXECUTE text naming the
        -- referential action would trip the lock-shape gate. Each ADD is
        -- guarded: when partitionbackfill already ran on this empty
        -- database it added both keys NOT VALID, so a bare ADD would die
        -- with 42710; VALIDATE CONSTRAINT then finishes the job instead.
        IF v_live_schema = 'public' THEN
            IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_scope_id_fkey') THEN
                ALTER TABLE eshu_partition_stage.fact_records ADD CONSTRAINT fact_records_scope_id_fkey FOREIGN KEY (scope_id) REFERENCES ingestion_scopes (scope_id) ON DELETE CASCADE;
            ELSIF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_scope_id_fkey' AND convalidated) THEN
                ALTER TABLE eshu_partition_stage.fact_records VALIDATE CONSTRAINT fact_records_scope_id_fkey;
            END IF;
            IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_generation_id_fkey') THEN
                ALTER TABLE eshu_partition_stage.fact_records ADD CONSTRAINT fact_records_generation_id_fkey FOREIGN KEY (generation_id) REFERENCES scope_generations (generation_id) ON DELETE CASCADE;
            ELSIF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_generation_id_fkey' AND convalidated) THEN
                ALTER TABLE eshu_partition_stage.fact_records VALIDATE CONSTRAINT fact_records_generation_id_fkey;
            END IF;
        ELSE
            IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_scope_id_fkey') THEN
                ALTER TABLE fact_records_partition_shadow ADD CONSTRAINT fact_records_scope_id_fkey FOREIGN KEY (scope_id) REFERENCES ingestion_scopes (scope_id) ON DELETE CASCADE;
            ELSIF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_scope_id_fkey' AND convalidated) THEN
                ALTER TABLE fact_records_partition_shadow VALIDATE CONSTRAINT fact_records_scope_id_fkey;
            END IF;
            IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_generation_id_fkey') THEN
                ALTER TABLE fact_records_partition_shadow ADD CONSTRAINT fact_records_generation_id_fkey FOREIGN KEY (generation_id) REFERENCES scope_generations (generation_id) ON DELETE CASCADE;
            ELSIF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = v_shadow_oid AND conname = 'fact_records_generation_id_fkey' AND convalidated) THEN
                ALTER TABLE fact_records_partition_shadow VALIDATE CONSTRAINT fact_records_generation_id_fkey;
            END IF;
        END IF;
    END IF;

    -- 5. Shared atomic swap under the same ACCESS EXCLUSIVE grant.
    -- 5.1 Capture live grants, triggers, statistics, view text, and the
    -- authorizer body BEFORE the swap moves anything. Role names resolve
    -- to raw rolname via pg_roles: regrole::text arrives pre-quoted
    -- (e.g. "eshu-zz-hyphen-role" with quotes), which %I/quote_ident
    -- would quote a second time and crash with 42704. Grantee 0 is
    -- PUBLIC (kept NULL so the replay emits TO PUBLIC). Grants order
    -- grant-option-first so delegated grants replay before the grants
    -- that depend on them.
    v_executor := current_user;
    SELECT c.relowner, r.rolname, (c.relacl IS NOT NULL AND cardinality(c.relacl) = 0)
    INTO v_old_owner_oid, v_old_owner, v_old_relacl_empty
    FROM pg_class c JOIN pg_roles r ON r.oid = c.relowner
    WHERE c.oid = v_old_oid;
    FOR v_row IN
        SELECT (SELECT rolname FROM pg_roles WHERE oid = g.grantor) AS grantor,
               CASE WHEN g.grantee = 0 THEN NULL ELSE (SELECT rolname FROM pg_roles WHERE oid = g.grantee) END AS grantee,
               g.privilege_type AS priv, g.is_grantable AS opt
        FROM aclexplode((SELECT relacl FROM pg_class WHERE oid = v_old_oid)) AS g
        ORDER BY g.is_grantable DESC, 1, 2, 3
    LOOP
        v_grant_grantor := v_grant_grantor || v_row.grantor;
        v_grant_grantee := v_grant_grantee || v_row.grantee;
        v_grant_priv := v_grant_priv || v_row.priv;
        v_grant_opt := v_grant_opt || v_row.opt;
        v_grant_done := v_grant_done || FALSE;
    END LOOP;
    FOR v_row IN
        SELECT a.attname AS col,
               (SELECT rolname FROM pg_roles WHERE oid = g.grantor) AS grantor,
               CASE WHEN g.grantee = 0 THEN NULL ELSE (SELECT rolname FROM pg_roles WHERE oid = g.grantee) END AS grantee,
               g.privilege_type AS priv, g.is_grantable AS opt
        FROM pg_attribute a, aclexplode(a.attacl) AS g
        WHERE a.attrelid = v_old_oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attacl IS NOT NULL
        ORDER BY g.is_grantable DESC, 1, 2, 3, 4
    LOOP
        v_col_grantor := v_col_grantor || v_row.grantor;
        v_col_grantee := v_col_grantee || v_row.grantee;
        v_col_name := v_col_name || v_row.col;
        v_col_priv := v_col_priv || v_row.priv;
        v_col_opt := v_col_opt || v_row.opt;
        v_col_done := v_col_done || FALSE;
    END LOOP;
    FOR v_row IN
        SELECT pg_get_triggerdef(t.oid) AS def
        FROM pg_trigger t
        WHERE t.tgrelid = v_old_oid AND NOT t.tgisinternal AND t.tgname <> 'fact_records_partition_delta_capture_trg'
        ORDER BY t.tgname
    LOOP
        v_trgdefs := v_trgdefs || v_row.def;
    END LOOP;
    FOR v_row IN
        SELECT s.stxname AS n, pg_get_statisticsobjdef(s.oid) AS def
        FROM pg_statistic_ext s
        WHERE s.stxrelid = v_old_oid
        ORDER BY s.stxname
    LOOP
        v_statnames := v_statnames || v_row.n;
        v_statdefs := v_statdefs || v_row.def;
    END LOOP;
    SELECT pg_get_viewdef(c.oid) INTO v_viewdef
    FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.relname = 'container_image_identity_current_supports' AND n.nspname = v_live_schema AND c.relkind = 'v';
    -- The authorizer is database-global: only the public cutover captures
    -- (and later replays) it. An isolated run must never rewrite the
    -- shared function (XX000/42501 when another schema's cutover owns it).
    IF v_live_schema = 'public' THEN
        SELECT pg_get_functiondef(p.oid) INTO v_funcdef
        FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
        WHERE n.nspname = 'eshu_security' AND p.proname = 'authorize_static_impact_public_v1';
    END IF;

    -- 5.2 Drop the delta capture trigger from live; post-cutover writes go
    -- straight to the partitioned table.
    DROP TRIGGER IF EXISTS fact_records_partition_delta_capture_trg ON fact_records;

    -- 5.3 Swap the shadow into the live name.
    IF v_live_schema = 'public' THEN
        CREATE SCHEMA IF NOT EXISTS eshu_partition_cutover_old;
        ALTER TABLE public.fact_records SET SCHEMA eshu_partition_cutover_old;
        ALTER TABLE eshu_partition_stage.fact_records SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_code SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_documentation SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_cloud_infra SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_identity_secrets SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_kubernetes_runtime SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_supply_chain SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_operations SET SCHEMA public;
        ALTER TABLE eshu_partition_stage.fact_records_reducer_derived SET SCHEMA public;
    ELSE
        ALTER TABLE fact_records RENAME TO fact_records_cutover_old;
        FOR v_row IN
            SELECT c.oid AS o, c.relname AS n
            FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
            WHERE i.indrelid = v_old_oid
        LOOP
            v_new := 'old_cutover_' || v_row.o::TEXT || '_' || v_row.n;
            WHILE octet_length(v_new) > 63 LOOP
                v_new := substring(v_new FROM 1 FOR char_length(v_new) - 1);
            END LOOP;
            EXECUTE format('ALTER INDEX %I.%I RENAME TO %I', v_live_schema, v_row.n, v_new);
        END LOOP;
        FOR v_row IN
            SELECT o.oid AS o, o.conname AS n
            FROM pg_constraint o
            WHERE o.conrelid = v_old_oid
        LOOP
            -- Index-backed constraints (the primary key) were already
            -- carried aside by their index rename above; only the rest
            -- still sit under the old name.
            PERFORM 1 FROM pg_constraint WHERE conrelid = v_old_oid AND conname = v_row.n;
            IF NOT FOUND THEN
                CONTINUE;
            END IF;
            v_new := 'old_cutover_' || v_row.o::TEXT || '_' || v_row.n;
            WHILE octet_length(v_new) > 63 LOOP
                v_new := substring(v_new FROM 1 FOR char_length(v_new) - 1);
            END LOOP;
            EXECUTE format('ALTER TABLE %I.%I RENAME CONSTRAINT %I TO %I', v_live_schema, 'fact_records_cutover_old', v_row.n, v_new);
        END LOOP;
        ALTER TABLE fact_records_partition_shadow RENAME TO fact_records;
        ALTER TABLE fact_records_partition_shadow_code RENAME TO fact_records_code;
        ALTER TABLE fact_records_partition_shadow_documentation RENAME TO fact_records_documentation;
        ALTER TABLE fact_records_partition_shadow_cloud_infra RENAME TO fact_records_cloud_infra;
        ALTER TABLE fact_records_partition_shadow_identity_secrets RENAME TO fact_records_identity_secrets;
        ALTER TABLE fact_records_partition_shadow_kubernetes_runtime RENAME TO fact_records_kubernetes_runtime;
        ALTER TABLE fact_records_partition_shadow_supply_chain RENAME TO fact_records_supply_chain;
        ALTER TABLE fact_records_partition_shadow_operations RENAME TO fact_records_operations;
        ALTER TABLE fact_records_partition_shadow_reducer_derived RENAME TO fact_records_reducer_derived;
        -- Strip the isolated sh_ prefix and the shadow leaf prefix so every
        -- index and constraint name matches the public branch exactly.
        -- Indexes and constraints live in separate namespaces, so the
        -- target-collision guard tracks each kind on its own (the primary
        -- key legitimately lands as fact_records_pkey in both).
        v_seen := '{}';
        v_tmp := '{}';
        FOR v_row IN
            SELECT u.k AS k, u.tbl AS tbl, u.n AS n
            FROM (
                SELECT 'i' AS k, t.relname AS tbl, c.relname AS n
                FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid JOIN pg_class t ON t.oid = i.indrelid
                WHERE t.relnamespace = v_live_ns_oid
                  AND t.relname IN ('fact_records', 'fact_records_code', 'fact_records_documentation', 'fact_records_cloud_infra', 'fact_records_identity_secrets', 'fact_records_kubernetes_runtime', 'fact_records_supply_chain', 'fact_records_operations', 'fact_records_reducer_derived')
                  AND c.relnamespace = v_live_ns_oid
                  AND (substring(c.relname FROM 1 FOR 3) = 'sh_' OR substring(c.relname FROM 1 FOR 30) = 'fact_records_partition_shadow_')
                UNION ALL
                SELECT 'c' AS k, t.relname AS tbl, o.conname AS n
                FROM pg_constraint o JOIN pg_class t ON t.oid = o.conrelid
                WHERE t.relnamespace = v_live_ns_oid
                  AND t.relname IN ('fact_records', 'fact_records_code', 'fact_records_documentation', 'fact_records_cloud_infra', 'fact_records_identity_secrets', 'fact_records_kubernetes_runtime', 'fact_records_supply_chain', 'fact_records_operations', 'fact_records_reducer_derived')
                  AND substring(o.conname FROM 1 FOR 30) = 'fact_records_partition_shadow_'
            ) AS u
            ORDER BY CASE WHEN u.k = 'i' THEN 0 ELSE 1 END, u.tbl, u.n
        LOOP
            IF substring(v_row.n FROM 1 FOR 3) = 'sh_' THEN
                -- Planned builds rename to their exact canonical 63-byte
                -- name from the pre-swap mapping: naive prefix-stripping
                -- would keep the 1-3 tail bytes the sh_ prefix truncated
                -- off 61-63 byte names. An sh_ index the mapping does not
                -- know (live dropped it after the backfill built it) falls
                -- back to the plain strip.
                v_new := NULL;
                FOR v_k IN 1 .. coalesce(array_length(v_idx_shadow, 1), 0) LOOP
                    IF v_idx_shadow[v_k] = v_row.n THEN
                        v_new := v_idx_canon[v_k];
                        EXIT;
                    END IF;
                END LOOP;
                IF v_new IS NULL THEN
                    v_new := substring(v_row.n FROM 4);
                END IF;
            ELSE
                v_new := 'fact_records_' || substring(v_row.n FROM 31);
            END IF;
            IF v_row.k = 'i' THEN
                IF v_new = ANY (v_seen) THEN
                    RAISE EXCEPTION 'fact_records partition cutover refused: shadow index rename target % collides', v_new;
                END IF;
                v_seen := v_seen || v_new;
                EXECUTE format('ALTER INDEX %I.%I RENAME TO %I', v_live_schema, v_row.n, v_new);
            ELSE
                -- Index-backed constraints (each primary key) were already
                -- carried along by their index rename; verify the expected
                -- name landed instead of renaming twice.
                PERFORM 1 FROM pg_constraint o JOIN pg_class t ON t.oid = o.conrelid WHERE t.relnamespace = v_live_ns_oid AND t.relname = v_row.tbl AND o.conname = v_row.n;
                IF NOT FOUND THEN
                    PERFORM 1 FROM pg_constraint o JOIN pg_class t ON t.oid = o.conrelid WHERE t.relnamespace = v_live_ns_oid AND t.relname = v_row.tbl AND o.conname = v_new;
                    IF NOT FOUND THEN
                        RAISE EXCEPTION 'fact_records partition cutover refused: shadow constraint % on % neither kept its name nor landed on %', v_row.n, v_row.tbl, v_new;
                    END IF;
                ELSE
                    IF v_new = ANY (v_tmp) THEN
                        RAISE EXCEPTION 'fact_records partition cutover refused: shadow constraint rename target % collides', v_new;
                    END IF;
                    v_tmp := v_tmp || v_new;
                    EXECUTE format('ALTER TABLE %I.%I RENAME CONSTRAINT %I TO %I', v_live_schema, v_row.tbl, v_row.n, v_new);
                END IF;
            END IF;
        END LOOP;
    END IF;

    -- 5.3b Align the swapped parent plus all 8 leaves to the pre-swap
    -- owner before replaying grants, checking each table's relowner
    -- individually so an already-aligned table skips a redundant
    -- OWNER TO while any drifted leaf still aligns.
    v_new_oid := to_regclass(quote_ident(v_live_schema) || '.fact_records');
    IF (SELECT relowner FROM pg_class WHERE oid = v_new_oid) <> v_old_owner_oid THEN
        EXECUTE format('ALTER TABLE %I.%I OWNER TO %I', v_live_schema, 'fact_records', v_old_owner);
    END IF;
    FOREACH v_fam IN ARRAY v_ordered LOOP
        IF (SELECT relowner FROM pg_class WHERE oid = to_regclass(quote_ident(v_live_schema) || '.' || quote_ident('fact_records_' || v_fam))) <> v_old_owner_oid THEN
            EXECUTE format('ALTER TABLE %I.%I OWNER TO %I', v_live_schema, 'fact_records_' || v_fam, v_old_owner);
        END IF;
    END LOOP;

    -- 5.4 Replay table and column grants onto the new parent (PostgreSQL
    -- enforces parent grants across leaves). Each grant runs as its
    -- recorded grantor, and v_cur_role tracks the live SET LOCAL ROLE
    -- across BOTH loops (switching whenever the grantor differs from the
    -- current role, not from the executor), restored to the executor at
    -- the end. Replays run in passes: when a grantor already holds some
    -- other privilege on the table, PostgreSQL emits WARNING: no
    -- privileges were granted (returning without error instead of 42501)
    -- if the grantor lacks the needed GRANT OPTION yet. Each attempt
    -- therefore verifies the exact entry landed in aclexplode before
    -- marking it done; otherwise it retries on the next pass, and a
    -- pass with zero progress fails closed.
    v_cur_role := v_executor;
    IF v_old_relacl_empty THEN
        IF v_old_owner <> v_cur_role THEN
            BEGIN
                EXECUTE format('SET LOCAL ROLE %I', v_old_owner);
            EXCEPTION WHEN insufficient_privilege THEN
                RAISE EXCEPTION 'fact_records partition cutover refused: executor % cannot assume owner role % to replay empty ACL', v_executor, v_old_owner;
            END;
            v_cur_role := v_old_owner;
        END IF;
        EXECUTE format('REVOKE ALL ON TABLE %I.%I FROM %I, PUBLIC', v_live_schema, 'fact_records', v_old_owner);
    END IF;
    v_pending := coalesce(array_length(v_grant_grantor, 1), 0);
    WHILE v_pending > 0 LOOP
        v_progress := FALSE;
        FOR v_i IN 1 .. array_length(v_grant_grantor, 1) LOOP
            IF v_grant_done[v_i] THEN
                CONTINUE;
            END IF;
            IF v_grant_grantor[v_i] <> v_cur_role THEN
                BEGIN
                    EXECUTE format('SET LOCAL ROLE %I', v_grant_grantor[v_i]);
                EXCEPTION WHEN insufficient_privilege THEN
                    RAISE EXCEPTION 'fact_records partition cutover refused: executor % cannot assume grantor role % (grant it membership before the cutover)', v_executor, v_grant_grantor[v_i];
                END;
                v_cur_role := v_grant_grantor[v_i];
            END IF;
            IF v_grant_grantee[v_i] IS NULL THEN
                v_ddl := 'GRANT ' || v_grant_priv[v_i] || ' ON ' || quote_ident(v_live_schema) || '.' || quote_ident('fact_records') || ' TO PUBLIC';
            ELSE
                v_ddl := 'GRANT ' || v_grant_priv[v_i] || ' ON ' || quote_ident(v_live_schema) || '.' || quote_ident('fact_records') || ' TO ' || quote_ident(v_grant_grantee[v_i]);
            END IF;
            IF v_grant_opt[v_i] THEN
                v_ddl := v_ddl || ' WITH GRANT OPTION';
            END IF;
            BEGIN
                EXECUTE v_ddl;
            EXCEPTION WHEN insufficient_privilege OR invalid_grant_operation THEN
                -- The grantor's inbound privilege/grant-option chain has
                -- not replayed yet (42501 or 0LP01); retry next pass.
                CONTINUE;
            END;
            SELECT EXISTS (
                SELECT 1
                FROM aclexplode((SELECT relacl FROM pg_class WHERE oid = v_new_oid)) AS g
                WHERE (SELECT rolname FROM pg_roles WHERE oid = g.grantor) = v_grant_grantor[v_i]
                  AND ((v_grant_grantee[v_i] IS NULL AND g.grantee = 0)
                       OR (v_grant_grantee[v_i] IS NOT NULL AND (SELECT rolname FROM pg_roles WHERE oid = g.grantee) = v_grant_grantee[v_i]))
                  AND g.privilege_type = v_grant_priv[v_i]
                  AND g.is_grantable = v_grant_opt[v_i]
            ) INTO v_applied;
            IF NOT v_applied THEN
                -- PostgreSQL emitted WARNING (no privileges granted)
                -- because this grantor already holds another privilege
                -- but not yet the required GRANT OPTION; retry next pass.
                CONTINUE;
            END IF;
            v_grant_done[v_i] := TRUE;
            v_progress := TRUE;
            v_pending := v_pending - 1;
        END LOOP;
        IF NOT v_progress THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: table-grant replay stalled with % grant(s) still pending; a grantor lacks its inbound privilege on the new table', v_pending;
        END IF;
    END LOOP;
    v_pending := coalesce(array_length(v_col_grantor, 1), 0);
    WHILE v_pending > 0 LOOP
        v_progress := FALSE;
        FOR v_i IN 1 .. array_length(v_col_grantor, 1) LOOP
            IF v_col_done[v_i] THEN
                CONTINUE;
            END IF;
            IF v_col_grantor[v_i] <> v_cur_role THEN
                BEGIN
                    EXECUTE format('SET LOCAL ROLE %I', v_col_grantor[v_i]);
                EXCEPTION WHEN insufficient_privilege THEN
                    RAISE EXCEPTION 'fact_records partition cutover refused: executor % cannot assume grantor role % (grant it membership before the cutover)', v_executor, v_col_grantor[v_i];
                END;
                v_cur_role := v_col_grantor[v_i];
            END IF;
            IF v_col_grantee[v_i] IS NULL THEN
                v_ddl := 'GRANT ' || v_col_priv[v_i] || ' (' || quote_ident(v_col_name[v_i]) || ') ON ' || quote_ident(v_live_schema) || '.' || quote_ident('fact_records') || ' TO PUBLIC';
            ELSE
                v_ddl := 'GRANT ' || v_col_priv[v_i] || ' (' || quote_ident(v_col_name[v_i]) || ') ON ' || quote_ident(v_live_schema) || '.' || quote_ident('fact_records') || ' TO ' || quote_ident(v_col_grantee[v_i]);
            END IF;
            IF v_col_opt[v_i] THEN
                v_ddl := v_ddl || ' WITH GRANT OPTION';
            END IF;
            BEGIN
                EXECUTE v_ddl;
            EXCEPTION WHEN insufficient_privilege OR invalid_grant_operation THEN
                -- The grantor's inbound column privilege/grant-option chain
                -- has not replayed yet (42501 or 0LP01); retry next pass.
                CONTINUE;
            END;
            SELECT EXISTS (
                SELECT 1
                FROM pg_attribute a, aclexplode(a.attacl) AS g
                WHERE a.attrelid = v_new_oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attname = v_col_name[v_i] AND a.attacl IS NOT NULL
                  AND (SELECT rolname FROM pg_roles WHERE oid = g.grantor) = v_col_grantor[v_i]
                  AND ((v_col_grantee[v_i] IS NULL AND g.grantee = 0)
                       OR (v_col_grantee[v_i] IS NOT NULL AND (SELECT rolname FROM pg_roles WHERE oid = g.grantee) = v_col_grantee[v_i]))
                  AND g.privilege_type = v_col_priv[v_i]
                  AND g.is_grantable = v_col_opt[v_i]
            ) INTO v_applied;
            IF NOT v_applied THEN
                -- Retry on the next pass once the grantor's inbound
                -- column GRANT OPTION has replayed.
                CONTINUE;
            END IF;
            v_col_done[v_i] := TRUE;
            v_progress := TRUE;
            v_pending := v_pending - 1;
        END LOOP;
        IF NOT v_progress THEN
            RAISE EXCEPTION 'fact_records partition cutover refused: column-grant replay stalled with % grant(s) still pending; a grantor lacks its inbound privilege on the new table', v_pending;
        END IF;
    END LOOP;
    IF v_cur_role <> v_executor THEN
        EXECUTE format('SET LOCAL ROLE %I', v_executor);
        v_cur_role := v_executor;
    END IF;

    -- 5.4b Verify the replayed privileges equal the captured pre-swap
    -- set: normalized sorted (scope, column, grantor, grantee, privilege,
    -- grant-option) keys over relacl plus per-column attacl, plus explicit
    -- empty-ACL parity (relacl = '{}' vs default NULL). Any grant the
    -- replay silently dropped fails the cutover here instead of shipping
    -- a quietly under-privileged table.
    FOR v_i IN 1 .. coalesce(array_length(v_grant_grantor, 1), 0) LOOP
        v_old_keys := v_old_keys || ('T|' || v_grant_grantor[v_i] || '|' || coalesce(v_grant_grantee[v_i], 'PUBLIC') || '|' || v_grant_priv[v_i] || '|' || v_grant_opt[v_i]::TEXT);
    END LOOP;
    FOR v_i IN 1 .. coalesce(array_length(v_col_grantor, 1), 0) LOOP
        v_old_keys := v_old_keys || ('C|' || v_col_name[v_i] || '|' || v_col_grantor[v_i] || '|' || coalesce(v_col_grantee[v_i], 'PUBLIC') || '|' || v_col_priv[v_i] || '|' || v_col_opt[v_i]::TEXT);
    END LOOP;
    FOR v_row IN
        SELECT (SELECT rolname FROM pg_roles WHERE oid = g.grantor) AS grantor,
               CASE WHEN g.grantee = 0 THEN NULL ELSE (SELECT rolname FROM pg_roles WHERE oid = g.grantee) END AS grantee,
               g.privilege_type AS priv, g.is_grantable AS opt
        FROM aclexplode((SELECT relacl FROM pg_class WHERE oid = v_new_oid)) AS g
    LOOP
        v_new_keys := v_new_keys || ('T|' || v_row.grantor || '|' || coalesce(v_row.grantee, 'PUBLIC') || '|' || v_row.priv || '|' || v_row.opt::TEXT);
    END LOOP;
    FOR v_row IN
        SELECT a.attname AS col,
               (SELECT rolname FROM pg_roles WHERE oid = g.grantor) AS grantor,
               CASE WHEN g.grantee = 0 THEN NULL ELSE (SELECT rolname FROM pg_roles WHERE oid = g.grantee) END AS grantee,
               g.privilege_type AS priv, g.is_grantable AS opt
        FROM pg_attribute a, aclexplode(a.attacl) AS g
        WHERE a.attrelid = v_new_oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attacl IS NOT NULL
    LOOP
        v_new_keys := v_new_keys || ('C|' || v_row.col || '|' || v_row.grantor || '|' || coalesce(v_row.grantee, 'PUBLIC') || '|' || v_row.priv || '|' || v_row.opt::TEXT);
    END LOOP;
    SELECT coalesce(array_agg(k ORDER BY k), '{}') INTO v_old_keys FROM unnest(v_old_keys) AS k;
    SELECT coalesce(array_agg(k ORDER BY k), '{}') INTO v_new_keys FROM unnest(v_new_keys) AS k;
    IF v_old_keys <> v_new_keys OR (v_old_relacl_empty AND NOT (SELECT relacl IS NOT NULL AND cardinality(relacl) = 0 FROM pg_class WHERE oid = v_new_oid)) THEN
        RAISE EXCEPTION 'fact_records partition cutover refused: replayed privileges on the new fact_records do not match the pre-swap set (% pre-swap entries vs % replayed); a grant was lost', coalesce(array_length(v_old_keys, 1), 0), coalesce(array_length(v_new_keys, 1), 0);
    END IF;

    -- 5.5 Replay the captured row triggers onto the new parent (they
    -- propagate to all 8 leaves at once); the delta trigger stays gone.
    FOREACH v_def IN ARRAY v_trgdefs LOOP
        EXECUTE v_def;
    END LOOP;

    -- 5.6 Rebind the 478 view onto the new table from its captured text
    -- (security_invoker preserved, still no domain_family predicate),
    -- then drop the empty rollback heap on the fresh path only.
    IF v_viewdef IS NOT NULL THEN
        EXECUTE 'CREATE OR REPLACE VIEW ' || quote_ident(v_live_schema) || '.' || quote_ident('container_image_identity_current_supports') || ' WITH (security_invoker = true) AS ' || v_viewdef;
    END IF;
    IF v_fresh THEN
        IF v_live_schema = 'public' THEN
            DROP TABLE eshu_partition_cutover_old.fact_records;
            DROP SCHEMA IF EXISTS eshu_partition_cutover_old;
            DROP SCHEMA IF EXISTS eshu_partition_stage;
        ELSE
            DROP TABLE fact_records_cutover_old;
        END IF;
    ELSE
        IF v_live_schema = 'public' THEN
            DROP SCHEMA IF EXISTS eshu_partition_stage;
        END IF;
    END IF;

    -- 5.7 Move surviving old-table statistics aside (populated path only;
    -- the fresh path dropped the old heap with its objects above), then
    -- recreate every captured statistics object on the new parent AND on
    -- each of the 8 leaf partitions. PostgreSQL does not propagate
    -- CREATE STATISTICS from a partitioned parent to child leaves, so
    -- leaf-level expression stats (e.g. migrations 119, 283, 290, 349,
    -- 494) must be attached to each leaf or leaf scans fall back to
    -- default 0.5% selectivity and cross jit_above_cost.
    FOR v_row IN
        SELECT s.oid AS o, n.nspname AS s, s.stxname AS n
        FROM pg_statistic_ext s JOIN pg_namespace n ON n.oid = s.stxnamespace
        WHERE s.stxrelid = v_old_oid
    LOOP
        v_new := 'old_cutover_' || v_row.o::TEXT || '_' || v_row.n;
        WHILE octet_length(v_new) > 63 LOOP
            v_new := substring(v_new FROM 1 FOR char_length(v_new) - 1);
        END LOOP;
        EXECUTE format('ALTER STATISTICS %I.%I RENAME TO %I', v_row.s, v_row.n, v_new);
    END LOOP;
    FOR v_i IN 1 .. coalesce(array_length(v_statdefs, 1), 0) LOOP
        EXECUTE v_statdefs[v_i];
        FOREACH v_fam IN ARRAY v_ordered LOOP
            v_stat_base := v_statnames[v_i];
            WHILE octet_length(v_stat_base) + 1 + octet_length(v_fam) > 63 LOOP
                v_stat_base := substring(v_stat_base FROM 1 FOR char_length(v_stat_base) - 1);
            END LOOP;
            v_new := v_stat_base || '_' || v_fam;
            v_ddl := regexp_replace(
                v_statdefs[v_i],
                '^CREATE STATISTICS\s+[^\s]+',
                'CREATE STATISTICS ' || quote_ident(v_live_schema) || '.' || quote_ident(v_new)
            );
            v_ddl := regexp_replace(
                v_ddl,
                '\s+FROM\s+[^\s]+$',
                ' FROM ' || quote_ident(v_live_schema) || '.' || quote_ident('fact_records_' || v_fam)
            );
            EXECUTE v_ddl;
        END LOOP;
    END LOOP;

    -- 5.8 Refresh the 264 authorizer when present so its fact_records
    -- rowtype reference rebinds to the new table. Public only: an
    -- isolated cutover never rewrites the shared database-global
    -- function.
    IF v_live_schema = 'public' AND v_funcdef IS NOT NULL THEN
        EXECUTE v_funcdef;
    END IF;
END;
$partition_cutover$;
