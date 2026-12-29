// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/reducer/multicloudruntimedrift"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
)

// appendSecretsAndDriftAdditiveDomains registers the secrets/IAM trust and
// cloud-runtime drift domains: secrets-IAM trust chain, secrets-IAM graph
// projection, AWS cloud-runtime drift, multi-cloud runtime drift, and
// cloud-inventory admission. Each registration is gated on its explicit evidence
// loader / graph writer so the runtime never registers a domain without a
// durable publication path. Append order matches the original monolithic
// appendAdditiveDomainDefinitions; registration is keyed by Domain so order is
// not runtime-observable.
func appendSecretsAndDriftAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.SecretsIAMTrustChainEvidenceLoader != nil && handlers.SecretsIAMTrustChainWriter != nil {
		secretsIAM := secretsiam.TrustChainDomainDefinition()
		secretsIAM.Handler = secretsiam.SecretsIAMTrustChainHandler{
			EvidenceLoader:          handlers.SecretsIAMTrustChainEvidenceLoader,
			Writer:                  handlers.SecretsIAMTrustChainWriter,
			GraphProjectionFollowUp: handlers.SecretsIAMGraphProjectionFollowUp,
			VaultInventory:          handlers.VaultInventoryProjector,
			Tracer:                  handlers.Tracer,
			Instruments:             handlers.Instruments,
		}
		definitions = append(definitions, secretsIAM)
	}
	if handlers.FactLoader != nil && handlers.SecretsIAMGraphWriter != nil {
		secretsIAMGraph := secretsiam.GraphProjectionDomainDefinition()
		secretsIAMGraph.Handler = secretsiam.SecretsIAMGraphProjectionHandler{
			FactLoader:           handlers.FactLoader,
			Writer:               handlers.SecretsIAMGraphWriter,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			PresenceLookup:       handlers.EndpointPresenceLookup,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, secretsIAMGraph)
	}
	// FencingTokenIssuer is required alongside the writer (#5875 P1): unlike
	// ReadinessChecker, a nil issuer is not an opt-out, it is a missing
	// dependency that would make every Handle() call for this domain
	// hard-error on its issuer check. Gating registration on it here keeps
	// that failure a startup-time "domain never registered" instead of a
	// runtime "every intent fails forever" once queued.
	if handlers.AWSCloudRuntimeDriftEvidenceLoader != nil &&
		handlers.AWSCloudRuntimeDriftWriter != nil &&
		handlers.AWSCloudRuntimeDriftFencingTokenIssuer != nil {
		awsRuntimeDrift := awsCloudRuntimeDriftDomainDefinition()
		awsRuntimeDrift.Handler = awscloud.AWSCloudRuntimeDriftHandler{
			EvidenceLoader:            handlers.AWSCloudRuntimeDriftEvidenceLoader,
			Writer:                    handlers.AWSCloudRuntimeDriftWriter,
			Instruments:               handlers.Instruments,
			Logger:                    handlers.AWSCloudRuntimeDriftLogger,
			ReadinessChecker:          handlers.AWSCloudRuntimeDriftReadinessChecker,
			ReadinessWaits:            handlers.ReadinessWaits,
			FencingTokenIssuer:        handlers.AWSCloudRuntimeDriftFencingTokenIssuer,
			SnapshotLoader:            handlers.AWSCloudRuntimeDriftSnapshotLoader,
			ReopenFingerprintRecorder: handlers.AWSCloudRuntimeDriftReopenRecorder,
			IncrementalPlanSource:     handlers.AWSCloudRuntimeDriftIncrementalPlanSource,
			EvidenceCache:             handlers.AWSCloudRuntimeDriftEvidenceCache,
		}
		definitions = append(definitions, awsRuntimeDrift)
	}
	if handlers.MultiCloudRuntimeDriftEvidenceLoader != nil &&
		handlers.MultiCloudRuntimeDriftWriter != nil {
		multiCloudDrift := multicloudruntimedrift.MaterializationDomainDefinition()
		multiCloudDrift.Handler = multicloudruntimedrift.MultiCloudRuntimeDriftHandler{
			EvidenceLoader: handlers.MultiCloudRuntimeDriftEvidenceLoader,
			Writer:         handlers.MultiCloudRuntimeDriftWriter,
			Instruments:    handlers.Instruments,
			Logger:         handlers.MultiCloudRuntimeDriftLogger,
		}
		definitions = append(definitions, multiCloudDrift)
	}
	if handlers.CloudInventoryEvidenceLoader != nil && handlers.CloudInventoryAdmissionWriter != nil {
		cloudInventory := cloudinventory.CloudInventoryAdmissionDomainDefinition()
		cloudInventory.Handler = cloudinventory.CloudInventoryAdmissionHandler{
			EvidenceLoader:               handlers.CloudInventoryEvidenceLoader,
			Writer:                       handlers.CloudInventoryAdmissionWriter,
			GenerationCheck:              handlers.CloudInventoryGenerationCheck,
			TagEvidenceLoader:            handlers.CloudInventoryTagEvidenceLoader,
			IdentityPolicyEvidenceLoader: handlers.CloudInventoryIdentityPolicyEvidenceLoader,
			ResourceChangeEvidenceLoader: handlers.CloudInventoryResourceChangeEvidenceLoader,
			Instruments:                  handlers.Instruments,
			AdmissionDecisionWriter:      handlers.AdmissionDecisionWriter,
			AdmissionDecisionNow:         handlers.AdmissionDecisionNow,
		}
		definitions = append(definitions, cloudInventory)
	}
	return definitions
}
