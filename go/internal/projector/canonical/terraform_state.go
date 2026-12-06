// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/projector/decode"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// ExtractTerraformStateRows projects committed terraform_state fact envelopes
// into canonical resource/module/output rows on mat, decoding each fact
// through the typed factschema seam. A fact missing a required identity field
// is QUARANTINED per-fact (returned in the []QuarantinedFact slice) rather
// than producing a graph identity from an empty-string segment: that one
// fact is skipped while every valid fact — terraform_state and non-terraform_state
// — still projects. The caller (BuildMaterialization) records the
// quarantined facts as visible input_invalid dead-letters via
// RecordQuarantinedFacts. A present-but-empty identity field is a
// valid decode that the row builders' own identity gate still drops,
// byte-identical to the pre-typing behavior.
//
// terraform_state_candidate and terraform_state_warning are intentionally
// not consumed here (typed-but-deferred, no projector read site today), so
// no case handles them. terraform_state_provider_binding IS consumed
// (#5446), but not through the switch below: terraformStateProviderBindingsByResource
// pre-passes every provider_binding envelope (mirroring
// terraformStateTagHashesByResource) into a per-resource-address map BEFORE
// the switch runs, so terraformStateResourceRow can join a resource's
// Provider/ProviderSourceAddress/ProviderAlias fields the same way it
// already joins TagKeyHashes.
func ExtractTerraformStateRows(mat *CanonicalMaterialization, envelopes []facts.Envelope) []decode.QuarantinedFact {
	if mat == nil || len(envelopes) == 0 {
		return nil
	}

	var quarantined []decode.QuarantinedFact
	snapshot, snapshotEnvelope, snapshotErr := terraformStateSnapshot(mat.ScopeID, envelopes)
	if snapshotErr != nil {
		if q, isQuarantine, fatal := decode.PartitionFailures(snapshotEnvelope, snapshotErr); fatal == nil && isQuarantine {
			// See the extractor's fatal-branch comment below: an unsupported
			// schema major is unreachable here on the production path because
			// runtime.go's ValidateFactSchemaVersion rejects it upstream.
			quarantined = append(quarantined, q)
		}
	}
	tagHashesByResource, tagQuarantined := terraformStateTagHashesByResource(envelopes)
	quarantined = append(quarantined, tagQuarantined...)
	providerBindingsByResource, providerQuarantined := terraformStateProviderBindingsByResource(envelopes)
	quarantined = append(quarantined, providerQuarantined...)
	moduleRows := []TerraformStateModuleRow{}
	for _, envelope := range envelopes {
		var err error
		switch envelope.FactKind {
		case cloud.TerraformStateResourceFactKind:
			if row, ok, rowErr := terraformStateResourceRow(
				mat.ScopeID,
				snapshot,
				tagHashesByResource,
				providerBindingsByResource,
				envelope,
			); ok {
				mat.TerraformStateResources = append(mat.TerraformStateResources, row)
			} else {
				err = rowErr
			}
		case cloud.TerraformStateModuleFactKind:
			if row, ok, rowErr := terraformStateModuleRow(mat.ScopeID, snapshot, envelope); ok {
				moduleRows = append(moduleRows, row)
			} else {
				err = rowErr
			}
		case cloud.TerraformStateOutputFactKind:
			if row, ok, rowErr := terraformStateOutputRow(mat.ScopeID, snapshot, envelope); ok {
				mat.TerraformStateOutputs = append(mat.TerraformStateOutputs, row)
			} else {
				err = rowErr
			}
		default:
			continue
		}
		if err == nil {
			continue
		}
		q, isQuarantine, fatal := decode.PartitionFailures(envelope, err)
		if fatal != nil {
			// The only fatal decode error is an unsupported schema major, which
			// the projector's schema-version admission (ValidateFactSchemaVersion
			// in runtime.go) already rejects for the whole work item BEFORE this
			// extractor runs, so a fatal here is unreachable on the production
			// path. Dropping it matches the pre-typing extractor's behavior for a
			// fact it could not read, and never fails the whole repository
			// projection over one fact.
			continue
		}
		if isQuarantine {
			quarantined = append(quarantined, q)
		}
	}
	mat.TerraformStateModules = append(mat.TerraformStateModules, aggregateTerraformStateModuleRows(moduleRows)...)
	return quarantined
}

