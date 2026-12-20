// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	reducerfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
)

type delegatedResourceLookup struct {
	resources []reducerfinding.ResolvedResource
}

func (l delegatedResourceLookup) ResolveResources(_ context.Context, query reducerfinding.ResourceQuery) ([]reducerfinding.ResolvedResource, error) {
	var out []reducerfinding.ResolvedResource
	for _, r := range l.resources {
		if r.AccountID == query.AccountID {
			out = append(out, r)
		}
	}
	return out, nil
}

// TestDelegatedAdminEndToEndCoalesceRetractAndReplayIdempotence exercises the
// full reducer Handler + production GraphWriter path for delegated-admin
// findings: admin+member coalescing to one UID, either scope retracting to
// downgrade instead of delete, empty admin generation retracting its member
// findings via f.scope_ids even though accountIDs only carries the admin
// account, and replay idempotence across reversed pass order.
func TestDelegatedAdminEndToEndCoalesceRetractAndReplayIdempotence(t *testing.T) {
	t.Parallel()

	const (
		adminAcct   = "111111111111"
		memberAcct  = "222222222222"
		adminScope  = "aws:111111111111:us-east-1:guardduty"
		memberScope = "aws:222222222222:us-east-1:guardduty"
		memberARN   = "arn:aws:ec2:us-east-1:222222222222:instance/i-member"
		memberResID = "aws:222222222222:us-east-1:aws_ec2_instance:i-member"
	)

	makeFinding := func(factID, scopeID, genID, acct, findingID, dedupKey string) facts.Envelope {
		return facts.Envelope{
			FactID: factID, FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID,
			Payload: map[string]any{
				"provider": "aws", "source_service": "guardduty",
				"account_id": acct, "region": "us-east-1",
				"finding_id": findingID, "dedup_key": dedupKey,
				"finding_type": "Recon:EC2/Portscan", "severity_label": "HIGH",
				"record_state": "ACTIVE",
				"affected_resources": []map[string]any{
					{"resource_type": "aws_ec2_instance", "resource_arn": memberARN, "resource_id": "i-member"},
				},
			},
		}
	}

	lookup := delegatedResourceLookup{
		resources: []reducerfinding.ResolvedResource{
			{
				UID: memberResID, ARN: memberARN, ResourceID: "i-member",
				ResourceType: "aws_ec2_instance", AccountID: memberAcct,
				ScopeID: "aws:222222222222:us-east-1",
			},
		},
	}

	runPass := func(t *testing.T, writer *GraphWriter, scopeID, genID string, envs ...facts.Envelope) {
		t.Helper()
		h := reducerfinding.Handler{
			FactLoader:             sliceFactLoader(envs),
			ResourceLookup:         lookup,
			GraphWriter:            writer,
			DelegatedAdminAccounts: map[string]struct{}{adminAcct: {}},
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-" + scopeID + "-" + genID,
			Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID:      scopeID,
			GenerationID: genID,
		}); err != nil {
			t.Fatalf("Handle(%s, %s) error = %v", scopeID, genID, err)
		}
	}

	sharedUID := reducerfinding.ComputeUID(memberScope, memberAcct, "us-east-1", "dk-shared")
	adminOnlyUID := reducerfinding.ComputeUID(adminScope, memberAcct, "us-east-1", "dk-admin-only")

	store := newStatefulMemoryFindingStore()
	writer := NewGraphWriter(store, store, 10)

	// 1. Admin emits shared + admin-only member findings; member emits shared finding.
	runPass(t, writer, adminScope, "gen-a1",
		makeFinding("f-a-shared", adminScope, "gen-a1", memberAcct, "gd-shared", "dk-shared"),
		makeFinding("f-a-only", adminScope, "gen-a1", memberAcct, "gd-only", "dk-admin-only"),
	)
	runPass(t, writer, memberScope, "gen-m1",
		makeFinding("f-m-shared", memberScope, "gen-m1", memberAcct, "gd-shared", "dk-shared"),
	)

	sharedNode, ok := store.nodes[sharedUID]
	if !ok {
		t.Fatalf("missing coalesced shared node %s", sharedUID)
	}
	if gotScopes := sharedNode["scope_ids"].([]string); !slices.Equal(gotScopes, []string{adminScope, memberScope}) {
		t.Fatalf("coalesced scope_ids = %v, want [%s %s]", gotScopes, adminScope, memberScope)
	}
	if _, ok := store.nodes[adminOnlyUID]; !ok {
		t.Fatalf("missing admin-only member node %s", adminOnlyUID)
	}

	// 2. Empty admin generation retracts admin's member contributions via f.scope_ids:
	//    shared downgrades to memberScope only, adminOnly deletes.
	runPass(t, writer, adminScope, "gen-a2")
	if _, exists := store.nodes[adminOnlyUID]; exists {
		t.Fatalf("admin-only member finding %s survived empty admin generation", adminOnlyUID)
	}
	sharedAfterAdminRetract, ok := store.nodes[sharedUID]
	if !ok {
		t.Fatalf("shared finding %s deleted when member scope still active", sharedUID)
	}
	if gotScopes := sharedAfterAdminRetract["scope_ids"].([]string); !slices.Equal(gotScopes, []string{memberScope}) {
		t.Fatalf("after admin retract scope_ids = %v, want [%s]", gotScopes, memberScope)
	}

	// 3. Re-emit admin contribution, then retract member scope -> shared downgrades to adminScope!
	runPass(t, writer, adminScope, "gen-a3",
		makeFinding("f-a-shared-3", adminScope, "gen-a3", memberAcct, "gd-shared", "dk-shared"),
	)
	runPass(t, writer, memberScope, "gen-m2")
	sharedAfterMemberRetract, ok := store.nodes[sharedUID]
	if !ok {
		t.Fatalf("shared finding %s deleted when admin scope still active", sharedUID)
	}
	if gotScopes := sharedAfterMemberRetract["scope_ids"].([]string); !slices.Equal(gotScopes, []string{adminScope}) {
		t.Fatalf("after member retract scope_ids = %v, want [%s]", gotScopes, adminScope)
	}

	// 4. Replay idempotence: replaying admin+member in both orders yields identical state.
	replay := func(memberFirst bool) map[string][]string {
		s := newStatefulMemoryFindingStore()
		w := NewGraphWriter(s, s, 10)
		aEnv := makeFinding("f-a", adminScope, "gen-r1", memberAcct, "gd-shared", "dk-shared")
		mEnv := makeFinding("f-m", memberScope, "gen-r1", memberAcct, "gd-shared", "dk-shared")
		if memberFirst {
			runPass(t, w, memberScope, "gen-r1", mEnv)
			runPass(t, w, adminScope, "gen-r1", aEnv)
		} else {
			runPass(t, w, adminScope, "gen-r1", aEnv)
			runPass(t, w, memberScope, "gen-r1", mEnv)
		}
		// Replay both a second time.
		runPass(t, w, adminScope, "gen-r1", aEnv)
		runPass(t, w, memberScope, "gen-r1", mEnv)
		snap := make(map[string][]string, len(s.nodes))
		for uid, row := range s.nodes {
			snap[uid] = slices.Clone(row["scope_ids"].([]string))
		}
		return snap
	}
	snapAdminFirst := replay(false)
	snapMemberFirst := replay(true)
	if len(snapAdminFirst) != 1 || len(snapMemberFirst) != 1 {
		t.Fatalf("replay node counts: adminFirst=%d memberFirst=%d, want 1 each", len(snapAdminFirst), len(snapMemberFirst))
	}
	if !slices.Equal(snapAdminFirst[sharedUID], snapMemberFirst[sharedUID]) ||
		!slices.Equal(snapAdminFirst[sharedUID], []string{adminScope, memberScope}) {
		t.Fatalf("replay mismatch: adminFirst=%v memberFirst=%v", snapAdminFirst, snapMemberFirst)
	}
}
