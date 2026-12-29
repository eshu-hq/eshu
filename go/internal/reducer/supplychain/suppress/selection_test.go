// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

func TestEvaluateSupplyChainSuppressionOnlineSelectionMatchesStableSort(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 24, 0, 0, 0, 0, time.UTC)
	finding := scfinding.SupplyChainImpactFinding{
		CVEID:         "CVE-2026-00420",
		SubjectDigest: "sha256:placeholder",
		Environments:  []string{"stage"},
	}
	activeOlder := selectionTestSuppression(
		"active-older",
		chain.VulnerabilitySuppressionSourcePolicy,
		chain.VulnerabilitySuppressionJustificationAcceptedRisk,
		time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
		"stage",
	)
	activeTieZ := selectionTestSuppression(
		"active-z",
		chain.VulnerabilitySuppressionSourcePolicy,
		chain.VulnerabilitySuppressionJustificationNotAffected,
		time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC),
		"stage",
	)
	activeTieA := selectionTestSuppression(
		"active-a",
		chain.VulnerabilitySuppressionSourcePolicy,
		chain.VulnerabilitySuppressionJustificationFalsePositive,
		activeTieZ.AuthoredAt,
		"stage",
	)
	provider := selectionTestSuppression(
		"provider-newer",
		chain.VulnerabilitySuppressionSourceProviderDismissal,
		chain.VulnerabilitySuppressionJustificationProviderDismissed,
		time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC),
		"stage",
	)
	expired := selectionTestSuppression(
		"expired-newest",
		chain.VulnerabilitySuppressionSourcePolicy,
		chain.VulnerabilitySuppressionJustificationNotAffected,
		time.Date(2026, 5, 21, 0, 0, 0, 0, time.UTC),
		"stage",
	)
	expired.ExpiresAtPresent = true
	expired.ExpiresAt = time.Date(2026, 5, 22, 0, 0, 0, 0, time.UTC)
	mismatch := selectionTestSuppression(
		"mismatch",
		chain.VulnerabilitySuppressionSourcePolicy,
		chain.VulnerabilitySuppressionJustificationNotAffected,
		time.Date(2026, 5, 23, 0, 0, 0, 0, time.UTC),
		"prod",
	)

	cases := []struct {
		name         string
		suppressions []VulnerabilitySuppression
	}{
		{"all precedence classes", []VulnerabilitySuppression{mismatch, provider, activeOlder, activeTieZ, expired, activeTieA}},
		{"provider without active", []VulnerabilitySuppression{mismatch, expired, provider}},
		{"expired without active or provider", []VulnerabilitySuppression{mismatch, expired}},
		{"scope mismatch only", []VulnerabilitySuppression{mismatch}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := EvaluateSupplyChainSuppression(finding, tc.suppressions, now)
			want := evaluateSupplyChainSuppressionStableSortReference(finding, tc.suppressions, now)
			if got != want {
				t.Fatalf("decision = %#v, want stable-sort reference %#v", got, want)
			}
		})
	}
}

func selectionTestSuppression(
	id string,
	source string,
	justification string,
	authoredAt time.Time,
	environment string,
) VulnerabilitySuppression {
	return VulnerabilitySuppression{
		SuppressionID: id,
		Source:        source,
		Justification: justification,
		Author:        "shared_token",
		AuthoredAt:    authoredAt,
		Scope: VulnerabilitySuppressionScope{
			CVEID:         "CVE-2026-00420",
			SubjectDigest: "sha256:placeholder",
			Environment:   environment,
		},
	}
}

func evaluateSupplyChainSuppressionStableSortReference(
	finding scfinding.SupplyChainImpactFinding,
	suppressions []VulnerabilitySuppression,
	now time.Time,
) scfinding.SupplyChainSuppressionDecision {
	var active, provider, expired, mismatched []VulnerabilitySuppression
	for _, suppression := range suppressions {
		if !suppressionAdjacent(finding, suppression) {
			continue
		}
		if !SuppressionScopeMatchesFinding(finding, suppression) {
			mismatched = append(mismatched, suppression)
			continue
		}
		if suppressionIsExpired(suppression, now) {
			expired = append(expired, suppression)
			continue
		}
		if suppression.Source == chain.VulnerabilitySuppressionSourceProviderDismissal {
			provider = append(provider, suppression)
			continue
		}
		active = append(active, suppression)
	}

	if picked := stableSortReferencePick(active); picked != nil {
		return withMatchedIdentity(finding, *picked, decisionFromActiveOperatorSuppression(*picked))
	}
	if picked := stableSortReferencePick(provider); picked != nil {
		return withMatchedIdentity(finding, *picked, decisionFromProviderSuppression(*picked))
	}
	if picked := stableSortReferencePick(expired); picked != nil {
		return withMatchedIdentity(finding, *picked, decisionFromExpiredSuppression(*picked))
	}
	if picked := stableSortReferencePick(mismatched); picked != nil {
		return withMatchedIdentity(finding, *picked, decisionFromScopeMismatch(finding, *picked))
	}
	return scfinding.SupplyChainSuppressionDecision{State: SupplyChainSuppressionStateActive}
}

func stableSortReferencePick(suppressions []VulnerabilitySuppression) *VulnerabilitySuppression {
	if len(suppressions) == 0 {
		return nil
	}
	sort.SliceStable(suppressions, func(i, j int) bool {
		if !suppressions[i].AuthoredAt.Equal(suppressions[j].AuthoredAt) {
			return suppressions[i].AuthoredAt.After(suppressions[j].AuthoredAt)
		}
		return suppressions[i].SuppressionID < suppressions[j].SuppressionID
	})
	picked := suppressions[0]
	return &picked
}
