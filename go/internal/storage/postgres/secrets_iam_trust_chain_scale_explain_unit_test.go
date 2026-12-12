// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "testing"

// TestSecretsIAMScaleRowsExaminedCountsBitmapHeapRows proves the
// rows-examined sum includes the Rows Removed by Filter and Rows
// Removed by Index Recheck that PostgreSQL reports on the Bitmap
// Heap Scan wrapping the partial-index Bitmap Index Scan (#12614).
// Those counters never appear on the Bitmap Index Scan node itself,
// so counting only the node that carries Index Name undercounts a
// bitmap plan. Both nodes run 2 loops, and every counter is a
// per-loop average: index rows 15*2 plus heap removed (3+2)*2 is 40.
func TestSecretsIAMScaleRowsExaminedCountsBitmapHeapRows(t *testing.T) {
	plan := secretsIAMScalePlan{
		Root: map[string]any{
			"Node Type":                     "Bitmap Heap Scan",
			"Actual Rows":                   float64(10),
			"Actual Loops":                  float64(2),
			"Rows Removed by Filter":        float64(3),
			"Rows Removed by Index Recheck": float64(2),
			"Plans": []any{
				map[string]any{
					"Node Type":    "Bitmap Index Scan",
					"Index Name":   secretsIAMTrustChainExpansionIndexName,
					"Actual Rows":  float64(15),
					"Actual Loops": float64(2),
				},
			},
		},
		Text: "bitmap fixture",
	}
	if got, want := secretsIAMScaleRowsExamined(t, plan), int64(40); got != want {
		t.Fatalf("rows examined = %d, want %d (bitmap heap filter/recheck rows must count)", got, want)
	}
}

// TestSecretsIAMScaleLimitingNodeGatherWallTime proves the limiting
// node math converts a parallel child's worker-sum time back to wall
// time under Gather and Gather Merge (#12614). The child runs
// 1+3 workers (Actual Loops 4) at 20ms per loop, a worker-sum of
// 80ms, while the Gather wall time is 100ms: in wall terms the
// Gather self time is 100-20=80ms and the child self time is 20ms,
// so the Gather node itself is limiting. Worker-sum math instead
// clamps the Gather self time toward 0 and blames the child.
func TestSecretsIAMScaleLimitingNodeGatherWallTime(t *testing.T) {
	for _, gatherType := range []string{"Gather", "Gather Merge"} {
		root := map[string]any{
			"Node Type":         gatherType,
			"Actual Total Time": float64(100),
			"Actual Loops":      float64(1),
			"Workers Launched":  float64(3),
			"Plans": []any{
				map[string]any{
					"Node Type":         "Parallel Index Scan",
					"Relation Name":     "fact_records",
					"Actual Total Time": float64(20),
					"Actual Loops":      float64(4),
				},
			},
		}
		got := secretsIAMScaleLimitingNode(root)
		if want := gatherType + " (self 80.000 ms)"; got != want {
			t.Fatalf("%s: limiting node = %q, want %q (wall-time self, not worker-sum)", gatherType, got, want)
		}
	}
}

// TestSecretsIAMScaleAnchorsCoverAllArrays proves every one of the
// seven anchor arrays the expansion statement binds ($1-$7) is
// non-empty in the scaled proof (#12614), so all 14 OR arms are
// evaluated per row instead of the policy, KV, and GCP arms
// short-circuiting on empty arrays. The policy and KV values are
// the seeded vault join keys, so those arms also match rows; the
// GCP values are non-matching sentinels because no fixture row
// carries a GCP anchor field.
func TestSecretsIAMScaleAnchorsCoverAllArrays(t *testing.T) {
	anchors := secretsIAMScaleAnchors()
	sets := []struct {
		name string
		set  stringSet
		want int
	}{
		{"serviceAccountJoinKeys", anchors.serviceAccountJoinKeys, secretsIAMScaleSAKeys},
		{"roleARNs", anchors.roleARNs, secretsIAMScaleRoleARNs},
		{"webIdentitySubjectFingerprints", anchors.webIdentitySubjectFingerprints, secretsIAMScaleSubjects},
		{"vaultPolicyJoinKeys", anchors.vaultPolicyJoinKeys, secretsIAMScaleVaultRoles},
		{"vaultKVPathFingerprints", anchors.vaultKVPathFingerprints, 2},
		{"gcpPrincipalFingerprints", anchors.gcpPrincipalFingerprints, 4},
		{"gcpServiceAccountEmailDigests", anchors.gcpServiceAccountEmailDigests, 4},
	}
	for _, tc := range sets {
		if got := len(tc.set); got != tc.want {
			t.Errorf("anchors.%s has %d values, want %d (non-empty for every bound array)", tc.name, got, tc.want)
		}
	}
	if _, ok := anchors.vaultPolicyJoinKeys["sha256:pol-0"]; !ok {
		t.Errorf("vaultPolicyJoinKeys missing seeded sha256:pol-0: %v", anchors.vaultPolicyJoinKeys.values())
	}
	if _, ok := anchors.vaultKVPathFingerprints["sha256:kv-0"]; !ok {
		t.Errorf("vaultKVPathFingerprints missing seeded sha256:kv-0: %v", anchors.vaultKVPathFingerprints.values())
	}
}
