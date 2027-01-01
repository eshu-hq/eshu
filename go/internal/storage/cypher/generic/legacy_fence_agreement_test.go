// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"strings"
	"testing"
)

// TestLegacyFenceAgreesAcrossEveryBuilder proves the upsert owner guard, the
// counted RETURN, and every node, edge, and node_properties retract builder
// pick the same ownership rule for one mode: strict by default, legacy
// adoption (coalesce fence, never OR) only when AdoptLegacyUnpackedOwner is
// set, and unowned-stub adoption only on the stub-enabled upsert.
func TestLegacyFenceAgreesAcrossEveryBuilder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		adopt, stub  bool
		wantGuard    string
		nodeFence    string
		relFence     string
		propFence    string
		forbidInRetr []string
	}{
		{
			name: "strict", wantGuard: ownedNodePredicate,
			nodeFence: "n.rule_pack = $rule_pack", relFence: "rel.rule_pack = $rule_pack",
			propFence:    "n.s3_internet_exposure_rule_pack = $rule_pack",
			forbidInRetr: []string{"coalesce(", "IS NULL", " OR "},
		},
		{
			name: "adopt", adopt: true, wantGuard: ownedNodeAdoptLegacyPredicate,
			nodeFence: "coalesce(n.rule_pack, $rule_pack) = $rule_pack", relFence: "coalesce(rel.rule_pack, $rule_pack) = $rule_pack",
			propFence:    "coalesce(n.s3_internet_exposure_rule_pack, $rule_pack) = $rule_pack",
			forbidInRetr: []string{"IS NULL", " OR "},
		},
		{
			name: "adopt+stub", adopt: true, stub: true, wantGuard: ownedNodeAdoptUnownedStubPredicate,
			nodeFence: "coalesce(n.rule_pack, $rule_pack) = $rule_pack", relFence: "coalesce(rel.rule_pack, $rule_pack) = $rule_pack",
			propFence:    "coalesce(n.s3_internet_exposure_rule_pack, $rule_pack) = $rule_pack",
			forbidInRetr: []string{"IS NULL", " OR "},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			upsert := buildNodeUpsertCypher("CodeownerTeam", []string{"ref"},
				[]nodePropertyBinding{{prop: "name"}}, false, false, true, tc.adopt, tc.stub)
			_, onMatch, ok := strings.Cut(upsert, "ON MATCH SET")
			if !ok {
				t.Fatalf("upsert missing ON MATCH SET:\n%s", upsert)
			}
			if !strings.Contains(onMatch, "CASE WHEN "+tc.wantGuard+" THEN row.name") {
				t.Errorf("upsert guard is not %q:\n%s", tc.wantGuard, onMatch)
			}
			stampsRulePack := strings.Contains(onMatch, "n.rule_pack = CASE WHEN")
			if stampsRulePack != tc.adopt {
				t.Errorf("ON MATCH stamps rule_pack = %v, want %v:\n%s", stampsRulePack, tc.adopt, onMatch)
			}
			if tc.adopt && !strings.HasSuffix(strings.TrimSpace(onMatch), "ELSE n.rule_pack END") {
				t.Errorf("adopting upsert must stamp rule_pack last:\n%s", onMatch)
			}
			// Post-SET count: adopted rows are stamped before RETURN, so the
			// strict comparison counts them; a suppressed legacy row is not.
			if !strings.Contains(ownedNodeCountReturn, "coalesce(n.rule_pack, '') = $owner_rule_pack") {
				t.Errorf("counted RETURN must compare the post-SET rule_pack strictly:\n%s", ownedNodeCountReturn)
			}

			exec := &recordingGroupExecutor{}
			nw := NewGenericNodeWriter(exec, 500)
			ew := NewGenericEdgeWriter(exec, 500)
			pw := NewGenericNodePropertyWriter(exec, 500)
			const rp = "runtime_declaration_projection"
			const es = "reducer/runtime_declaration"
			nodeRetract := NodeRetractSpec{
				Label: "CidrBlock", IdentityKeys: []string{"uid"}, ScopeIDs: []string{"s"},
				EvidenceSource: es, RulePack: rp, AdoptLegacyUnpackedOwner: tc.adopt,
			}
			edgeRetract := EdgeRetractSpec{
				SourceLabel: "Repository", SourceIdentityKey: "id", TargetLabel: "RuntimeDeclaration",
				EdgeTypes: []string{"DECLARES_RUNTIME"}, ScopeIDs: []string{"s"},
				EvidenceSource: es, RulePack: rp, AdoptLegacyUnpackedOwner: tc.adopt,
			}
			edgeRepo := EdgeRepoRetractSpec{
				SourceLabel: "Repository", SourceIdentityKey: "id", TargetLabel: "RuntimeDeclaration",
				TargetPathProperty: "relative_path", EdgeTypes: []string{"DECLARES_RUNTIME"},
				EvidenceSource: es, RulePack: rp, AdoptLegacyUnpackedOwner: tc.adopt,
			}
			nodeRepo := NodeRepoRetractSpec{
				Label: "RuntimeDeclaration", RepoProperty: "repo_id", PathProperty: "relative_path",
				EvidenceSource: es, RulePack: rp, AdoptLegacyUnpackedOwner: tc.adopt, OrphanOnly: true,
			}
			propRetract := NodePropertyRetractSpec{
				Label: "CloudResource", IdentityKey: "uid", Properties: []string{"s3_internet_exposure_state"},
				ProvenancePrefix: "s3_internet_exposure_", ScopeIDs: []string{"s"},
				EvidenceSource: "reducer/s3-internet-exposure", RulePack: "s3_internet_exposure",
				AdoptLegacyUnpackedOwner: tc.adopt,
			}
			type call struct {
				name, fence string
				run         func() error
			}
			calls := []call{
				{"RetractNodesByScope", tc.nodeFence, func() error { return nw.RetractNodesByScope(ctx, nodeRetract) }},
				{"RetractNodes", tc.nodeFence, func() error { return nw.RetractNodes(ctx, nodeRetract, []map[string]any{{"uid": "a"}}) }},
				{"RetractNodesByRepoIDs", tc.nodeFence, func() error { return nw.RetractNodesByRepoIDs(ctx, nodeRepo, []string{"r"}) }},
				{"RetractNodesByRepoPaths", tc.nodeFence, func() error {
					return nw.RetractNodesByRepoPaths(ctx, nodeRepo, map[string][]string{"r": {".nvmrc"}})
				}},
				{"RetractEdges", tc.relFence, func() error { return ew.RetractEdges(ctx, edgeRetract) }},
				{"RetractEdgesBySourceIDs", tc.relFence, func() error { return ew.RetractEdgesBySourceIDs(ctx, edgeRetract, []string{"r"}) }},
				{"RetractEdgesByRepoIDs", tc.relFence, func() error { return ew.RetractEdgesByRepoIDs(ctx, edgeRepo, []string{"r"}) }},
				{"RetractEdgesByTargetRepoPaths", tc.relFence, func() error {
					return ew.RetractEdgesByTargetRepoPaths(ctx, edgeRepo, map[string][]string{"r": {".nvmrc"}})
				}},
				{"RetractNodeProperties", tc.propFence, func() error { return pw.RetractNodeProperties(ctx, propRetract) }},
				{"RetractNodePropertiesByIDs", tc.propFence, func() error { return pw.RetractNodePropertiesByIDs(ctx, propRetract, []string{"a"}) }},
			}
			for _, c := range calls {
				before := len(exec.executeCalls)
				if err := c.run(); err != nil {
					t.Fatalf("%s: %v", c.name, err)
				}
				if len(exec.executeCalls) == before {
					t.Fatalf("%s executed no statement", c.name)
				}
				cypher := exec.executeCalls[len(exec.executeCalls)-1].Cypher
				if !strings.Contains(cypher, c.fence) {
					t.Errorf("%s fence is not %q:\n%s", c.name, c.fence, cypher)
				}
				for _, banned := range tc.forbidInRetr {
					if strings.Contains(cypher, banned) {
						t.Errorf("%s retract contains %q:\n%s", c.name, banned, cypher)
					}
				}
			}
		})
	}
}
