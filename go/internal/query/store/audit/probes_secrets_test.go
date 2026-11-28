// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/secrets"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// secretsProbes drives the five secrets and IAM posture list stores and the
// posture summary. Their filters only change bind arguments, so each store gets
// a scope-anchored page and a page with every payload filter set.
func secretsProbes() []probe {
	return []probe{
		{"secrets_iam.identity_trust_chains.list", "scope anchored", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMIdentityTrustChainStoreWithReadStore(r).
				ListSecretsIAMIdentityTrustChains(ctx, secrets.IAMIdentityTrustChainFilter{ScopeID: "scope:a", Limit: 10})
		}},
		{"secrets_iam.identity_trust_chains.list", "all payload filters", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMIdentityTrustChainStoreWithReadStore(r).
				ListSecretsIAMIdentityTrustChains(ctx, secrets.IAMIdentityTrustChainFilter{
					ScopeID: "scope:a", ChainID: "c", WorkloadObjectID: "w", ServiceAccountJoinKey: "j",
					IAMRoleFingerprint: "f", State: "resolved", AfterChainID: "c0", Limit: 10,
				})
		}},
		{"secrets_iam.posture_gaps.list", "scope anchored", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMPostureGapStoreWithReadStore(r).
				ListSecretsIAMPostureGaps(ctx, secrets.IAMPostureGapFilter{ScopeID: "scope:a", Limit: 10})
		}},
		{"secrets_iam.posture_gaps.list", "all payload filters", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMPostureGapStoreWithReadStore(r).
				ListSecretsIAMPostureGaps(ctx, secrets.IAMPostureGapFilter{
					ScopeID: "scope:a", GapID: "g", GapType: "t", ServiceAccountJoinKey: "j", State: "open", AfterGapID: "g0", Limit: 10,
				})
		}},
		{"secrets_iam.posture_summary.read", "scope anchored", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMPostureSummaryStoreWithReadStore(r).SummarizeSecretsIAMPosture(ctx, "scope:a")
		}},
		{"secrets_iam.privilege_posture_observations.list", "scope anchored", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMPrivilegePostureObservationStoreWithReadStore(r).
				ListSecretsIAMPrivilegePostureObservations(ctx, secrets.IAMPrivilegePostureObservationFilter{ScopeID: "scope:a", Limit: 10})
		}},
		{"secrets_iam.privilege_posture_observations.list", "all payload filters", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMPrivilegePostureObservationStoreWithReadStore(r).
				ListSecretsIAMPrivilegePostureObservations(ctx, secrets.IAMPrivilegePostureObservationFilter{
					ScopeID: "scope:a", ObservationID: "o", RiskType: "t", Severity: "high", State: "open", AfterObservationID: "o0", Limit: 10,
				})
		}},
		{"secrets_iam.secret_access_paths.list", "scope anchored", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMSecretAccessPathStoreWithReadStore(r).
				ListSecretsIAMSecretAccessPaths(ctx, secrets.IAMSecretAccessPathFilter{ScopeID: "scope:a", Limit: 10})
		}},
		{"secrets_iam.secret_access_paths.list", "all payload filters", func(ctx context.Context, r *audit.Recorder) {
			_, _ = secrets.NewPostgresIAMSecretAccessPathStoreWithReadStore(r).
				ListSecretsIAMSecretAccessPaths(ctx, secrets.IAMSecretAccessPathFilter{
					ScopeID: "scope:a", PathID: "p", ChainID: "c", VaultMountJoinKey: "m", State: "open", AfterPathID: "p0", Limit: 10,
				})
		}},
	}
}