// terraformStateSnapshot decodes the first terraform_state_snapshot envelope
// (if any) through the typed factschema seam. Snapshot has no required field
// (see tfstatev1.Snapshot), so a decode error here is never a missing-identity
// input_invalid; it is either a payload-shape/type-mismatch input_invalid
// (quarantined per-fact, like every other kind) or an unsupported schema major
// (fatal, unreachable past the projector's schema-version admission). The
// caller routes it through PartitionFailures with the real fact
// identity, matching every other terraform_state decode site. It
// returns the matched envelope alongside the error so the caller can route the
// error through PartitionFailures with the real fact identity.
// The zero-value snapshot context (and a zero-value envelope, nil error) is
// returned when no snapshot fact is present, exactly matching the pre-typing
// fallback.
func terraformStateSnapshot(scopeID string, envelopes []facts.Envelope) (terraformStateSnapshotContext, facts.Envelope, error) {
	for _, envelope := range envelopes {
		if envelope.FactKind != cloud.TerraformStateSnapshotFactKind {
			continue
		}
		snapshot, err := decode.TerraformStateSnapshot(envelope)
		if err != nil {
			return terraformStateSnapshotContext{}, envelope, err
		}
		lineage := decode.TerraformStateDerefString(snapshot.Lineage)
		backendKind := decode.TerraformStateDerefString(snapshot.BackendKind)
		locatorHash := decode.TerraformStateDerefString(snapshot.LocatorHash)
		effectiveScopeID := strings.TrimSpace(scopeID)
		if effectiveScopeID == "" {
			effectiveScopeID = envelope.ScopeID
		}
		return terraformStateSnapshotContext{
			Lineage:          lineage,
			Serial:           decode.TerraformStateDerefInt64(snapshot.Serial),
			BackendKind:      backendKind,
			LocatorHash:      locatorHash,
			ScopeLocatorHash: terraformStateScopeLocatorHash(backendKind, locatorHash, effectiveScopeID),
			StatePath:        terraformStatePath(backendKind, locatorHash, effectiveScopeID),
		}, envelope, nil
	}
	return terraformStateSnapshotContext{}, facts.Envelope{}, nil
}

func terraformStateResourceRow(
	scopeID string,
	snapshot terraformStateSnapshotContext,
	tagHashesByResource map[string][]string,
	providerBindingsByResource map[string]terraformStateProviderBindingInfo,
	envelope facts.Envelope,
) (TerraformStateResourceRow, bool, error) {
	resource, err := decode.TerraformStateResource(envelope)
	if err != nil {
		return TerraformStateResourceRow{}, false, err
	}
	address := strings.TrimSpace(resource.Address)
	if address == "" {
		// Present-but-empty (or whitespace-only) address is a valid decode,
		// distinct from an absent required key (which the decode seam already
		// dead-lettered). Trim before the gate so a whitespace-only identity is
		// dropped as non-materializable exactly as the pre-typing PayloadString
		// path did, never keying a row on an empty-after-trim graph identity.
		return TerraformStateResourceRow{}, false, nil
	}
	sourceSystem := terraformStateSourceSystem(envelope)
	providerBinding := providerBindingsByResource[address]
	return TerraformStateResourceRow{
		UID:                   terraformStateUID("resource", scopeID, snapshot.Lineage, address),
		Address:               address,
		Mode:                  decode.TerraformStateDerefString(resource.Mode),
		ResourceType:          decode.TerraformStateDerefString(resource.ResourceType),
		Name:                  decode.TerraformStateDerefString(resource.Name),
		ModuleAddress:         decode.TerraformStateDerefString(resource.Module),
		ProviderAddress:       decode.TerraformStateDerefString(resource.Provider),
		Lineage:               snapshot.Lineage,
		Serial:                snapshot.Serial,
		BackendKind:           snapshot.BackendKind,
		LocatorHash:           snapshot.LocatorHash,
		ScopeLocatorHash:      snapshot.ScopeLocatorHash,
		StatePath:             snapshot.StatePath,
		SourceFactID:          envelope.FactID,
		StableFactKey:         envelope.StableFactKey,
		SourceSystem:          sourceSystem,
		SourceRecordID:        envelope.SourceRef.SourceRecordID,
		SourceConfidence:      envelope.SourceConfidence,
		CollectorKind:         envelope.CollectorKind,
		CorrelationAnchors:    terraformStateCorrelationAnchors(resource.CorrelationAnchors),
		TagKeyHashes:          tagHashesByResource[address],
		Attributes:            resource.Attributes,
		ObservedAt:            envelope.ObservedAt,
		Provider:              providerBinding.Provider,
		ProviderSourceAddress: providerBinding.ProviderSourceAddress,
		ProviderAlias:         providerBinding.ProviderAlias,
	}, true, nil
}

