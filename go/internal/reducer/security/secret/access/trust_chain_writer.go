// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package access

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
)

const (
	secretsIAMIdentityTrustChainFactKind          = "reducer_secrets_iam_identity_trust_chain"
	secretsIAMPrivilegePostureObservationFactKind = "reducer_secrets_iam_privilege_posture_observation"
	secretsIAMSecretAccessPathFactKind            = "reducer_secrets_iam_secret_access_path"
	secretsIAMPostureGapFactKind                  = "reducer_secrets_iam_posture_gap"
	secretsIAMVaultCloudBridgeFactKind            = "reducer_secrets_iam_vault_cloud_bridge"
)

// Exported read-model fact kinds for Ifá family-Odù fixtures (#6228). The
// uses_service_account vacuity guard runs the production
// ExtractSecretsIAMGraphRows over its Odù's facts, so the Odù must carry
// envelopes of exactly the kinds that extractor's switch admits; aliasing the
// same literals (not copying them) keeps a kind rename red in both places
// instead of letting the Odù silently stop matching the extractor.
const (
	// SecretsIAMIdentityTrustChainFactKind identifies one reducer-owned
	// identity trust-chain read-model fact.
	SecretsIAMIdentityTrustChainFactKind = secretsIAMIdentityTrustChainFactKind
)

// PostgresSecretsIAMTrustChainWriter stores secrets/IAM reducer read models in
// the shared fact store. It adds no table, graph label, graph edge, or DDL.
type PostgresSecretsIAMTrustChainWriter struct {
	DB  factwrite.Execer
	Now func() time.Time
}

// WriteSecretsIAMTrustChainReadModels persists all secrets/IAM read-model
// outputs with retry-idempotent fact identities.
func (w PostgresSecretsIAMTrustChainWriter) WriteSecretsIAMTrustChainReadModels(
	ctx context.Context,
	write SecretsIAMTrustChainWrite,
) (SecretsIAMTrustChainWriteResult, error) {
	if w.DB == nil {
		return SecretsIAMTrustChainWriteResult{}, fmt.Errorf("secrets/IAM trust-chain database is required")
	}
	now := factwrite.Now(w.Now)
	factsWritten := 0
	for _, chain := range write.Models.IdentityTrustChains {
		if err := w.writePayload(ctx, now, write, secretsIAMIdentityTrustChainFactKind, chain.ChainID, secretsIAMIdentityTrustChainPayload(write, chain)); err != nil {
			return SecretsIAMTrustChainWriteResult{}, err
		}
		factsWritten++
	}
	for _, observation := range write.Models.PrivilegePostureObservations {
		if err := w.writePayload(ctx, now, write, secretsIAMPrivilegePostureObservationFactKind, observation.ObservationID, secretsIAMPrivilegePostureObservationPayload(write, observation)); err != nil {
			return SecretsIAMTrustChainWriteResult{}, err
		}
		factsWritten++
	}
	for _, path := range write.Models.SecretAccessPaths {
		if err := w.writePayload(ctx, now, write, secretsIAMSecretAccessPathFactKind, path.PathID, secretsIAMSecretAccessPathPayload(write, path)); err != nil {
			return SecretsIAMTrustChainWriteResult{}, err
		}
		factsWritten++
	}
	for _, gap := range write.Models.PostureGaps {
		if err := w.writePayload(ctx, now, write, secretsIAMPostureGapFactKind, gap.GapID, secretsIAMPostureGapPayload(write, gap)); err != nil {
			return SecretsIAMTrustChainWriteResult{}, err
		}
		factsWritten++
	}
	for _, bridge := range write.Models.VaultCloudBridges {
		if err := w.writePayload(ctx, now, write, secretsIAMVaultCloudBridgeFactKind, bridge.BridgeID, secretsIAMVaultCloudBridgePayload(write, bridge)); err != nil {
			return SecretsIAMTrustChainWriteResult{}, err
		}
		factsWritten++
	}
	return SecretsIAMTrustChainWriteResult{
		FactsWritten:    factsWritten,
		EvidenceSummary: fmt.Sprintf("wrote secrets/IAM trust-chain read-model facts=%d", factsWritten),
	}, nil
}

