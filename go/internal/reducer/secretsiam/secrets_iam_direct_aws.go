// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Bounded outcomes for eshu_dp_secrets_iam_aws_identity_outcomes_total.
// They name only the no-Vault (direct AWS) resolution result; no role ARN,
// account, or service-account value ever becomes a label.
const (
	secretsIAMDirectOutcomeExact             = "direct_exact"
	secretsIAMDirectOutcomeMissingPrincipal  = "missing_iam_principal"
	secretsIAMDirectOutcomeMissingExactTrust = "missing_exact_iam_trust"
)

// secretsIAMDirectAWSCounts tallies one intent's direct (no-Vault) AWS
// identity outcomes for the handler counter, span, and completion log.
type secretsIAMDirectAWSCounts struct {
	exact             int
	missingPrincipal  int
	missingExactTrust int
}

// isSecretsIAMDirectAWSChain reports whether a chain is a direct AWS chain:
// exact, carrying an IAM-role hop, with neither a Vault role nor a GCP
// service account in between.
func isSecretsIAMDirectAWSChain(chain SecretsIAMIdentityTrustChain) bool {
	return chain.State == SecretsIAMTrustChainStateExact &&
		chain.IAMRoleFingerprint != "" &&
		chain.VaultRoleJoinKey == "" &&
		chain.GCPServiceAccountFingerprint == ""
}

// countSecretsIAMDirectAWS tallies the direct AWS outcomes in one intent's
// read models. A principal/trust gap counts as a direct outcome only when
// its service account has no Vault-carrying chain: that mirrors the
// resolver, which reaches those gaps on the direct path only for service
// accounts with no Vault role in the index. A Vault-present account that
// also failed its AWS hop still surfaces through its Vault chain and its
// posture gap fact, not through this counter.
func countSecretsIAMDirectAWS(models SecretsIAMTrustChainReadModels) secretsIAMDirectAWSCounts {
	vaultAccounts := map[string]bool{}
	var counts secretsIAMDirectAWSCounts
	for _, chain := range models.IdentityTrustChains {
		if chain.VaultRoleJoinKey != "" {
			vaultAccounts[chain.ServiceAccountJoinKey] = true
		}
		if isSecretsIAMDirectAWSChain(chain) {
			counts.exact++
		}
	}
	for _, gap := range models.PostureGaps {
		if vaultAccounts[gap.ServiceAccountJoinKey] {
			continue
		}
		switch gap.GapType {
		case secretsIAMDirectOutcomeMissingPrincipal:
			counts.missingPrincipal++
		case secretsIAMDirectOutcomeMissingExactTrust:
			counts.missingExactTrust++
		}
	}
	return counts
}

// emitDirectAWSCounters records one intent's direct AWS outcomes on
// eshu_dp_secrets_iam_aws_identity_outcomes_total. A nil instrument (no
// telemetry wired) is a no-op, matching emitCounters.
func (h SecretsIAMTrustChainHandler) emitDirectAWSCounters(ctx context.Context, counts secretsIAMDirectAWSCounts) {
	if h.Instruments == nil || h.Instruments.SecretsIAMAWSIdentityOutcomes == nil {
		return
	}
	for _, point := range []struct {
		outcome string
		count   int
	}{
		{secretsIAMDirectOutcomeExact, counts.exact},
		{secretsIAMDirectOutcomeMissingPrincipal, counts.missingPrincipal},
		{secretsIAMDirectOutcomeMissingExactTrust, counts.missingExactTrust},
	} {
		if point.count <= 0 {
			continue
		}
		h.Instruments.SecretsIAMAWSIdentityOutcomes.Add(ctx, int64(point.count), metric.WithAttributes(
			telemetry.AttrOutcome(point.outcome),
		))
	}
}
