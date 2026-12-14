// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	secretsiamv1 "github.com/eshu-hq/eshu-sdk/factschema/secretsiam/v1"
	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// DecodeVaultAuthMount decodes one vault_auth_mount envelope into the typed
// secretsiamv1.VaultAuthMount struct through the contracts seam. A missing
// required mount_join_key (or any other required source field) returns a
// self-classifying *factDecodeError so the vault_inventory_current projector
// quarantines the fact as input_invalid instead of writing a blank-identity
// row (eshu-hq/eshu#12262).
func DecodeVaultAuthMount(env facts.Envelope) (secretsiamv1.VaultAuthMount, error) {
	mount, err := factschema.DecodeVaultAuthMount(FactschemaEnvelope(env))
	if err != nil {
		return secretsiamv1.VaultAuthMount{}, factdecode.NewFactDecodeError(factschema.FactKindVaultAuthMount, err)
	}
	return mount, nil
}

// DecodeVaultSecretEngineMount decodes one vault_secret_engine_mount envelope
// into the typed secretsiamv1.VaultSecretEngineMount struct. The struct
// declares no secret value; a missing required mount_join_key returns a
// self-classifying *factDecodeError for per-fact quarantine.
func DecodeVaultSecretEngineMount(env facts.Envelope) (secretsiamv1.VaultSecretEngineMount, error) {
	mount, err := factschema.DecodeVaultSecretEngineMount(FactschemaEnvelope(env))
	if err != nil {
		return secretsiamv1.VaultSecretEngineMount{}, factdecode.NewFactDecodeError(factschema.FactKindVaultSecretEngineMount, err)
	}
	return mount, nil
}

// DecodeVaultIdentityEntity decodes one vault_identity_entity envelope into
// the typed secretsiamv1.VaultIdentityEntity struct. A missing required
// entity_join_key returns a self-classifying *factDecodeError.
func DecodeVaultIdentityEntity(env facts.Envelope) (secretsiamv1.VaultIdentityEntity, error) {
	entity, err := factschema.DecodeVaultIdentityEntity(FactschemaEnvelope(env))
	if err != nil {
		return secretsiamv1.VaultIdentityEntity{}, factdecode.NewFactDecodeError(factschema.FactKindVaultIdentityEntity, err)
	}
	return entity, nil
}

// DecodeVaultIdentityAlias decodes one vault_identity_alias envelope into the
// typed secretsiamv1.VaultIdentityAlias struct. A missing required
// alias_id_fingerprint, entity_join_key, or mount_join_key returns a
// self-classifying *factDecodeError.
func DecodeVaultIdentityAlias(env facts.Envelope) (secretsiamv1.VaultIdentityAlias, error) {
	alias, err := factschema.DecodeVaultIdentityAlias(FactschemaEnvelope(env))
	if err != nil {
		return secretsiamv1.VaultIdentityAlias{}, factdecode.NewFactDecodeError(factschema.FactKindVaultIdentityAlias, err)
	}
	return alias, nil
}

// DecodeVaultIdentityGroup decodes one vault_identity_group envelope
// (eshu-hq/eshu-sdk#111, schema 1.0.0) into the typed
// secretsiamv1.VaultIdentityGroup struct. A missing required group_join_key
// returns a self-classifying *factDecodeError.
func DecodeVaultIdentityGroup(env facts.Envelope) (secretsiamv1.VaultIdentityGroup, error) {
	group, err := factschema.DecodeVaultIdentityGroup(FactschemaEnvelope(env))
	if err != nil {
		return secretsiamv1.VaultIdentityGroup{}, factdecode.NewFactDecodeError(factschema.FactKindVaultIdentityGroup, err)
	}
	return group, nil
}

// DecodeGCPIAMPolicyObservation decodes one gcp_iam_policy_observation
// envelope into the typed gcpv1.IAMPolicyObservation struct. The
// gcp_iam_binding_read_model reducer (go/internal/reducer/gcp/iam) projects
// each observation into one gcp_iam_bindings_current row keyed by resource,
// asset type, role, and condition fingerprint, dropping personal user: and
// group: principals; a missing required full_resource_name, asset_type, role,
// or members returns a self-classifying *factDecodeError so the observation
// is quarantined, never joined blank.
func DecodeGCPIAMPolicyObservation(env facts.Envelope) (gcpv1.IAMPolicyObservation, error) {
	observation, err := factschema.DecodeGCPIAMPolicyObservation(FactschemaEnvelope(env))
	if err != nil {
		return gcpv1.IAMPolicyObservation{}, factdecode.NewFactDecodeError(factschema.FactKindGCPIAMPolicyObservation, err)
	}
	return observation, nil
}

// DecodeWorkItemRecord decodes one work_item.record envelope into the typed
// workitemv1.WorkItemRecord struct. A missing required provider,
// provider_work_item_id, or work_item_key returns a self-classifying
// *factDecodeError so the work_items_current projector quarantines the fact.
func DecodeWorkItemRecord(env facts.Envelope) (workitemv1.WorkItemRecord, error) {
	record, err := factschema.DecodeWorkItemRecord(FactschemaEnvelope(env))
	if err != nil {
		return workitemv1.WorkItemRecord{}, factdecode.NewFactDecodeError(factschema.FactKindWorkItemRecord, err)
	}
	return record, nil
}

// DecodeWorkItemExternalLink decodes one work_item.external_link envelope
// into the typed workitemv1.WorkItemExternalLink struct. A missing required
// provider returns a self-classifying *factDecodeError.
func DecodeWorkItemExternalLink(env facts.Envelope) (workitemv1.WorkItemExternalLink, error) {
	link, err := factschema.DecodeWorkItemExternalLink(FactschemaEnvelope(env))
	if err != nil {
		return workitemv1.WorkItemExternalLink{}, factdecode.NewFactDecodeError(factschema.FactKindWorkItemExternalLink, err)
	}
	return link, nil
}