func terraformStateModuleRow(
	scopeID string,
	snapshot terraformStateSnapshotContext,
	envelope facts.Envelope,
) (TerraformStateModuleRow, bool, error) {
	module, err := decode.TerraformStateModule(envelope)
	if err != nil {
		return TerraformStateModuleRow{}, false, err
	}
	moduleAddress := strings.TrimSpace(module.ModuleAddress)
	if moduleAddress == "" {
		// Whitespace-only identity drops the row as non-materializable, matching
		// the pre-typing PayloadString trim (see terraformStateResourceRow).
		return TerraformStateModuleRow{}, false, nil
	}
	sourceSystem := terraformStateSourceSystem(envelope)
	return TerraformStateModuleRow{
		UID:              terraformStateUID("module", scopeID, snapshot.Lineage, moduleAddress),
		ModuleAddress:    moduleAddress,
		ResourceCount:    decode.TerraformStateDerefInt64(module.ResourceCount),
		Lineage:          snapshot.Lineage,
		Serial:           snapshot.Serial,
		BackendKind:      snapshot.BackendKind,
		LocatorHash:      snapshot.LocatorHash,
		StatePath:        snapshot.StatePath,
		SourceFactID:     envelope.FactID,
		StableFactKey:    envelope.StableFactKey,
		SourceSystem:     sourceSystem,
		SourceRecordID:   envelope.SourceRef.SourceRecordID,
		SourceConfidence: envelope.SourceConfidence,
		CollectorKind:    envelope.CollectorKind,
		ObservedAt:       envelope.ObservedAt,
	}, true, nil
}

func aggregateTerraformStateModuleRows(rows []TerraformStateModuleRow) []TerraformStateModuleRow {
	if len(rows) == 0 {
		return nil
	}
	byModule := make(map[string]TerraformStateModuleRow, len(rows))
	for _, row := range rows {
		existing, ok := byModule[row.ModuleAddress]
		if !ok {
			byModule[row.ModuleAddress] = row
			continue
		}
		existing.ResourceCount += row.ResourceCount
		if row.ObservedAt.After(existing.ObservedAt) {
			existing.SourceFactID = row.SourceFactID
			existing.StableFactKey = row.StableFactKey
			existing.SourceRecordID = row.SourceRecordID
			existing.ObservedAt = row.ObservedAt
		}
		byModule[row.ModuleAddress] = existing
	}
	moduleAddresses := make([]string, 0, len(byModule))
	for moduleAddress := range byModule {
		moduleAddresses = append(moduleAddresses, moduleAddress)
	}
	sort.Strings(moduleAddresses)
	aggregated := make([]TerraformStateModuleRow, 0, len(moduleAddresses))
	for _, moduleAddress := range moduleAddresses {
		aggregated = append(aggregated, byModule[moduleAddress])
	}
	return aggregated
}

