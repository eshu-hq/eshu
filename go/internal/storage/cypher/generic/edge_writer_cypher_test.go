// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"strings"
	"testing"
)

func TestEdgeUpsertAndRetractCypherHelpers(t *testing.T) {
	t.Parallel()

	upsert, err := EdgeUpsertCypher(EdgeWriteSpec{
		SourceLabel:        "CloudResource",
		TargetLabel:        "ExternalPrincipal",
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		EdgeType:           "GRANTS_ACCESS_TO",
	})
	if err != nil {
		t.Fatalf("EdgeUpsertCypher: %v", err)
	}
	if !strings.Contains(upsert, "MERGE (source)-[rel:GRANTS_ACCESS_TO]->(target)") {
		t.Fatalf("unexpected upsert cypher:\n%s", upsert)
	}
	if _, err := EdgeUpsertCypher(EdgeWriteSpec{EdgeType: "GRANTS_ACCESS_TO"}); err == nil {
		t.Fatal("EdgeUpsertCypher accepted invalid spec")
	}

	retract, err := EdgeRetractCypher(EdgeRetractSpec{
		SourceLabel: "CloudResource",
		TargetLabel: "ExternalPrincipal",
		EdgeTypes:   []string{"GRANTS_ACCESS_TO"},
		RulePack:    "s3_external_principal_grant",
	})
	if err != nil {
		t.Fatalf("EdgeRetractCypher: %v", err)
	}
	if !strings.Contains(retract, "MATCH (source:CloudResource)-[rel:GRANTS_ACCESS_TO]->(:ExternalPrincipal)") ||
		!strings.Contains(retract, "coalesce(rel.rule_pack, $rule_pack) = $rule_pack") {
		t.Fatalf("unexpected retract cypher:\n%s", retract)
	}
	if _, err := EdgeRetractCypher(EdgeRetractSpec{TargetLabel: "CloudResource", EdgeTypes: []string{"LOGS_TO"}}); err == nil {
		t.Fatal("EdgeRetractCypher accepted invalid source label")
	}
	if _, err := EdgeRetractCypher(EdgeRetractSpec{SourceLabel: "CloudResource", EdgeTypes: []string{"LOGS_TO"}}); err == nil {
		t.Fatal("EdgeRetractCypher accepted invalid target label")
	}
	if _, err := EdgeRetractCypher(EdgeRetractSpec{SourceLabel: "CloudResource", TargetLabel: "CloudResource"}); err == nil {
		t.Fatal("EdgeRetractCypher accepted empty edge types")
	}
}