func (w PostgresSecretsIAMTrustChainWriter) writePayload(
	ctx context.Context,
	now time.Time,
	write SecretsIAMTrustChainWrite,
	factKind string,
	modelID string,
	payload map[string]any,
) error {
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal secrets/IAM trust-chain payload: %w", err)
	}
	domainFamily, err := facts.DomainFamilyForFactKind(factKind)
	if err != nil {
		return fmt.Errorf("resolve domain family for fact %q: %w", secretsIAMReadModelFactID(write, factKind, modelID), err)
	}
	result, err := w.DB.ExecContext(
		ctx,
		factwrite.SingleInsertQuery,
		secretsIAMReadModelFactID(write, factKind, modelID),
		write.ScopeID,
		write.GenerationID,
		factKind,
		secretsIAMReadModelStableFactKey(write, factKind, modelID),
		factwrite.CollectorKind(write.SourceSystem),
		facts.SourceConfidenceInferred,
		write.SourceSystem,
		write.IntentID,
		nil,
		nil,
		now,
		now,
		false,
		payloadJSON,
		domainFamily,
	)
	if err != nil {
		return fmt.Errorf("write secrets/IAM trust-chain fact: %w", err)
	}
	if err := factwrite.CheckOwned(ctx, w.DB, result, factwrite.WriterSingle, secretsIAMReadModelFactID(write, factKind, modelID), write.ScopeID, write.GenerationID, factKind); err != nil {
		return err
	}
	return nil
}

func secretsIAMReadModelFactID(write SecretsIAMTrustChainWrite, factKind, modelID string) string {
	return factKind + ":" + facts.StableID(factKind, map[string]any{
		"identity": secretsIAMReadModelIdentity(write, factKind, modelID),
	})
}

func secretsIAMReadModelStableFactKey(write SecretsIAMTrustChainWrite, factKind, modelID string) string {
	return factKind + ":" + facts.StableID("SecretsIAMReadModelStableFactKey", map[string]any{
		"identity": secretsIAMReadModelIdentity(write, factKind, modelID),
	})
}

func secretsIAMReadModelIdentity(write SecretsIAMTrustChainWrite, factKind, modelID string) map[string]any {
	return map[string]any{
		"scope_id":      strings.TrimSpace(write.ScopeID),
		"generation_id": strings.TrimSpace(write.GenerationID),
		"fact_kind":     strings.TrimSpace(factKind),
		"model_id":      strings.TrimSpace(modelID),
	}
}

func secretsIAMBasePayload(write SecretsIAMTrustChainWrite, modelKind string) map[string]any {
	return map[string]any{
		"reducer_domain":    string(reducercontract.DomainSecretsIAMTrustChain),
		"intent_id":         write.IntentID,
		"scope_id":          write.ScopeID,
		"generation_id":     write.GenerationID,
		"source_system":     write.SourceSystem,
		"cause":             write.Cause,
		"model_kind":        modelKind,
		"seed_fact_count":   write.LoadStats.SeedFactCount,
		"loaded_fact_count": write.LoadStats.LoadedFactCount,
		"load_truncated":    write.LoadStats.Truncated,
		"source_layers": []string{
			string(truth.LayerSourceDeclaration),
			string(truth.LayerObservedResource),
		},
	}
}

func secretsIAMIdentityTrustChainPayload(
	write SecretsIAMTrustChainWrite,
	chain SecretsIAMIdentityTrustChain,
) map[string]any {
	payload := secretsIAMBasePayload(write, "identity_trust_chain")
	payload["chain_id"] = chain.ChainID
	payload["state"] = string(chain.State)
	payload["confidence"] = chain.Confidence
	payload["service_account_join_key"] = chain.ServiceAccountJoinKey
	payload["workload_object_id"] = chain.WorkloadObjectID
	payload["workload_kind"] = chain.WorkloadKind
	payload["iam_role_fingerprint"] = chain.IAMRoleFingerprint
	payload["iam_role_cloud_resource_uid"] = chain.IAMRoleCloudResourceUID
	payload["iam_role_assume_mode"] = chain.IAMRoleAssumeMode
	payload["gcp_service_account_fingerprint"] = chain.GCPServiceAccountFingerprint
	payload["gcp_service_account_cloud_resource_uid"] = chain.GCPServiceAccountCloudResourceUID
	payload["gcp_service_account_assume_mode"] = chain.GCPServiceAccountAssumeMode
	payload["vault_role_join_key"] = chain.VaultRoleJoinKey
	payload["vault_mount_join_key"] = chain.VaultMountJoinKey
	payload["vault_policy_join_keys"] = payloadcore.UniqueSortedStrings(chain.VaultPolicyJoinKeys)
	payload["evidence_fact_ids"] = payloadcore.UniqueSortedStrings(chain.EvidenceFactIDs)
	payload["missing_evidence"] = payloadcore.UniqueSortedStrings(chain.MissingEvidence)
	payload["source_scopes"] = payloadcore.UniqueSortedStrings(chain.SourceScopes)
	payload["source_generations"] = payloadcore.UniqueSortedStrings(chain.SourceGenerations)
	return payload
}

