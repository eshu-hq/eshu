# Incident Finding Keys (Postgres)

This package is the Postgres side of the incident and finding bridge from
issue 12857. It stores one row per extracted finding key and incident pair.
The table is `incident_finding_keys`, and migration 507 creates it.

## Ownership

`Store` implements the `KeyStore` port from the bridge package. The incident
caller replaces one scope's current rows in one transaction under a per-scope
advisory lock and active-generation fence against `ingestion_scopes`. The
finding caller reads distinct incidents by exact key via `array.Of(keys)`.
Keys are finding ARNs, finding ids, and derived account and type keys.

## Queries

The replace delete filters on `scope_id` and uses the leading column of the
scope and generation index. The lookup uses the primary key on `finding_key`
and `incident_uid`. Both stay bounded by the caller's key set, so there is no
scan by design.
