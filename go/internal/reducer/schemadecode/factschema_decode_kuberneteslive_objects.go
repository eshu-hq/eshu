// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"errors"

	"github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// This file holds the reducer decode seams for the thirteen kubernetes_live
// object kinds added in eshu-sdk factschema v0.1.0-rc.20 (issue #12230). Each
// wrapper is the single reducer-side decode site for its kind and returns a
// self-classifying *factdecode.FactDecodeError, so a payload missing the
// required object_id is quarantined per fact as input_invalid by
// factdecode.PartitionDecodeFailures rather than projecting an empty-string
// identity or aborting the whole intent.

// errUnknownSecretObservationSource reports a kubernetes_live.secret_metadata
// observation_source outside the closed {inferred_ref, live_metadata} enum.
var errUnknownSecretObservationSource = errors.New(
	"kubernetes_live.secret_metadata observation_source must be one of inferred_ref, live_metadata",
)

// DecodeKubernetesLiveService decodes one kubernetes_live.service envelope into
// kuberneteslivev1.Service through the contracts seam.
func DecodeKubernetesLiveService(env facts.Envelope) (kuberneteslivev1.Service, error) {
	decoded, err := factschema.DecodeKubernetesLiveService(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.Service{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveService, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveIngress decodes one kubernetes_live.ingress envelope into
// kuberneteslivev1.Ingress through the contracts seam.
func DecodeKubernetesLiveIngress(env facts.Envelope) (kuberneteslivev1.Ingress, error) {
	decoded, err := factschema.DecodeKubernetesLiveIngress(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.Ingress{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveIngress, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveNode decodes one kubernetes_live.node envelope into
// kuberneteslivev1.Node through the contracts seam.
func DecodeKubernetesLiveNode(env facts.Envelope) (kuberneteslivev1.Node, error) {
	decoded, err := factschema.DecodeKubernetesLiveNode(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.Node{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveNode, err)
	}
	return decoded, nil
}

// DecodeKubernetesLivePersistentVolumeClaim decodes one kubernetes_live.persistent_volume_claim envelope into
// kuberneteslivev1.PersistentVolumeClaim through the contracts seam.
func DecodeKubernetesLivePersistentVolumeClaim(env facts.Envelope) (kuberneteslivev1.PersistentVolumeClaim, error) {
	decoded, err := factschema.DecodeKubernetesLivePersistentVolumeClaim(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.PersistentVolumeClaim{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLivePersistentVolumeClaim, err)
	}
	return decoded, nil
}

// DecodeKubernetesLivePersistentVolume decodes one kubernetes_live.persistent_volume envelope into
// kuberneteslivev1.PersistentVolume through the contracts seam.
func DecodeKubernetesLivePersistentVolume(env facts.Envelope) (kuberneteslivev1.PersistentVolume, error) {
	decoded, err := factschema.DecodeKubernetesLivePersistentVolume(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.PersistentVolume{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLivePersistentVolume, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveConfigMapMetadata decodes one kubernetes_live.config_map_metadata envelope into
// kuberneteslivev1.ConfigMapMetadata through the contracts seam.
func DecodeKubernetesLiveConfigMapMetadata(env facts.Envelope) (kuberneteslivev1.ConfigMapMetadata, error) {
	decoded, err := factschema.DecodeKubernetesLiveConfigMapMetadata(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.ConfigMapMetadata{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveConfigMapMetadata, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveNetworkPolicy decodes one kubernetes_live.network_policy envelope into
// kuberneteslivev1.NetworkPolicy through the contracts seam.
func DecodeKubernetesLiveNetworkPolicy(env facts.Envelope) (kuberneteslivev1.NetworkPolicy, error) {
	decoded, err := factschema.DecodeKubernetesLiveNetworkPolicy(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.NetworkPolicy{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveNetworkPolicy, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveHPA decodes one kubernetes_live.hpa envelope into
// kuberneteslivev1.HPA through the contracts seam.
func DecodeKubernetesLiveHPA(env facts.Envelope) (kuberneteslivev1.HPA, error) {
	decoded, err := factschema.DecodeKubernetesLiveHPA(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.HPA{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveHPA, err)
	}
	return decoded, nil
}

// DecodeKubernetesLivePDB decodes one kubernetes_live.pdb envelope into
// kuberneteslivev1.PDB through the contracts seam.
func DecodeKubernetesLivePDB(env facts.Envelope) (kuberneteslivev1.PDB, error) {
	decoded, err := factschema.DecodeKubernetesLivePDB(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.PDB{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLivePDB, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveExternalSecret decodes one kubernetes_live.external_secret envelope into
// kuberneteslivev1.ExternalSecret through the contracts seam.
func DecodeKubernetesLiveExternalSecret(env facts.Envelope) (kuberneteslivev1.ExternalSecret, error) {
	decoded, err := factschema.DecodeKubernetesLiveExternalSecret(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.ExternalSecret{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveExternalSecret, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveGatewayRoute decodes one kubernetes_live.gateway_route envelope into
// kuberneteslivev1.GatewayRoute through the contracts seam.
func DecodeKubernetesLiveGatewayRoute(env facts.Envelope) (kuberneteslivev1.GatewayRoute, error) {
	decoded, err := factschema.DecodeKubernetesLiveGatewayRoute(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.GatewayRoute{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveGatewayRoute, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveGitOpsApplication decodes one kubernetes_live.gitops_application envelope into
// kuberneteslivev1.GitOpsApplication through the contracts seam.
func DecodeKubernetesLiveGitOpsApplication(env facts.Envelope) (kuberneteslivev1.GitOpsApplication, error) {
	decoded, err := factschema.DecodeKubernetesLiveGitOpsApplication(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.GitOpsApplication{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveGitOpsApplication, err)
	}
	return decoded, nil
}

// DecodeKubernetesLiveSecretMetadata decodes one kubernetes_live.secret_metadata
// envelope into kuberneteslivev1.SecretMetadata through the contracts seam and
// then default-denies observation_source: the SDK decoder admits any string,
// so this seam rejects every value other than the exact
// kuberneteslivev1.SecretObservationSourceInferredRef or
// SecretObservationSourceLiveMetadata (including "", case variants, and
// padded values) as an input_invalid failure on field observation_source. An
// unknown provenance is never treated as live metadata (Wave 0 DERIVED
// constraint 2 of eshu-hq/eshu#12233).
func DecodeKubernetesLiveSecretMetadata(env facts.Envelope) (kuberneteslivev1.SecretMetadata, error) {
	decoded, err := factschema.DecodeKubernetesLiveSecretMetadata(FactschemaEnvelope(env))
	if err != nil {
		return kuberneteslivev1.SecretMetadata{}, factdecode.NewFactDecodeError(factschema.FactKindKubernetesLiveSecretMetadata, err)
	}
	switch decoded.ObservationSource {
	case kuberneteslivev1.SecretObservationSourceInferredRef, kuberneteslivev1.SecretObservationSourceLiveMetadata:
		return decoded, nil
	default:
		return kuberneteslivev1.SecretMetadata{}, factdecode.NewFactDecodeError(
			factschema.FactKindKubernetesLiveSecretMetadata,
			&factschema.DecodeError{
				FactKind:       factschema.FactKindKubernetesLiveSecretMetadata,
				Classification: factschema.ClassificationInputInvalid,
				Field:          "observation_source",
				Err:            errUnknownSecretObservationSource,
			},
		)
	}
}