func secretsIAMVaultCloudBridgePayload(
	write SecretsIAMTrustChainWrite,
	bridge SecretsIAMVaultCloudBridge,
) map[string]any {
	payload := secretsIAMBasePayload(write, "vault_cloud_bridge")
	payload["bridge_id"] = bridge.BridgeID
	payload["state"] = string(bridge.State)
	payload["confidence"] = bridge.Confidence
	payload["vault_role_join_key"] = bridge.VaultRoleJoinKey
	payload["vault_mount_join_key"] = bridge.VaultMountJoinKey
	payload["vault_policy_join_keys"] = payloadcore.UniqueSortedStrings(bridge.VaultPolicyJoinKeys)
	payload["cloud_resource_uid"] = bridge.CloudResourceUID
	payload["principal_kind"] = bridge.PrincipalKind
	payload["auth_method"] = bridge.AuthMethod
	payload["match_basis"] = bridge.MatchBasis
	payload["evidence_fact_ids"] = payloadcore.UniqueSortedStrings(bridge.EvidenceFactIDs)
	payload["source_scopes"] = payloadcore.UniqueSortedStrings(bridge.SourceScopes)
	payload["source_generations"] = payloadcore.UniqueSortedStrings(bridge.SourceGenerations)
	return payload
}

func secretsIAMPrivilegePostureObservationPayload(
	write SecretsIAMTrustChainWrite,
	observation SecretsIAMPrivilegePostureObservation,
) map[string]any {
	payload := secretsIAMBasePayload(write, "privilege_posture_observation")
	payload["observation_id"] = observation.ObservationID
	payload["risk_type"] = observation.RiskType
	payload["severity"] = observation.Severity
	payload["state"] = string(observation.State)
	payload["confidence"] = observation.Confidence
	payload["subject_fingerprint"] = observation.SubjectFingerprint
	payload["reason"] = observation.Reason
	payload["evidence_fact_ids"] = payloadcore.UniqueSortedStrings(observation.EvidenceFactIDs)
	return payload
}

func secretsIAMSecretAccessPathPayload(
	write SecretsIAMTrustChainWrite,
	path SecretsIAMSecretAccessPath,
) map[string]any {
	payload := secretsIAMBasePayload(write, "secret_access_path")
	payload["path_id"] = path.PathID
	payload["chain_id"] = path.ChainID
	payload["state"] = string(path.State)
	payload["confidence"] = path.Confidence
	payload["kv_path_fingerprint"] = path.KVPathFingerprint
	payload["vault_mount_join_key"] = path.VaultMountJoinKey
	payload["vault_policy_join_key"] = path.VaultPolicyJoinKey
	payload["cloud_provider"] = path.CloudProvider
	payload["cloud_secret_resource_fingerprint"] = path.CloudSecretResourceFingerprint
	payload["capabilities"] = payloadcore.UniqueSortedStrings(path.Capabilities)
	payload["match_basis"] = path.MatchBasis
	payload["access_segment"] = path.AccessSegment
	payload["evidence_fact_ids"] = payloadcore.UniqueSortedStrings(path.EvidenceFactIDs)
	return payload
}

func secretsIAMPostureGapPayload(
	write SecretsIAMTrustChainWrite,
	gap SecretsIAMPostureGap,
) map[string]any {
	payload := secretsIAMBasePayload(write, "posture_gap")
	payload["gap_id"] = gap.GapID
	payload["gap_type"] = gap.GapType
	payload["state"] = string(gap.State)
	payload["reason"] = gap.Reason
	payload["service_account_join_key"] = gap.ServiceAccountJoinKey
	payload["evidence_fact_ids"] = payloadcore.UniqueSortedStrings(gap.EvidenceFactIDs)
	payload["missing_evidence"] = payloadcore.UniqueSortedStrings(gap.MissingEvidence)
	payload["unsupported_layers"] = payloadcore.UniqueSortedStrings(gap.UnsupportedLayers)
	return payload
}
