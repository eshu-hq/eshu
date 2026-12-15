// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

// SecurityFindingsCoverageReadGrants returns the manifest of the
// security findings coverage reader: schema USAGE plus column SELECT on
// ingestion_scopes and fact_records, exactly the columns the three
// coverage warning queries name (ActiveWarningsScopedSQL,
// ActiveWarningsByAccountSQL, ActiveWarningsAllSQL in
// go/internal/storage/postgres/security/coverage).
//
// The /security/findings and /security/summary routes run on the impact
// lane in eshu-api, whose reader role (eshu_api_impact_read) census
// lacked three of these columns: ingestion_scopes.source_system,
// ingestion_scopes.status, and fact_records.observed_at (the lateral
// ORDER BY). Union this manifest into that role's census; do not grant
// it to eshu_api_findings_read and do not edit code_content.go, which is
// the separate content-reader role (eshu-hq/eshu#12851).
//
// Operator SQL, applied before deploying a consumer that unions this
// manifest (a widened census probes incompatible until the grants land):
//
//	GRANT SELECT (source_system, status) ON public.ingestion_scopes TO eshu_api_impact_read;
//	GRANT SELECT (observed_at) ON public.fact_records TO eshu_api_impact_read;
//
// The result is a fresh slice per call.
func SecurityFindingsCoverageReadGrants() []AdminMutationGrant {
	return []AdminMutationGrant{
		{Kind: AdminMutationObjectSchema, Schema: "public", Privilege: AdminMutationPrivilegeUsage},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "ingestion_scopes", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"active_generation_id", "scope_id", "source_system", "status"},
		},
		{
			Kind: AdminMutationObjectTable, Schema: "public", Table: "fact_records", Privilege: AdminMutationPrivilegeSelect,
			Columns: []string{"fact_id", "fact_kind", "generation_id", "is_tombstone", "observed_at", "payload", "scope_id"},
		},
	}
}
