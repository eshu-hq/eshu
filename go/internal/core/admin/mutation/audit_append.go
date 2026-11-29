// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

// auditAppendGrants is the audit role manifest for the governance audit
// append: INSERT INTO governance_audit_events ... ON CONFLICT (event_id)
// DO NOTHING. The conflict target needs SELECT on event_id.
var auditAppendGrants = []Grant{
	{Kind: ObjectSchema, Schema: "public", Privilege: PrivilegeUsage},
	{
		Kind: ObjectTable, Schema: "public", Table: "governance_audit_events", Privilege: PrivilegeInsert,
		Columns: []string{
			"actor_class", "actor_id_hash", "correlation_id", "decision", "event_id",
			"event_type", "occurred_at", "persisted_at", "policy_revision_hash", "reason_code",
			"scope_class", "scope_id_hash", "service_principal_id", "tenant_id", "workspace_id",
		},
	},
	{
		Kind: ObjectTable, Schema: "public", Table: "governance_audit_events", Privilege: PrivilegeSelect,
		Columns: []string{"event_id"},
	},
}

// AuditAppendGrants returns the manifest of the audit role, which is
// separate from every operation role: no operation role holds anything on
// governance_audit_events, and the audit role holds nothing else except
// SchemaProbeGrants, which ProbeSchema needs. The result is a deep copy.
func AuditAppendGrants() []Grant {
	return cloneGrants(auditAppendGrants)
}
