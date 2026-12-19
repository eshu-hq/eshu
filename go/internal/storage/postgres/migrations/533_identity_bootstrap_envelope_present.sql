-- 533_identity_bootstrap_envelope_present.sql
--
-- Adds envelope_present (issue #12822), a stored projection of whether
-- sealed_credential still holds ciphertext. ConsumeBootstrapCredential (the
-- login path) and ReopenSetup gate on envelope presence; reading the
-- generated column instead of sealed_credential lets a least-privilege
-- login role run both statements with no SELECT privilege on the ciphertext
-- column itself, so the envelope stays readable only through
-- selectBootstrapCredentialQuery on the operator CLI path.
--
-- STORED is written explicitly: PostgreSQL 18 defaults GENERATED ALWAYS AS
-- to VIRTUAL, and a virtual column is recomputed from sealed_credential on
-- every read, which would again require SELECT (sealed_credential). A
-- stored column is materialized on write, so reading it never touches the
-- ciphertext. No index: the table holds one row per (tenant_id,
-- workspace_id) primary key and every reader already seeks by that key.
--
-- Locking (#7961): DDL only, no DML in this file. Adding a STORED generated
-- column rewrites the table under an ACCESS EXCLUSIVE lock; the table is a
-- single-row (tenant_id, workspace_id) primary-key table, so the rewrite
-- and the lock window are bounded by that one row.

ALTER TABLE identity_bootstrap_credentials
  ADD COLUMN IF NOT EXISTS envelope_present BOOLEAN
  GENERATED ALWAYS AS (sealed_credential <> '') STORED;