func terraformStateOutputRow(
	scopeID string,
	snapshot terraformStateSnapshotContext,
	envelope facts.Envelope,
) (TerraformStateOutputRow, bool, error) {
	output, err := decode.TerraformStateOutput(envelope)
	if err != nil {
		return TerraformStateOutputRow{}, false, err
	}
	name := strings.TrimSpace(output.Name)
	if name == "" {
		// Present-but-empty (or whitespace-only) name is a valid decode, distinct
		// from an absent required key (which the decode seam already
		// dead-lettered). See terraformStateResourceRow.
		return TerraformStateOutputRow{}, false, nil
	}
	sensitive := decode.TerraformStateDerefBool(output.Sensitive)
	valueShape := decode.TerraformStateDerefString(output.ValueShape)
	// The raw "value" payload key is intentionally not modeled on the typed
	// Output struct (see tfstatev1.Output's doc comment): it is read directly
	// off the envelope's raw payload here only to check PRESENCE for the
	// fallback value-shape derivation, matching the pre-typing
	// PayloadHasKey(payload, "value") behavior byte-for-byte.
	if valueShape == "" && decode.PayloadHasKey(envelope.Payload, "value") {
		valueShape = "scalar"
		if sensitive {
			valueShape = "redacted_scalar"
		}
	}
	sourceSystem := terraformStateSourceSystem(envelope)
	return TerraformStateOutputRow{
		UID:              terraformStateUID("output", scopeID, snapshot.Lineage, name),
		Name:             name,
		Sensitive:        sensitive,
		ValueShape:       valueShape,
		Lineage:          snapshot.Lineage,
		Serial:           snapshot.Serial,
		BackendKind:      snapshot.BackendKind,
		LocatorHash:      snapshot.LocatorHash,
		StatePath:        snapshot.StatePath,
		SourceFactID:     envelope.FactID,
		StableFactKey:    envelope.StableFactKey,
		SourceSystem:     sourceSystem,
		SourceRecordID:   envelope.SourceRef.SourceRecordID,
		SourceConfidence: envelope.SourceConfidence,
		CollectorKind:    envelope.CollectorKind,
		ObservedAt:       envelope.ObservedAt,
	}, true, nil
}

func terraformStateSourceSystem(envelope facts.Envelope) string {
	if sourceSystem := strings.TrimSpace(envelope.SourceRef.SourceSystem); sourceSystem != "" {
		return sourceSystem
	}
	return strings.TrimSpace(envelope.CollectorKind)
}

func terraformStatePath(backendKind, locatorHash, scopeID string) string {
	backendKind = strings.TrimSpace(backendKind)
	locatorHash = strings.TrimSpace(locatorHash)
	if backendKind != "" && locatorHash != "" {
		return "tfstate://" + backendKind + "/" + locatorHash
	}
	return "tfstate://" + strings.TrimSpace(scopeID)
}

func terraformStateScopeLocatorHash(backendKind, locatorHash, scopeID string) string {
	const prefix = "state_snapshot:"
	trimmedScope := strings.TrimSpace(scopeID)
	if strings.HasPrefix(trimmedScope, prefix) {
		rest := strings.TrimPrefix(trimmedScope, prefix)
		if sep := strings.IndexByte(rest, ':'); sep > 0 {
			scopeBackend := strings.TrimSpace(rest[:sep])
			scopeHash := strings.TrimSpace(rest[sep+1:])
			normalizedBackend := strings.ToLower(strings.TrimSpace(backendKind))
			if scopeHash != "" && !strings.Contains(scopeHash, ":") &&
				(normalizedBackend == "" || normalizedBackend == strings.ToLower(scopeBackend)) {
				return scopeHash
			}
		}
	}
	return strings.TrimSpace(locatorHash)
}

func terraformStateUID(kind, scopeID, lineage, key string) string {
	return facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind":    kind,
		"scope":   scopeID,
		"lineage": lineage,
		"key":     key,
	})
}

// terraformStateCorrelationAnchors folds the typed Resource.CorrelationAnchors
// (each element an untyped {anchor_kind, value_hash} object — see
// tfstatev1.Resource's doc comment for why the element itself stays
// unmodeled) into the sorted "kind:hash" string list the resource row
// carries, preserving the pre-typing raw-payload read byte-for-byte.
func terraformStateCorrelationAnchors(rawAnchors []map[string]any) []string {
	if len(rawAnchors) == 0 {
		return nil
	}
	anchors := make([]string, 0, len(rawAnchors))
	for _, entry := range rawAnchors {
		kind, _ := decode.PayloadString(entry, "anchor_kind")
		hash, _ := decode.PayloadString(entry, "value_hash")
		if kind == "" || hash == "" {
			continue
		}
		anchors = append(anchors, kind+":"+hash)
	}
	sort.Strings(anchors)
	if len(anchors) == 0 {
		return nil
	}
	return anchors
}

