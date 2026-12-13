-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12701: the deferred relationship backfill resolves every
-- data "terraform_remote_state" read in the active git corpus to the
-- repository whose S3 backend owns the read state key, in both ingestion
-- orders. Its reader scan (tfstate listActiveTerraformRemoteStateReadersQuery)
-- runs once per maintenance pass. Without this index that scan has no
-- predicate an existing index can serve and reads every active file fact's
-- payload; with it the scan visits only files that declare a remote-state
-- data source, typically a handful per Terraform stack repository.
--
-- One statement per file is required for a concurrent build; writers
-- continue during it. The partial predicate is byte-aligned with the served
-- query's load-bearing filters (modulo table alias); keep the query, the Go
-- DDL entry (terraformRemoteStateReadersFactRecordReadIndexesSQL), and this
-- predicate in lockstep. Containment of an array in a non-array value is
-- false, so no jsonb_typeof guard is needed. Write cost is one containment
-- evaluation per ingested file fact with a B-tree entry only for
-- remote-state-bearing rows.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_remote_state_readers_idx
    ON fact_records (scope_id, generation_id)
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND (payload->'parsed_file_data'->'terraform_data_sources') @> '[{"data_type": "terraform_remote_state"}]'
      AND is_tombstone = FALSE;
