# internal/storage/postgres/sqlguard

Level-2 static Postgres scaling guardrail tests (#12922, epic #11935). This
package has no production code; its tests run without a database in `go-test`
and `go-race` on every pull request.

## Guardrails enforced

| Guardrail | Scope | Enforcement |
| --- | --- | --- |
| Runtime `LOCK TABLE ... IN (ACCESS EXCLUSIVE\|EXCLUSIVE) MODE` | Production non-test `.go` files under `go/` (with package-level `const` and `+` folding, skipping `testdata/`) | Shrink-only per-file allowlist (`lockTableExclusiveAllowlist`) |
| `fact_records` `payload` JSONB expression / `gin_trgm_ops` indexes | `go/internal/storage/postgres/migrations/*.sql` (`>= 525`) and `schema/data-plane/postgres/*.sql` | Zero tolerance on migrations `>= 525`; shrink-only per-file allowlist on `schema/data-plane/postgres/` |
| Unqualified or hardcoded-`public.` `to_regclass('...')` calls | `go/internal/storage/postgres/migrations/*.sql` (`>= 525`), `schema/data-plane/postgres/*.sql`, and production non-test `.go` files under `go/` | Zero tolerance on migrations `>= 525`; shrink-only per-file allowlists on `schema/data-plane/postgres/` and `go/` |

## Rule details

- **Shipped migrations `001..524` stay untouched.** Both migration-scoped gates
  enforce zero tolerance starting at migration `525`.
- **`fact_records` index ban covers both the parent table and its 8 domain-family
  partition leaves** (`fact_records_code`, `fact_records_documentation`,
  `fact_records_cloud_infra`, `fact_records_identity_secrets`,
  `fact_records_kubernetes_runtime`, `fact_records_supply_chain`,
  `fact_records_operations`, `fact_records_reducer_derived`). SQL `--` and
  `/* ... */` comments are stripped before matching, and single-quoted string
  bodies are blanked so `WHERE fact_kind = 'payload_...'` does not false-positive.
- **`to_regclass` qualification rule:** bare string literals without a schema
  qualifier (`to_regclass('fact_records')`) and hardcoded `public.` literals
  (`to_regclass('public.fact_records')`) break `search_path` isolation in
  disposable test schemas. Use `current_schema() || '.table'`,
  `quote_ident(current_schema()) || '.table'`,
  `format('%I.%I', current_schema(), 'table')`, a bound `$1` parameter, or an
  explicit non-public schema literal (such as `'eshu_security.role_policy_state'`).
- **Shrink-only allowlists:** every allowlist fails on (a) any unlisted file
  introducing a match, (b) any listed file exceeding its recorded count, or
  (c) any listed file dropping to `0` matches (stale allowlist entry — remove
  the entry in the same PR to lock in the burn-down).
- **Non-vacuous floors:** every live repo sweep asserts a minimum count of
  examined Go string literals or SQL files so a broken root or walker cannot
  pass vacuously.

## Tests

```bash
cd go && go test -race -count=1 ./internal/storage/postgres/sqlguard/...
```
