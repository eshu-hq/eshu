// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestSecretsIAMScaleRowsExaminedCountsBitmapHeapRows proves the
// rows-examined helper handles both exact and lossy Bitmap Heap Scan
// plans over the partial index (#12614):
//   - exact bitmap: Bitmap Index Scan Actual Rows (15*2=30) already
//     counts the TIDs later filtered/rechecked on the heap
//     ((10+3+2)*2=30), so the result is max(30, 30) = 30 (no double count).
//   - lossy bitmap: extra non-matching heap tuples on lossy pages push
//     heap total ((10+3+20)*2=66) above index rows (15*2=30), so the
//     result is max(30, 66) = 66.
func TestSecretsIAMScaleRowsExaminedCountsBitmapHeapRows(t *testing.T) {
	cases := []struct {
		name    string
		recheck float64
		want    int64
	}{
		{name: "exact bitmap does not double count filtered rows", recheck: 2, want: 30},
		{name: "lossy bitmap counts extra recheck heap rows", recheck: 20, want: 66},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := secretsIAMScalePlan{
				Root: map[string]any{
					"Node Type":                     "Bitmap Heap Scan",
					"Actual Rows":                   float64(10),
					"Actual Loops":                  float64(2),
					"Rows Removed by Filter":        float64(3),
					"Rows Removed by Index Recheck": tc.recheck,
					"Plans": []any{
						map[string]any{
							"Node Type":    "Bitmap Index Scan",
							"Index Name":   postgres.SecretsIAMTrustChainExpansionIndexName,
							"Actual Rows":  float64(15),
							"Actual Loops": float64(2),
						},
					},
				},
				Text: "bitmap fixture",
			}
			if got := secretsIAMScaleRowsExamined(t, plan); got != tc.want {
				t.Fatalf("rows examined = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestSecretsIAMScaleLimitingNodeGatherWallTime proves the limiting
// node math converts a parallel child's worker-sum time back to wall
// time under Gather and Gather Merge (#12614), including when the
// Gather node itself is rescanned (Actual Loops > 1).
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

	// Rescanned Gather (loops=10, total=100ms -> 1000ms) over 4-worker
	// Parallel Seq Scan (loops=40, total=80ms -> parallel factor 40/10=4 ->
	// 800ms wall time): Seq Scan self is 800ms vs Gather self 200ms.
	rescanned := map[string]any{
		"Node Type":         "Gather",
		"Actual Total Time": float64(100),
		"Actual Loops":      float64(10),
		"Workers Launched":  float64(3),
		"Plans": []any{
			map[string]any{
				"Node Type":         "Parallel Seq Scan",
				"Relation Name":     "fact_records",
				"Actual Total Time": float64(80),
				"Actual Loops":      float64(40),
			},
		},
	}
	if got, want := secretsIAMScaleLimitingNode(rescanned), "Parallel Seq Scan on fact_records (self 800.000 ms)"; got != want {
		t.Fatalf("rescanned Gather: limiting node = %q, want %q", got, want)
	}
}

// TestSecretsIAMScaleAnchorsCoverAllArrays proves every one of the
// seven anchor arrays the expansion statement binds ($1-$7) is
// non-empty in the scaled proof (#12614), so all 14 OR arms are
// evaluated on each non-matching active index row instead of the
// policy, KV, and GCP arms short-circuiting on empty arrays. The policy
// and KV values are the seeded vault join keys, so those arms also match
// rows; the GCP values are non-matching sentinels because no fixture row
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
