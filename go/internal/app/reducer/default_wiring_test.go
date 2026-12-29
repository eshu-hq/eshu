// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"reflect"
	"strings"
	"testing"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/sweep/orphan"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	relationshipretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/relationships"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

type defaultWiringCase struct {
	name            string
	defaultValue    any
	productionValue any
	override        defaultWiringOverride
}

type defaultWiringOverride struct {
	reason string
	assert func(t *testing.T, defaultValue, productionValue any)
}

func TestProductionWiringConsumesCapabilityDefaults(t *testing.T) {
	graphOrphanSweepCfg := appgraph.LoadOrphanSweepConfig(func(string) string { return "" })
	generationRetentionCfg := maintenance.LoadGenerationRetentionConfig(func(string) string { return "" })

	assertDefaultWiring(t, []defaultWiringCase{
		{
			name:            "graph orphan sweep labels",
			defaultValue:    orphanSweepLabelStrings(orphan.DefaultOrphanSweepLabels()),
			productionValue: graphOrphanSweepCfg.Runner.Policy.Labels,
		},
		{
			name:            "generation retention policy",
			defaultValue:    reducerGenerationRetentionPolicy(generation.DefaultGenerationRetentionPolicy()),
			productionValue: generationRetentionCfg.Runner.Policy,
			override: defaultWiringOverride{
				reason: "the relationship sweep (#10823) and search-index PK reindex (#11944 Stage 2) are " +
					"reducer settings outside generation.GenerationRetentionPolicy: relationship sweep is on by " +
					"default with relationshipretention.DefaultRowCap, and search-index PK reindex defaults to " +
					"disabled with indexretention.DefaultReindex* bounds",
				assert: assertGenerationRetentionPolicyOverridesMatchLeafDefaults,
			},
		},
	})
}

// assertGenerationRetentionPolicyOverridesMatchLeafDefaults accepts a
// production policy that equals the storage capability default except for the
// relationship sweep row cap (#10823) and search-index PK reindex defaults
// (#11944 Stage 2), each matching its owning storage leaf constants.
func assertGenerationRetentionPolicyOverridesMatchLeafDefaults(t *testing.T, defaultValue, productionValue any) {
	t.Helper()
	want, ok := defaultValue.(retention.Policy)
	if !ok {
		t.Fatalf("default value is %T, want retention.Policy", defaultValue)
	}
	want.RelationshipRetentionSweepEnabled = true
	want.RelationshipRetentionRowCap = relationshipretention.DefaultRowCap
	want.SearchIndexReindexEnabled = false
	want.SearchIndexReindexTimeout = indexretention.DefaultReindexTimeout
	want.SearchIndexReindexCooldown = indexretention.DefaultReindexCooldown
	want.SearchIndexReindexMinIndexBytes = indexretention.DefaultReindexMinIndexBytes
	want.SearchIndexReindexMinIndexBytesPerRow = indexretention.DefaultReindexMinIndexBytesPerRow
	want.SearchIndexReindexMaxIndexBytes = indexretention.DefaultReindexMaxIndexBytes
	if !reflect.DeepEqual(want, productionValue) {
		t.Fatalf("production policy differs from the capability and leaf defaults\n  want: %#v\n  got:  %#v",
			want, productionValue)
	}
}

func assertDefaultWiring(t *testing.T, cases []defaultWiringCase) {
	t.Helper()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if reflect.DeepEqual(tc.defaultValue, tc.productionValue) {
				if strings.TrimSpace(tc.override.reason) != "" || tc.override.assert != nil {
					t.Fatalf("%s declares an intentional override, but production equals the default", tc.name)
				}
				return
			}
			if strings.TrimSpace(tc.override.reason) == "" || tc.override.assert == nil {
				t.Fatalf("%s production wiring drifted from capability default without an explicit tested override\n  default: %#v\n  production: %#v",
					tc.name, tc.defaultValue, tc.productionValue)
			}
			tc.override.assert(t, tc.defaultValue, tc.productionValue)
		})
	}
}

func orphanSweepLabelStrings(labels []orphan.OrphanSweepLabel) []string {
	values := make([]string, 0, len(labels))
	for _, label := range labels {
		values = append(values, string(label))
	}
	return values
}

func reducerGenerationRetentionPolicy(policy generation.GenerationRetentionPolicy) retention.Policy {
	return retention.Policy{
		MinSupersededGenerations:          policy.MinSupersededGenerations,
		VulnIntelMinSupersededGenerations: policy.VulnIntelMinSupersededGenerations,
		MaxSupersededAge:                  policy.MaxSupersededAge,
		DeactivatedMaxSupersededAge:       policy.DeactivatedMaxSupersededAge,
		FailedMaxAge:                      policy.FailedMaxAge,
		HardMaxSupersededAge:              policy.HardMaxSupersededAge,
		BatchGenerationLimit:              policy.BatchGenerationLimit,
		BatchRowLimit:                     policy.BatchRowLimit,
		PolicyScope:                       policy.PolicyScope,
		PolicyRevision:                    policy.PolicyRevision,
	}
}
