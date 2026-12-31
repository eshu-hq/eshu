# collector_instances projection migrations

The typed `collector_instances` projection the satellite collector-failure
reader uses in place of `configuration`. Contract and reader grant:
[`../collector/terminal-failure-acknowledgement.md`](../collector/terminal-failure-acknowledgement.md).

## Migration 367: collector_instances projection

`367_collector_instances_projection.sql` adds `extension_hosted`,
`scan_interval_ns`, `projection_version`, `projection_source_sha256`, and a
STORED generated `projection_current` flag over the IMMUTABLE digest function
`collector_instance_configuration_sha256`. The plain columns are catalog-only;
the generated column rewrites `collector_instances` once under ACCESS EXCLUSIVE
on that table alone (about 7 ms for 1,000 rows on local PostgreSQL 18). While
the lock waits, reconcile and the scanner admission reads of the table queue
for up to the 5 s lock_timeout per attempt. A re-run skips every column but
still takes the lock briefly on each local start.

There is no CHECK, NOT NULL, or default: a CHECK failure prints the failing row,
configuration included, into the server log. Keep the function's default PUBLIC
EXECUTE; revoking it fails every non-owner write. To change the derivation,
bump `CollectorInstanceProjectionVersion` and ship a migration that drops and
re-adds `projection_current` with the new literal; the Go repair sweep then
re-projects every row. Rollback needs no data change: an older binary names
explicit columns, and its configuration writes only turn rows not current.
Contract and reader grant: `../collector/terminal-failure-acknowledgement.md`.

## Migration 368: public advisory projection

`368_scanner_public_advisory_projection.sql` replaces
`eshu_security.reconcile_public_advisories_v1` in place, same signature, still
`SECURITY DEFINER`. The migration 254 fence drops every write to a
public-advisory-owned `collector_instances` row by a role that does not own
`scanner_advisory_owned_instances`, which is every contracted coordinator, so
only this function can write the 367 projection on such a row. Go derives each
projection and sends it on the element as `projection`; the function validates
its shape (a malformed one raises `public advisory instance projection
invalid`), leaves it out of the policy fingerprint, and stores it with one
compare-and-set (not current, and the stored configuration hashes to
`source_sha256`) on both the same-revision fast path and the slow path. SQL
holds no derivation and no version literal. The body is 254's byte for byte
outside the projection markers and the fingerprint line;
`public_advisory_projection_test.go` enforces that.

Lock level: no relation lock, only the `pg_proc` row; sessions pick up the new
body on their next call. At runtime the function adds at most 256 primary-key
UPDATE probes per call under the existing policy-row `FOR UPDATE`; a current
row matches nothing and takes no row lock. Grants: none. `CREATE OR REPLACE`
keeps the owner, `proacl`, and the coordinator's EXECUTE, so no
`role_acl_inventory` row changes and contracted roles keep passing
`assert_protected_capability_v1`; a `_v2` identity would not. The file holds no
table DDL or DML.

Apply 368 before the new coordinator binary runs: that binary sends a
`projection` key the 254 fingerprint includes, so against the 254 body its call
fails with `public advisory policy revision conflict` and Run exits. An older
binary against 368 sends no projection and behaves as before, so rollback needs
no data change.

If the new binary advances the policy revision while the 254 body is still
installed, the 254 call succeeds and stores a fingerprint over the payload that
includes the `projection` key. After 368 applies, the fingerprint is computed
without that key, so every tick raises `public advisory policy revision
conflict` until the revision is advanced once more (expected N+1, desired N+2).
