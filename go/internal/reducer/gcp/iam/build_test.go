// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func policyFact(id string, token int64, payload map[string]any) facts.Envelope {
	return envelope(cloud.GCPIAMPolicyObservationFactKind, id, "gen-2", token, payload)
}

func tombstoneFact(id string, token int64, payload map[string]any) facts.Envelope {
	env := policyFact(id, token, payload)
	env.IsTombstone = true
	return env
}

// TestBuildWriteQuarantineAloneBlocksSnapshot proves a quarantined fact, with
// no skip or warning beside it, keeps the write from pruning.
func TestBuildWriteQuarantineAloneBlocksSnapshot(t *testing.T) {
	t.Parallel()
	missingRole := observation("roles/viewer", "")
	delete(missingRole, "role")
	out, err := buildWrite([]facts.Envelope{
		policyFact("bad", 1, missingRole),
		policyFact("good", 1, observation("roles/owner", "")),
	}, scope, "gen-2")
	if err != nil {
		t.Fatalf("buildWrite: %v", err)
	}
	if len(out.quarantined) != 1 || out.skipped != 0 || len(out.write.Bindings) != 1 {
		t.Fatalf("built = %+v, want one quarantined and one binding", out)
	}
	if out.write.Snapshot != nil {
		t.Fatalf("snapshot = %+v, want nil after a quarantined fact", out.write.Snapshot)
	}
}

// TestBuildWriteDuplicateKeyKeepsWinner proves the greater fence wins a
// duplicate key, then the greater fact id, in either fact order.
func TestBuildWriteDuplicateKeyKeepsWinner(t *testing.T) {
	t.Parallel()
	payload := observation("roles/viewer", "")
	for _, tc := range []struct {
		name          string
		first, second facts.Envelope
		wantFactID    string
		wantToken     int64
	}{
		{"later higher fence beats greater fact id", policyFact("z", 1, payload), policyFact("a", 2, payload), "a", 2},
		{"later lower fence loses despite greater fact id", policyFact("a", 2, payload), policyFact("z", 1, payload), "a", 2},
		{"equal fence, later greater fact id wins", policyFact("a", 1, payload), policyFact("z", 1, payload), "z", 1},
		{"equal fence, later lesser fact id loses", policyFact("z", 1, payload), policyFact("a", 1, payload), "z", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := buildWrite([]facts.Envelope{tc.first, tc.second}, scope, "gen-2")
			if err != nil {
				t.Fatalf("buildWrite: %v", err)
			}
			if len(out.write.Bindings) != 1 {
				t.Fatalf("bindings = %+v, want one", out.write.Bindings)
			}
			got := out.write.Bindings[0]
			if got.FactID != tc.wantFactID || got.Token != tc.wantToken {
				t.Fatalf("winner = %s token %d, want %s token %d", got.FactID, got.Token, tc.wantFactID, tc.wantToken)
			}
		})
	}
}

// TestBuildWriteDuplicateTombstoneKeepsHighestFence proves repeated
// tombstones of one key delete under the greatest fence in either order.
func TestBuildWriteDuplicateTombstoneKeepsHighestFence(t *testing.T) {
	t.Parallel()
	payload := observation("roles/viewer", "")
	low, high := tombstoneFact("low", 1, payload), tombstoneFact("high", 2, payload)
	for name, envelopes := range map[string][]facts.Envelope{
		"ascending":  {low, high},
		"descending": {high, low},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := buildWrite(envelopes, scope, "gen-2")
			if err != nil {
				t.Fatalf("buildWrite: %v", err)
			}
			if len(out.write.Deletions) != 1 || out.write.Deletions[0].Token != 2 {
				t.Fatalf("deletions = %+v, want one under token 2", out.write.Deletions)
			}
		})
	}
}

// TestBuildWriteOrdersRowsByBindingKey proves bindings and deletions leave
// buildWrite in ascending key order.
func TestBuildWriteOrdersRowsByBindingKey(t *testing.T) {
	t.Parallel()
	var envelopes []facts.Envelope
	for _, role := range []string{"roles/a", "roles/b", "roles/c", "roles/d"} {
		envelopes = append(envelopes,
			policyFact("live "+role, 1, observation(role, "")),
			tombstoneFact("gone "+role, 1, observation(role, "fp:gone")),
		)
	}
	out, err := buildWrite(envelopes, scope, "gen-2")
	if err != nil {
		t.Fatalf("buildWrite: %v", err)
	}
	var bindingKeys, deletionKeys []string
	for _, b := range out.write.Bindings {
		bindingKeys = append(bindingKeys, b.BindingKey)
	}
	for _, d := range out.write.Deletions {
		deletionKeys = append(deletionKeys, d.BindingKey)
	}
	if len(bindingKeys) != 4 || !slices.IsSorted(bindingKeys) {
		t.Fatalf("binding keys = %v, want 4 ascending", bindingKeys)
	}
	if len(deletionKeys) != 4 || !slices.IsSorted(deletionKeys) {
		t.Fatalf("deletion keys = %v, want 4 ascending", deletionKeys)
	}
}

// TestDecodeBindingOrdersMembersByFingerprint proves a binding's members do
// not depend on the order the collector listed them in.
func TestDecodeBindingOrdersMembersByFingerprint(t *testing.T) {
	t.Parallel()
	payload := observation("roles/viewer", "")
	var members []any
	for _, fp := range []string{"fp:b", "fp:c", "fp:a"} {
		members = append(members, map[string]any{"member_class": "service_account", "member_fingerprint": fp})
	}
	payload["members"] = members
	b, _, ok, err := decodeBinding(policyFact("f1", 1, payload))
	if err != nil || !ok {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
	var got []string
	for _, m := range b.Members {
		got = append(got, m.MemberFingerprint)
	}
	if want := []string{"fp:a", "fp:b", "fp:c"}; !slices.Equal(got, want) {
		t.Fatalf("members = %v, want %v", got, want)
	}
}

// TestDecodeBindingRejects proves ok is false for a payload that fails to
// decode and for each identity field that is blank on its own.
func TestDecodeBindingRejects(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"full_resource_name", "asset_type", "role"} {
		t.Run("blank "+field, func(t *testing.T) {
			t.Parallel()
			payload := observation("roles/viewer", "")
			payload[field] = "  "
			_, _, ok, err := decodeBinding(policyFact("f1", 1, payload))
			if err != nil || ok {
				t.Fatalf("ok = %v, err = %v, want a skipped observation", ok, err)
			}
		})
	}
	t.Run("missing role", func(t *testing.T) {
		t.Parallel()
		payload := observation("roles/viewer", "")
		delete(payload, "role")
		_, _, ok, err := decodeBinding(policyFact("f1", 1, payload))
		if err == nil || ok {
			t.Fatalf("ok = %v, err = %v, want a decode error and ok false", ok, err)
		}
	})
}
