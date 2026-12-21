// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func testAlertIntents(scopeID, generationID string, lookup projectorintent.FactLookup) []projectorintent.ReducerIntent {
	return BuildSecurityAlertReconciliationReducerIntents(
		scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorSecurityAlert},
		scope.ScopeGeneration{ScopeID: scopeID, GenerationID: generationID},
		lookup,
	)
}

func TestBuildSecurityAlertReconciliationReducerIntentsPartitionsOrgWideGeneration(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "security-alert:github-org:example-org"
		generationID = "security_alert:gen-org-1"
		repoCount    = 35
		alertsPerRep = 20
	)
	envelopes := make([]facts.Envelope, 0, repoCount*alertsPerRep+1)
	for r := 0; r < repoCount; r++ {
		repoID := fmt.Sprintf("security-alert:github:example-org/service-%03d", r)
		for a := 0; a < alertsPerRep; a++ {
			envelopes = append(envelopes, facts.Envelope{
				FactID:        fmt.Sprintf("alert-%03d-%03d", r, a),
				ScopeID:       scopeID,
				GenerationID:  generationID,
				FactKind:      facts.SecurityAlertRepositoryAlertFactKind,
				SchemaVersion: facts.SecurityAlertSchemaVersionV1,
				SourceRef:     facts.Ref{SourceSystem: "security_alert"},
				Payload: map[string]any{
					"provider":              "github_dependabot",
					"repository_id":         repoID,
					"repository_name":       fmt.Sprintf("example-org/service-%03d", r),
					"provider_alert_number": int64(a + 1),
					"package_id":            "npm://registry.npmjs.org/example-pkg",
				},
			})
		}
	}
	// Include one malformed alert missing repository_id; it must be assigned to
	// exactly one partition (partition 0) so quarantine never drops or duplicates it.
	envelopes = append(envelopes, facts.Envelope{
		FactID:        "alert-malformed-no-repo",
		ScopeID:       scopeID,
		GenerationID:  generationID,
		FactKind:      facts.SecurityAlertRepositoryAlertFactKind,
		SchemaVersion: facts.SecurityAlertSchemaVersionV1,
		SourceRef:     facts.Ref{SourceSystem: "security_alert"},
		Payload: map[string]any{
			"provider": "github_dependabot",
		},
	})

	lookup := projectorintent.NewFactLookup(envelopes)
	intents := testAlertIntents(scopeID, generationID, lookup)
	if len(intents) < 2 {
		t.Fatalf("len(intents) = %d, want multiple bounded partitions for %d alerts across %d repos", len(intents), repoCount*alertsPerRep, repoCount)
	}

	// Deterministic across repeated builds.
	second := testAlertIntents(scopeID, generationID, lookup)
	if len(second) != len(intents) {
		t.Fatalf("second build len = %d, want %d", len(second), len(intents))
	}

	seenEntityKeys := make(map[string]struct{}, len(intents))
	seenRepos := make(map[string]int, repoCount)
	unscopedOwners := 0
	for i, intent := range intents {
		if intent.Domain != reducer.DomainSecurityAlertReconciliation {
			t.Fatalf("intent[%d].Domain = %q, want %q", i, intent.Domain, reducer.DomainSecurityAlertReconciliation)
		}
		if intent.ScopeID != scopeID || intent.GenerationID != generationID {
			t.Fatalf("intent[%d] scope/gen = %q/%q, want %q/%q", i, intent.ScopeID, intent.GenerationID, scopeID, generationID)
		}
		if !strings.HasPrefix(intent.EntityKey, "security_alert_reconciliation:"+scopeID+":part:") {
			t.Fatalf("intent[%d].EntityKey = %q, want partitioned entity key with :part: suffix", i, intent.EntityKey)
		}
		if strings.Contains(intent.EntityKey, "service-") {
			t.Fatalf("intent[%d].EntityKey = %q, must not leak raw repository names", i, intent.EntityKey)
		}
		if _, dup := seenEntityKeys[intent.EntityKey]; dup {
			t.Fatalf("duplicate EntityKey %q across partitions", intent.EntityKey)
		}
		seenEntityKeys[intent.EntityKey] = struct{}{}
		if intent.EntityKey != second[i].EntityKey || intent.FactID != second[i].FactID {
			t.Fatalf("partition %d non-deterministic: (%q,%q) vs (%q,%q)", i, intent.EntityKey, intent.FactID, second[i].EntityKey, second[i].FactID)
		}
		if got, _ := intent.Payload["partition_index"].(int); got != i {
			t.Fatalf("intent[%d] partition_index = %v, want %d", i, intent.Payload["partition_index"], i)
		}
		if got, _ := intent.Payload["partition_count"].(int); got != len(intents) {
			t.Fatalf("intent[%d] partition_count = %v, want %d", i, intent.Payload["partition_count"], len(intents))
		}
		repoIDs, _ := intent.Payload["partition_repository_ids"].([]string)
		if len(repoIDs) == 0 || len(repoIDs) > SecurityAlertReconciliationMaxRepositoriesPerPartition {
			t.Fatalf("intent[%d] partition_repository_ids len = %d, want 1..%d", i, len(repoIDs), SecurityAlertReconciliationMaxRepositoriesPerPartition)
		}
		if !slices.IsSorted(repoIDs) {
			t.Fatalf("intent[%d] partition_repository_ids = %v, want sorted", i, repoIDs)
		}
		for _, repoID := range repoIDs {
			seenRepos[repoID]++
		}
		if includeUnscoped, _ := intent.Payload["include_unscoped_alerts"].(bool); includeUnscoped {
			unscopedOwners++
		}
	}
	if len(seenRepos) != repoCount {
		t.Fatalf("covered distinct repos = %d, want %d", len(seenRepos), repoCount)
	}
	for repoID, count := range seenRepos {
		if count != 1 {
			t.Fatalf("repo %q assigned to %d partitions, want exactly 1", repoID, count)
		}
	}
	if unscopedOwners != 1 {
		t.Fatalf("unscoped alert owner partitions = %d, want 1", unscopedOwners)
	}
}

