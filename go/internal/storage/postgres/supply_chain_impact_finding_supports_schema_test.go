// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"strings"
)

// holderIndexStatements are the single statements of migrations 339 to 342
// (#11197). 341 carries fastupdate = off and 342 carries no fastupdate option: the
// members GIN's pending list flipped the mass probe to a sequential scan, and the
// tokens GIN carried most of the writer WAL cost of turning the option off (the
// W-A amendment of arbiter-b2b-w-a-return).
var holderIndexStatements = map[string]string{
	"339_supply_chain_impact_finding_supports_cve_idx.sql":                "CREATE INDEX IF NOT EXISTS supply_chain_impact_finding_supports_cve_idx ON supply_chain_impact_finding_supports (cve_id, fact_id) WHERE cve_id <> '';",
	"340_supply_chain_impact_finding_supports_advisory_idx.sql":           "CREATE INDEX IF NOT EXISTS supply_chain_impact_finding_supports_advisory_idx ON supply_chain_impact_finding_supports (advisory_id, fact_id) WHERE advisory_id <> '';",
	"341_supply_chain_impact_finding_supports_members_idx.sql":            "CREATE INDEX IF NOT EXISTS supply_chain_impact_finding_supports_members_idx ON supply_chain_impact_finding_supports USING GIN ((payload #> '{provenance,advisory_group_members}')) WITH (fastupdate = off);",
	"342_supply_chain_impact_finding_supports_tokens_idx.sql":             "CREATE INDEX IF NOT EXISTS supply_chain_impact_finding_supports_tokens_idx ON supply_chain_impact_finding_supports USING GIN (eshu_sci_foreign_member_tokens_v4(fact_id, payload));",
	"380_supply_chain_impact_finding_supports_cve_scope_gen_idx.sql":      "CREATE INDEX IF NOT EXISTS supply_chain_impact_finding_supports_cve_scope_gen_idx ON supply_chain_impact_finding_supports (cve_id, scope_id, generation_id) WHERE cve_id <> '';",
	"381_supply_chain_impact_finding_supports_advisory_scope_gen_idx.sql": "CREATE INDEX IF NOT EXISTS supply_chain_impact_finding_supports_advisory_scope_gen_idx ON supply_chain_impact_finding_supports (advisory_id, scope_id, generation_id) WHERE advisory_id <> '';",
}

// migrationStatement returns the code of a migration file as one normalized
// statement, comments dropped.
func migrationStatement(raw string) string {
	var code []string
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			code = append(code, line)
		}
	}
	return strings.Join(strings.Fields(strings.Join(code, " ")), " ")
}

// holderIndexStatementViolation returns why stmt (a migration's normalized
// statement) is not the pinned statement of file, or "".
func holderIndexStatementViolation(file, stmt string) string {
	want, ok := holderIndexStatements[file]
	if !ok {
		return "no pinned statement for " + file
	}
	if stmt != want {
		return fmt.Sprintf("%s statement = %q, want %q", file, stmt, want)
	}
	return ""
}