// terraformStateTagHashesByResource decodes every terraform_state_tag_observation
// envelope through the typed factschema seam and joins each valid observation
// to its resource by (ResourceAddress, TagKeyHash). A fact missing either
// required join key is QUARANTINED per-fact (returned in the []QuarantinedFact
// slice) rather than silently dropped, mirroring every other terraform_state
// decode site's per-fact isolation contract; every other valid tag
// observation still joins.
func terraformStateTagHashesByResource(envelopes []facts.Envelope) (map[string][]string, []decode.QuarantinedFact) {
	tagHashes := map[string][]string{}
	seen := map[string]struct{}{}
	var quarantined []decode.QuarantinedFact
	for _, envelope := range envelopes {
		if envelope.FactKind != cloud.TerraformStateTagObservationFactKind {
			continue
		}
		observation, err := decode.TerraformStateTagObservation(envelope)
		if err != nil {
			if q, isQuarantine, fatal := decode.PartitionFailures(envelope, err); fatal == nil && isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		address := strings.TrimSpace(observation.ResourceAddress)
		hash := strings.TrimSpace(observation.TagKeyHash)
		if address == "" || hash == "" {
			// Whitespace-only join key is a valid decode dropped as
			// non-materializable, matching the pre-typing PayloadString trim
			// (see terraformStateResourceRow).
			continue
		}
		key := address + "\x00" + hash
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		tagHashes[address] = append(tagHashes[address], hash)
	}
	for address := range tagHashes {
		sort.Strings(tagHashes[address])
	}
	return tagHashes, quarantined
}

// terraformStateProviderBindingsByResource decodes every
// terraform_state_provider_binding envelope through the typed factschema seam
// and indexes each valid binding by its bound resource address (#5446),
// mirroring terraformStateTagHashesByResource's per-fact isolation contract:
// a fact missing either required join key (resource_address,
// provider_address) is QUARANTINED per-fact rather than silently dropped.
//
// Unlike tag observations, a resource has exactly one provider binding in
// practice (Terraform state always binds one resource instance to exactly
// one provider configuration), so this returns a single info struct per
// address rather than a slice. The FIRST valid binding observed for a given
// address wins; a later duplicate for the same address (an anomaly, not a
// legitimate state shape) is ignored rather than silently overwriting it —
// deterministic given envelopes' stable input order, matching
// terraformStateSnapshot's own "first match wins" precedent for another
// single-valued terraform_state fact.
func terraformStateProviderBindingsByResource(envelopes []facts.Envelope) (map[string]terraformStateProviderBindingInfo, []decode.QuarantinedFact) {
	bindings := map[string]terraformStateProviderBindingInfo{}
	var quarantined []decode.QuarantinedFact
	for _, envelope := range envelopes {
		if envelope.FactKind != cloud.TerraformStateProviderBindingFactKind {
			continue
		}
		binding, err := decode.TerraformStateProviderBinding(envelope)
		if err != nil {
			if q, isQuarantine, fatal := decode.PartitionFailures(envelope, err); fatal == nil && isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		address := strings.TrimSpace(binding.ResourceAddress)
		if address == "" {
			// Whitespace-only join key is a valid decode dropped as
			// non-materializable, matching the pre-typing PayloadString trim
			// (see terraformStateResourceRow).
			continue
		}
		if _, exists := bindings[address]; exists {
			continue
		}
		bindings[address] = terraformStateProviderBindingInfo{
			Provider:              decode.TerraformStateDerefString(binding.ProviderType),
			ProviderSourceAddress: decode.TerraformStateDerefString(binding.ProviderSourceAddress),
			ProviderAlias:         decode.TerraformStateDerefString(binding.ProviderAlias),
		}
	}
	return bindings, quarantined
}