func TestBuildSecurityAlertReconciliationReducerIntentsKeepsSingleIntentForSingleRepoAndPackageScopes(t *testing.T) {
	t.Parallel()

	t.Run("single repository scope keeps legacy unpartitioned intent", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github:example-org/solo"
		envelopes := make([]facts.Envelope, 0, 300)
		for i := 0; i < 300; i++ {
			envelopes = append(envelopes, facts.Envelope{
				FactID:   fmt.Sprintf("solo-alert-%d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload: map[string]any{
					"repository_id": scopeID,
				},
			})
		}
		intents := testAlertIntents(scopeID, "gen-solo", projectorintent.NewFactLookup(envelopes))
		if len(intents) != 1 {
			t.Fatalf("len(intents) = %d, want 1 for single-repo scope", len(intents))
		}
		if got, want := intents[0].EntityKey, "security_alert_reconciliation:"+scopeID; got != want {
			t.Fatalf("EntityKey = %q, want %q", got, want)
		}
		if len(intents[0].Payload) != 0 {
			t.Fatalf("Payload = %#v, want empty for unpartitioned single-repo intent", intents[0].Payload)
		}
	})

	t.Run("package registry scope keeps legacy unpartitioned intent", func(t *testing.T) {
		t.Parallel()
		const scopeID = "npm://registry.npmjs.org/example-pkg"
		intents := testAlertIntents(scopeID, "gen-pkg", projectorintent.NewFactLookup([]facts.Envelope{{
			FactID:        "pkg-1",
			FactKind:      chain.PackageRegistryPackageFactKind,
			CollectorKind: "package_registry",
		}}))
		if len(intents) != 1 {
			t.Fatalf("len(intents) = %d, want 1", len(intents))
		}
		if got, want := intents[0].EntityKey, "security_alert_reconciliation:"+scopeID; got != want {
			t.Fatalf("EntityKey = %q, want %q", got, want)
		}
	})

	t.Run("scanning coverage only generation emits unpartitioned reconciliation intent", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github-org:example-org"
		intents := testAlertIntents(scopeID, "gen-cov-only", projectorintent.NewFactLookup([]facts.Envelope{{
			FactID:        "cov-1",
			FactKind:      facts.SecurityAlertScanningCoverageFactKind,
			CollectorKind: "security_alert",
			Payload: map[string]any{
				"alert_kind":                "code_scanning",
				"provider":                  "github_code_scanning",
				"collection_coverage_state": "complete",
				"collection_truncated":      false,
				"alert_count":               0,
			},
		}}))
		if len(intents) != 1 {
			t.Fatalf("len(intents) = %d, want 1 for coverage-only generation", len(intents))
		}
		if intents[0].Domain != reducer.DomainSecurityAlertReconciliation {
			t.Fatalf("Domain = %q, want %q", intents[0].Domain, reducer.DomainSecurityAlertReconciliation)
		}
		if got, want := intents[0].EntityKey, "security_alert_reconciliation:"+scopeID; got != want {
			t.Fatalf("EntityKey = %q, want %q", got, want)
		}
		if got, want := intents[0].Reason, "provider scanning alert evidence observed"; got != want {
			t.Fatalf("Reason = %q, want %q", got, want)
		}
		if len(intents[0].Payload) != 0 {
			t.Fatalf("Payload = %#v, want empty unpartitioned payload", intents[0].Payload)
		}
	})

	t.Run("non-string numeric repository_id is assigned to a partition consistently with handler PayloadStr", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github-org:example-org"
		envelopes := make([]facts.Envelope, 0, 26)
		for i := 0; i < 24; i++ {
			envelopes = append(envelopes, facts.Envelope{
				FactID:   fmt.Sprintf("alert-str-%d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload: map[string]any{
					"repository_id": fmt.Sprintf("repository:r_%02d", i),
				},
			})
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID:   "alert-numeric-repo",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"repository_id": 12345,
			},
		})
		intents := testAlertIntents(scopeID, "gen-mixed", projectorintent.NewFactLookup(envelopes))
		if len(intents) < 2 {
			t.Fatalf("len(intents) = %d, want >= 2 partitions", len(intents))
		}
		foundNumeric := false
		for _, intent := range intents {
			repoIDs, _ := intent.Payload["partition_repository_ids"].([]string)
			if slices.Contains(repoIDs, "12345") {
				foundNumeric = true
			}
		}
		if !foundNumeric {
			t.Fatalf("numeric repository_id %q was dropped from partition_repository_ids across %d partitions", "12345", len(intents))
		}
	})

	t.Run("unscoped leading alert and nil repository_id do not stop scanning or drop scoped buckets", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github-org:example-org"
		envelopes := []facts.Envelope{
			{
				FactID:   "alert-leading-unscoped",
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"provider": "github_dependabot"},
			},
			{
				FactID:   "alert-nil-repo",
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": nil},
			},
		}
		for i := 0; i < SecurityAlertReconciliationMaxRepositoriesPerPartition+1; i++ {
			envelopes = append(envelopes, facts.Envelope{
				FactID:   fmt.Sprintf("alert-r-%02d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": fmt.Sprintf("repository:r_%02d", i)},
			})
		}
		intents := testAlertIntents(scopeID, "gen-leading-unscoped", projectorintent.NewFactLookup(envelopes))
		if len(intents) != 2 {
			t.Fatalf("len(intents) = %d, want 2 (10 repos + 1 repo)", len(intents))
		}
		p0Repos, _ := intents[0].Payload["partition_repository_ids"].([]string)
		p1Repos, _ := intents[1].Payload["partition_repository_ids"].([]string)
		if len(p0Repos) != SecurityAlertReconciliationMaxRepositoriesPerPartition || len(p1Repos) != 1 {
			t.Fatalf("partition repo counts = (%d, %d), want (%d, 1)", len(p0Repos), len(p1Repos), SecurityAlertReconciliationMaxRepositoriesPerPartition)
		}
	})

	t.Run("exact partition threshold boundaries for repo count and alert count", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github-org:example-org"

		// Exactly MaxRepositoriesPerPartition (10) repos with 1 alert each stays unpartitioned.
		tenRepoEnvs := make([]facts.Envelope, 0, SecurityAlertReconciliationMaxRepositoriesPerPartition)
		for i := 0; i < SecurityAlertReconciliationMaxRepositoriesPerPartition; i++ {
			tenRepoEnvs = append(tenRepoEnvs, facts.Envelope{
				FactID:   fmt.Sprintf("ten-r-%02d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": fmt.Sprintf("repository:r_%02d", i)},
			})
		}
		if got := testAlertIntents(scopeID, "gen-10-repos", projectorintent.NewFactLookup(tenRepoEnvs)); len(got) != 1 {
			t.Fatalf("10 repos len(intents) = %d, want 1", len(got))
		}

		// Exactly MaxAlertsPerPartition (250) alerts across 2 repos stays unpartitioned.
		exact250 := make([]facts.Envelope, 0, SecurityAlertReconciliationMaxAlertsPerPartition)
		for i := 0; i < SecurityAlertReconciliationMaxAlertsPerPartition; i++ {
			repo := "repository:r_a"
			if i >= 125 {
				repo = "repository:r_b"
			}
			exact250 = append(exact250, facts.Envelope{
				FactID:   fmt.Sprintf("a250-%03d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": repo},
			})
		}
		if got := testAlertIntents(scopeID, "gen-250-alerts", projectorintent.NewFactLookup(exact250)); len(got) != 1 {
			t.Fatalf("250 alerts across 2 repos len(intents) = %d, want 1", len(got))
		}

		// 3 repos with 125 + 125 + 1 = 251 alerts packs r_a+r_b (250) in partition 0 and r_c (1) in partition 1.
		split251 := append(append([]facts.Envelope(nil), exact250...), facts.Envelope{
			FactID:   "a251-c",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload:  map[string]any{"repository_id": "repository:r_c"},
		})
		intents := testAlertIntents(scopeID, "gen-251-alerts", projectorintent.NewFactLookup(split251))
		if len(intents) != 2 {
			t.Fatalf("251 alerts across 3 repos len(intents) = %d, want 2", len(intents))
		}
		p0Count, _ := intents[0].Payload["partition_alert_count"].(int)
		p1Count, _ := intents[1].Payload["partition_alert_count"].(int)
		if p0Count != SecurityAlertReconciliationMaxAlertsPerPartition || p1Count != 1 {
			t.Fatalf("partition alert counts = (%d, %d), want (%d, 1)", p0Count, p1Count, SecurityAlertReconciliationMaxAlertsPerPartition)
		}
	})

	t.Run("oversized first repo does not emit empty partition and anchor fact tracks earliest input order", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github-org:example-org"

		// Put r_b before r_a in input order; r_a is sorted first in partition 0,
		// so r_b's earlier anchorOrder must win anchorFact when both share partition 0.
		envelopes := make([]facts.Envelope, 0, SecurityAlertReconciliationMaxRepositoriesPerPartition+2)
		envelopes = append(envelopes, facts.Envelope{
			FactID:   "anchor-earliest-rb",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload:  map[string]any{"repository_id": "repository:r_02"},
		})
		envelopes = append(envelopes, facts.Envelope{
			FactID:   "anchor-later-ra",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload:  map[string]any{"repository_id": "repository:r_01"},
		})
		for i := 3; i <= SecurityAlertReconciliationMaxRepositoriesPerPartition+1; i++ {
			envelopes = append(envelopes, facts.Envelope{
				FactID:   fmt.Sprintf("anchor-r-%02d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": fmt.Sprintf("repository:r_%02d", i)},
			})
		}
		intents := testAlertIntents(scopeID, "gen-anchor-order", projectorintent.NewFactLookup(envelopes))
		if len(intents) != 2 {
			t.Fatalf("len(intents) = %d, want 2", len(intents))
		}
		if intents[0].FactID != "anchor-earliest-rb" {
			t.Fatalf("partition 0 FactID = %q, want %q (earliest input order)", intents[0].FactID, "anchor-earliest-rb")
		}

		// Oversized repo (251 alerts) sorted first + 1-alert second repo yields 2 non-empty partitions.
		oversized := make([]facts.Envelope, 0, SecurityAlertReconciliationMaxAlertsPerPartition+2)
		for i := 0; i < SecurityAlertReconciliationMaxAlertsPerPartition+1; i++ {
			oversized = append(oversized, facts.Envelope{
				FactID:   fmt.Sprintf("big-a-%03d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": "repository:r_01"},
			})
		}
		oversized = append(oversized, facts.Envelope{
			FactID:   "small-b-0",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload:  map[string]any{"repository_id": "repository:r_02"},
		})
		overIntents := testAlertIntents(scopeID, "gen-oversized-first", projectorintent.NewFactLookup(oversized))
		if len(overIntents) != 2 {
			t.Fatalf("oversized first repo len(intents) = %d, want 2", len(overIntents))
		}
		p0Repos, _ := overIntents[0].Payload["partition_repository_ids"].([]string)
		if len(p0Repos) != 1 || p0Repos[0] != "repository:r_01" {
			t.Fatalf("oversized partition 0 repos = %v, want [repository:r_01]", p0Repos)
		}
	})

	t.Run("padded and blank repository_id values stay owned by partition zero", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github-org:example-org"

		envelopes := make([]facts.Envelope, 0, SecurityAlertReconciliationMaxRepositoriesPerPartition+5)
		for i := 1; i <= SecurityAlertReconciliationMaxRepositoriesPerPartition+1; i++ {
			envelopes = append(envelopes, facts.Envelope{
				FactID:   fmt.Sprintf("canon-%02d", i),
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": fmt.Sprintf("repository:r_%02d", i)},
			})
		}
		// Padded, blank, nil, and literal "<nil>" values must not enter any
		// repository bucket so partition 0 (include_unscoped_alerts=true) owns
		// them exclusively and non-zero partitions match payload->>'repository_id'
		// verbatim.
		envelopes = append(envelopes,
			facts.Envelope{
				FactID:   "padded-r11",
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": " repository:r_11 "},
			},
			facts.Envelope{
				FactID:   "padded-only",
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": " repository:r_padded_only "},
			},
			facts.Envelope{
				FactID:   "blank-repo",
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": "   "},
			},
			facts.Envelope{
				FactID:   "nil-literal-repo",
				FactKind: facts.SecurityAlertRepositoryAlertFactKind,
				Payload:  map[string]any{"repository_id": "<nil>"},
			},
		)

		intents := testAlertIntents(scopeID, "gen-padded", projectorintent.NewFactLookup(envelopes))
		if len(intents) != 2 {
			t.Fatalf("len(intents) = %d, want 2", len(intents))
		}
		if includeUnscoped, _ := intents[0].Payload["include_unscoped_alerts"].(bool); !includeUnscoped {
			t.Fatalf("partition 0 include_unscoped_alerts = %v, want true", intents[0].Payload["include_unscoped_alerts"])
		}
		if includeUnscoped, _ := intents[1].Payload["include_unscoped_alerts"].(bool); includeUnscoped {
			t.Fatalf("partition 1 include_unscoped_alerts = %v, want false", intents[1].Payload["include_unscoped_alerts"])
		}
		p1Repos, _ := intents[1].Payload["partition_repository_ids"].([]string)
		if !slices.Equal(p1Repos, []string{"repository:r_11"}) {
			t.Fatalf("partition 1 repos = %v, want [repository:r_11] (padded-only must not form a bucket)", p1Repos)
		}
		if got, _ := intents[1].Payload["partition_alert_count"].(int); got != 1 {
			t.Fatalf("partition 1 alert count = %d, want 1 (padded-r11 belongs to partition 0)", got)
		}
	})
}
