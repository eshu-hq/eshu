# Postgres Scaling SQL Guardrails (`sqlguard`)

Fast, zero-DB Level-2 static CI ratchets (#12922, epic #11935) that execute as
part of normal `go test` / `go test -race` runs across `go/`.

## Enforced Ratchets

1. **No new runtime `LOCK [TABLE] ...` taking `EXCLUSIVE` or `ACCESS EXCLUSIVE` mode in production Go (`lock_table_test.go`):**
   - Scans every non-test `.go` file under `go/` (folding package-level `const`, immutable package-level `var`, and immutable local string concatenations, skipping `testdata/` and SQL comments).
   - Catches explicit `IN EXCLUSIVE MODE`, `IN ACCESS EXCLUSIVE MODE`, `IN %s MODE` format templates, optional-`TABLE` syntax (`LOCK tbl IN EXCLUSIVE MODE`), and default-mode `LOCK [TABLE] tbl [NOWAIT];` (which PostgreSQL executes as `ACCESS EXCLUSIVE`; lowercase 2-word prose like `"lock acquisition"` without `TABLE`/`ONLY`/`NOWAIT`/qualifier/underscore is left unflagged).
   - Enforces an exact-count per-file allowlist covering existing call sites so `#12919` can burn them down to zero without regressions.

2. **No new `fact_records` `payload` JSONB expression or `gin_trgm_ops` indexes (`fact_records_index_test.go`):**
   - Zero tolerance on all migrations numbered `>= 525` in `go/internal/storage/postgres/migrations/`.
   - Exact-count baseline allowlist on legacy `schema/data-plane/postgres/` files.
   - Covers `fact_records` and any `fact_records_<leaf>` partition (including `fact_records_default` and future family leaves), `CONCURRENTLY`, `IF NOT EXISTS`, `ONLY`, schema-qualified names, and dynamic DDL inside `EXECUTE '...'` / `EXECUTE format('...', ...)` blocks.
   - Shipped migrations `001..524` remain immutable and exempt.

3. **No new unqualified or hardcoded-`public.` `to_regclass(...)` calls (`to_regclass_test.go`):**
   - Flags bare relation literals (`'fact_records'`, `E'fact_records'`, `$$fact_records$$`), hardcoded `public.` / `"public".` literals (including pure literal `||` concatenations), quoted `"to_regclass"`, and optional string casts (`::text`, `::varchar(N)`, `::name`).
   - Permits `current_schema()` expressions (`current_schema() || '.tbl'`, `format('%I.%I', current_schema(), 'tbl')`), bound parameters (`$1`), column expressions, and explicit non-public dedicated schemas (`'eshu_security.role_policy_state'`).
   - Zero tolerance on migrations `>= 525` and production Go code under `go/` (`goToRegclassAllowlist` burned down to empty); exact-count per-file allowlist remains only on legacy `schema/data-plane/postgres/` files.

## Allowlist Burn-Down Contract

Every allowlist is **exact-count burn-down**:
- Any unlisted file introducing a violation fails.
- Any listed file increasing its count fails.
- Any listed file whose count drops below its recorded allowlist entry (including reaching `0`) fails so the allowlist entry must be lowered or removed in the same PR, permanently locking in burn-down.
