// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package family implements the resumable sequential physical-block (ctid)
// online backfill for fact_records.domain_family (#11944, #12911).
//
// Each bounded pass scans sequential heap page ranges with Tid Range Scan
// (avoiding random SHA-256 fact_id heap thrashing), resolves every scanned
// fact_kind fail-closed via facts.DomainFamilyForFactKind, and updates rows by
// direct Tid Scan guarded on (ctid, fact_id, fact_kind, domain_family IS NULL).
// Once migration 514 drops fact_records_domain_family_fact_id_uniq, updates are
// HOT-eligible when pages have free space instead of rewriting all secondary
// indexes on fact_records.
//
// Progress persists in fact_records_domain_family_backfill_progress using a
// "ctid:(block,offset)" cursor (seamlessly upgrading legacy hex fact_id
// cursors from block 0), and fact_records_domain_family_v1 is stamped in
// fact_records_domain_family_backfill_markers only after a clean full sweep
// observes zero NULL domain_family rows.
package family
