// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Reader access metric names are stable operator-facing instruments. Their
// dimensions use only the closed role, stage, outcome, and pool state sets.
const (
	MetricReaderStageDuration      = "eshu_dp_postgres_reader_stage_duration_seconds"
	MetricReaderPoolConnections    = "eshu_dp_postgres_reader_pool_connections"
	MetricReaderPoolWaits          = "eshu_dp_postgres_reader_pool_waits_total"
	MetricReaderPoolWaitTime       = "eshu_dp_postgres_reader_pool_wait_duration_seconds"
	MetricReaderMemberQualified    = "eshu_dp_postgres_reader_member_qualified"
	MetricReaderMemberConnections  = "eshu_dp_postgres_reader_member_connections"
	MetricReaderMemberReservations = "eshu_dp_postgres_reader_member_reservations"
	MetricReaderMemberWaiters      = "eshu_dp_postgres_reader_member_waiters"
	MetricReaderMemberAttempts     = "eshu_dp_postgres_reader_member_attempts_total"
	// MetricReaderSnapshotExportQualified reports 1 when a reader pool, or
	// each fleet member by member_ordinal, runs a build qualified for
	// shared-snapshot export (#7957), and 0 when every snapshot set it would
	// serve is refused.
	MetricReaderSnapshotExportQualified = "eshu_dp_postgres_reader_snapshot_export_qualified"
	// MetricReaderSnapshotExportDenials counts snapshot sets refused because
	// no reader target was qualified, by closed reason (no_declaration or
	// undeclared_build).
	MetricReaderSnapshotExportDenials = "eshu_dp_postgres_reader_snapshot_export_denials_total"
	// MetricReaderLSNFencedDecisions counts LSN-fenced standby read routing
	// decisions (#11938) by closed decision (standby_hit, fallback_lsn_lag,
	// fallback_40001, fallback_error, disabled).
	MetricReaderLSNFencedDecisions = "eshu_dp_postgres_reader_lsn_fenced_decisions_total"
	// MetricReaderLSNFencedWaitTime records how long ReadAtOrAfterLSN waited
	// for standby WAL replay catchup (#11938).
	MetricReaderLSNFencedWaitTime = "eshu_dp_postgres_reader_lsn_fenced_wait_duration_seconds"
)

const (
	readerAttributeRole          = "role"
	readerAttributeStage         = "stage"
	readerAttributeOutcome       = "outcome"
	readerAttributeState         = "state"
	readerAttributeMemberOrdinal = "member_ordinal"
	readerAttributeReason        = "reason"
	readerAttributeDecision      = "decision"
	readerUnknown                = "unknown"
	readerAccessSpanName         = "postgres.reader_access"
	readerQueryStartEventName    = "postgres.reader_query_start"
	readerQueryPIDKey            = "postgres.backend.pid"
	readerQueryRemoteKey         = "postgres.backend.remote"
	readerQueryRoleKey           = "postgres.role"
	readerQueryIdentityKey       = "postgres.backend.identity"
	readerQuerySequenceKey       = "postgres.query.sequence"
)
