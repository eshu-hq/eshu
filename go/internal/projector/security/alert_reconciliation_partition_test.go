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
)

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
	intents := BuildSecurityAlertReconciliationReducerIntents(scopeID, generationID, lookup)
	if len(intents) < 2 {
		t.Fatalf("len(intents) = %d, want multiple bounded partitions for %d alerts across %d repos", len(intents), repoCount*alertsPerRep, repoCount)
	}

	// Deterministic across repeated builds.
	second := BuildSecurityAlertReconciliationReducerIntents(scopeID, generationID, lookup)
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
		intents := BuildSecurityAlertReconciliationReducerIntents(scopeID, "gen-solo", projectorintent.NewFactLookup(envelopes))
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
		intents := BuildSecurityAlertReconciliationReducerIntents(scopeID, "gen-pkg", projectorintent.NewFactLookup([]facts.Envelope{{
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
		intents := BuildSecurityAlertReconciliationReducerIntents(scopeID, "gen-mixed", projectorintent.NewFactLookup(envelopes))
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
}
