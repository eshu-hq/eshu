// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"cmp"
	"slices"
	"strings"
	"time"

	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"
	incidentcontract "github.com/eshu-hq/eshu/go/internal/contract/incident"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
)

// IncidentRoutingRawEvidence is the raw, undecoded incident-routing evidence for
// one scope generation as the storage loader hands it to the reducer.
type IncidentRoutingRawEvidence = incidentcontract.IncidentRoutingRawEvidence[facts.Envelope]

// BuildIncidentRoutingEvidenceInputs is the exported cross-package seam over
// buildIncidentRoutingEvidenceInputs: identical behavior, one call deep, so
// offline guards (Ifá #6228) drive the production builder rather than a
// hand-built IncidentRoutingEvidenceInput. The unexported name stays put:
// IncidentContextBuildIncidentRoutingEvidenceInputsBinding and
// IncidentRoutingBuildIncidentRoutingEvidenceInputsBinding (fact_bindings.go)
// pin it as their Symbol.
func BuildIncidentRoutingEvidenceInputs(
	raw IncidentRoutingRawEvidence,
) ([]IncidentRoutingEvidenceInput, []decode.QuarantinedFact, error) {
	return buildIncidentRoutingEvidenceInputs(raw)
}

// DecodeIncidentRoutingDeclaredEvidence aliases the Layer 0 metadata-to-
// Declared field mapping for content_entities PagerDutyDeclaration rows.
var DecodeIncidentRoutingDeclaredEvidence = incidentcontract.DecodeIncidentRoutingDeclaredEvidence

// buildIncidentRoutingEvidenceInputs decodes the raw incident-routing fact
// envelopes into the typed reducer evidence model, one IncidentRoutingEvidenceInput
// per successfully decoded incident.record fact, and returns any facts it
// quarantined because their payload was missing a required field.
//
// Every decode routes through factdecode.PartitionDecodeFailures: an
// input_invalid decode error (a missing/null required field) quarantines that
// one fact and skips it while every valid fact still projects; any other error
// is fatal and aborts the whole intent, so a transient or programming error is
// never silently swallowed as a per-fact skip. This is the per-fact
// fault-isolation contract the AWS/IAM family established, applied to the
// incident-routing fact-payload reads that previously lived as raw
// payloadString map lookups in the storage loader.
//
// The declared evidence, the applied/observed/warning slices, and the warnings
// are shared across every incident packet exactly as the pre-typing loader built
// them: the reducer's downstream ExtractIncidentRoutingEvidenceRows selects the
// per-incident candidates from the shared slices, so byte-identical graph output
// on valid facts depends only on decoding the same field values the raw map reads
// produced.
func buildIncidentRoutingEvidenceInputs(
	raw IncidentRoutingRawEvidence,
) ([]IncidentRoutingEvidenceInput, []decode.QuarantinedFact, error) {
	var quarantined []decode.QuarantinedFact

	incidents := make([]IncidentRoutingIncident, 0)
	applied := make([]IncidentRoutingAppliedEvidence, 0)
	// During dual-emission cutover (#13821), a collector can emit both
	// incident_routing.observed_pagerduty_service and the vendor-neutral
	// incident_routing.observed_service mirror for the same (provider, service_id).
	// Collect each kind per (provider, service_id) before deciding what to retain
	// so output is deterministic and independent of input slice order, genuine
	// same-kind ambiguity always surfaces, and single mirrors collapse only when
	// all semantic fields agree.
	observedBuckets := make(map[observedServiceKey]observedServiceBucket)
	warnings := make([]IncidentRoutingCoverageWarning, 0)

	for _, env := range raw.Facts {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case factsincident.IncidentRecordFactKind:
			record, err := schema.DecodeIncidentRecord(env)
			if err != nil {
				q, ok, fatal := decode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			if incident := incidentRoutingIncidentFromDecoded(env, record); incident.ProviderIncidentID != "" {
				incidents = append(incidents, incident)
			}
		case factsincident.IncidentRoutingAppliedPagerDutyResourceFactKind:
			resource, err := schema.DecodeIncidentRoutingAppliedPagerDutyResource(env)
			if err != nil {
				q, ok, fatal := decode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			// Only service-class applied resources become reducer input; other
			// resource classes (teams, escalation policies, ...) are dropped, the
			// same filter the pre-typing loader applied. TrimSpace before the
			// compare preserves that loader's exact behavior: its
			// incidentRoutingPayloadString(...) trimmed the value, so a padded
			// "service " matched == "service" and was admitted. Comparing the raw
			// decoded string here would silently drop such a fact.
			if strings.TrimSpace(resource.ResourceClass) != "service" {
				continue
			}
			applied = append(applied, incidentRoutingAppliedFromDecoded(env, resource))
		case factsincident.IncidentRoutingObservedPagerDutyServiceFactKind:
			service, err := schema.DecodeIncidentRoutingObservedPagerDutyService(env)
			if err != nil {
				q, ok, fatal := decode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			item := incidentRoutingObservedFromDecoded(env, service)
			key := observedServiceKey{
				provider:  normalizeTopologyProvider(service.Provider),
				serviceID: strings.ToLower(strings.TrimSpace(payload.FirstNonBlank(item.ServiceID, item.ProviderObjectID))),
			}
			bucket := observedBuckets[key]
			bucket.legacy = append(bucket.legacy, item)
			observedBuckets[key] = bucket
		case factsincident.IncidentRoutingObservedServiceFactKind:
			service, err := schema.DecodeIncidentRoutingObservedService(env)
			if err != nil {
				q, ok, fatal := decode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			item := incidentRoutingObservedFromDecoded(env, incidentv1.ObservedPagerDutyService(service))
			key := observedServiceKey{
				provider:  normalizeTopologyProvider(service.Provider),
				serviceID: strings.ToLower(strings.TrimSpace(payload.FirstNonBlank(item.ServiceID, item.ProviderObjectID))),
			}
			bucket := observedBuckets[key]
			bucket.canonical = append(bucket.canonical, item)
			observedBuckets[key] = bucket
		case factsincident.IncidentRoutingCoverageWarningFactKind:
			warning, err := schema.DecodeIncidentRoutingCoverageWarning(env)
			if err != nil {
				q, ok, fatal := decode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			warnings = append(warnings, incidentRoutingWarningFromDecoded(env, warning))
		}
	}

	if len(incidents) == 0 {
		return nil, quarantined, nil
	}

	observed := resolveObservedServices(observedBuckets)
	inputs := make([]IncidentRoutingEvidenceInput, 0, len(incidents))
	for _, incident := range incidents {
		inputs = append(inputs, IncidentRoutingEvidenceInput{
			Incident: incident,
			Declared: raw.Declared,
			Applied:  applied,
			Observed: observed,
			Warnings: warnings,
		})
	}
	return inputs, quarantined, nil
}

type observedServiceKey struct {
	provider  string
	serviceID string
}

type observedServiceBucket struct {
	legacy    []IncidentRoutingObservedEvidence
	canonical []IncidentRoutingObservedEvidence
}

func resolveObservedServices(
	buckets map[observedServiceKey]observedServiceBucket,
) []IncidentRoutingObservedEvidence {
	keys := make([]observedServiceKey, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b observedServiceKey) int {
		if c := cmp.Compare(a.provider, b.provider); c != 0 {
			return c
		}
		return cmp.Compare(a.serviceID, b.serviceID)
	})

	observed := make([]IncidentRoutingObservedEvidence, 0, len(buckets))
	for _, key := range keys {
		bucket := buckets[key]
		slices.SortFunc(bucket.legacy, compareObservedEvidence)
		slices.SortFunc(bucket.canonical, compareObservedEvidence)
		if len(bucket.legacy) == 1 && len(bucket.canonical) == 1 &&
			observedServiceMirrorsEqual(bucket.legacy[0], bucket.canonical[0]) {
			observed = append(observed, bucket.canonical[0])
			continue
		}
		observed = append(observed, bucket.legacy...)
		observed = append(observed, bucket.canonical...)
	}
	return observed
}

func compareObservedEvidence(a, b IncidentRoutingObservedEvidence) int {
	return cmp.Compare(a.FactID, b.FactID)
}

func observedServiceMirrorsEqual(legacy, canonical IncidentRoutingObservedEvidence) bool {
	legacy.FactID = ""
	legacy.FactKind = ""
	canonical.FactID = ""
	canonical.FactKind = ""
	return legacy == canonical
}

// incidentRoutingIncidentFromDecoded maps a decoded incident.record payload plus
// its envelope metadata into the reducer incident anchor. The typed payload
// supplies the provider, incident id, and service reference; the envelope
// supplies the scope, evidence fact id, observed-at, source confidence, and the
// source-url fallback the decode seam cannot see (SourceRef.SourceURI). Provider
// and ProviderIncidentID are required by the contract so they are always present
// here; the pre-typing SourceRecordID fallback for a blank incident id is dead
// and intentionally dropped.
func incidentRoutingIncidentFromDecoded(
	env facts.Envelope,
	record incidentv1.IncidentRecord,
) IncidentRoutingIncident {
	serviceID := strings.TrimSpace(payload.DerefString(record.ServiceID))
	if serviceID == "" && record.Service != nil {
		serviceID = strings.TrimSpace(payload.DerefString(record.Service.ID))
	}
	var serviceName, serviceURL string
	if record.Service != nil {
		serviceName = strings.TrimSpace(payload.DerefString(record.Service.Summary))
		serviceURL = strings.TrimSpace(payload.DerefString(record.Service.URL))
	}
	return IncidentRoutingIncident{
		Provider:           payload.FirstNonBlank(strings.TrimSpace(record.Provider), "pagerduty"),
		ProviderIncidentID: strings.TrimSpace(record.ProviderIncidentID),
		ScopeID:            env.ScopeID,
		ServiceID:          serviceID,
		ServiceName:        serviceName,
		ServiceURL:         serviceURL,
		EvidenceFactID:     env.FactID,
		SourceURL:          payload.FirstNonBlank(strings.TrimSpace(payload.DerefString(record.SourceURL)), env.SourceRef.SourceURI),
		SourceConfidence:   env.SourceConfidence,
		ObservedAt:         incidentRoutingFormatEnvelopeTime(env.ObservedAt),
	}
}

// incidentRoutingAppliedFromDecoded maps a decoded applied PagerDuty resource
// payload plus its envelope metadata into the reducer applied-evidence row. Only
// the caller's service-class filter admits it. Optional pointer fields deref to
// their empty string when absent, matching the pre-typing payloadString reads.
func incidentRoutingAppliedFromDecoded(
	env facts.Envelope,
	resource incidentv1.AppliedPagerDutyResource,
) IncidentRoutingAppliedEvidence {
	return IncidentRoutingAppliedEvidence{
		FactID:                    env.FactID,
		SourceClass:               strings.TrimSpace(resource.SourceClass),
		SourceKind:                strings.TrimSpace(resource.SourceKind),
		Outcome:                   strings.TrimSpace(resource.Outcome),
		ResourceClass:             strings.TrimSpace(resource.ResourceClass),
		ProviderObjectID:          strings.TrimSpace(payload.DerefString(resource.ProviderObjectID)),
		NameFingerprint:           strings.TrimSpace(payload.DerefString(resource.NameFingerprint)),
		EscalationPolicyReference: strings.TrimSpace(payload.DerefString(resource.EscalationPolicyReference)),
		TerraformStateAddress:     strings.TrimSpace(resource.TerraformStateAddress),
		ProviderAddress:           strings.TrimSpace(resource.ProviderAddress),
		ModuleAddress:             strings.TrimSpace(resource.ModuleAddress),
		StateGenerationID:         strings.TrimSpace(resource.StateGenerationID),
		DeclaredMatchState:        strings.TrimSpace(resource.DeclaredMatchState),
		RedactionState:            strings.TrimSpace(resource.RedactionState),
		ObservedAt:                incidentRoutingFormatEnvelopeTime(env.ObservedAt),
	}
}

// incidentRoutingObservedFromDecoded maps a decoded observed PagerDuty service
// payload plus its envelope metadata into the reducer observed-evidence row. The
// booleans deref to false when absent (the emitter omits a false flag), matching
// the pre-typing payloadBool reads, and the source-url fallback to
// SourceRef.SourceURI is preserved.
func incidentRoutingObservedFromDecoded(
	env facts.Envelope,
	service incidentv1.ObservedPagerDutyService,
) IncidentRoutingObservedEvidence {
	return IncidentRoutingObservedEvidence{
		FactID:                    env.FactID,
		FactKind:                  strings.TrimSpace(env.FactKind),
		SourceClass:               strings.TrimSpace(service.SourceClass),
		SourceKind:                strings.TrimSpace(service.SourceKind),
		Outcome:                   strings.TrimSpace(service.Outcome),
		ServiceID:                 strings.TrimSpace(service.ServiceID),
		ProviderObjectID:          strings.TrimSpace(service.ProviderObjectID),
		NameFingerprint:           strings.TrimSpace(payload.DerefString(service.NameFingerprint)),
		Status:                    strings.TrimSpace(payload.DerefString(service.Status)),
		EscalationPolicyReference: strings.TrimSpace(payload.DerefString(service.EscalationPolicyReference)),
		DeclaredMatchState:        strings.TrimSpace(service.DeclaredMatchState),
		DriftCandidateReason:      strings.TrimSpace(payload.DerefString(service.DriftCandidateReason)),
		RedactionState:            strings.TrimSpace(service.RedactionState),
		SourceURL:                 payload.FirstNonBlank(strings.TrimSpace(payload.DerefString(service.SourceURL)), env.SourceRef.SourceURI),
		Disabled:                  payload.DerefBool(service.Disabled),
		Deleted:                   payload.DerefBool(service.Deleted),
		ManuallyCreated:           payload.DerefBool(service.ManuallyCreated),
		ObservedAt:                incidentRoutingFormatEnvelopeTime(env.ObservedAt),
	}
}

// incidentRoutingWarningFromDecoded maps a decoded coverage-warning payload plus
// its envelope metadata into the reducer coverage-warning row. ProviderObjectID
// is an optional pointer (only the live emitter sets it) and derefs to empty.
func incidentRoutingWarningFromDecoded(
	env facts.Envelope,
	warning incidentv1.CoverageWarning,
) IncidentRoutingCoverageWarning {
	return IncidentRoutingCoverageWarning{
		FactID:           env.FactID,
		SourceClass:      strings.TrimSpace(warning.SourceClass),
		SourceKind:       strings.TrimSpace(warning.SourceKind),
		Reason:           strings.TrimSpace(warning.Reason),
		ResourceClass:    strings.TrimSpace(payload.DerefString(warning.ResourceClass)),
		ProviderObjectID: strings.TrimSpace(payload.DerefString(warning.ProviderObjectID)),
		ObservedAt:       incidentRoutingFormatEnvelopeTime(env.ObservedAt),
	}
}

// incidentRoutingFormatEnvelopeTime renders an envelope observed-at timestamp as
// the RFC 3339 UTC string the reducer evidence model carries, or "" for a zero
// time. It matches the storage loader's pre-typing incidentRoutingFormatTime so
// the mapped ObservedAt string is byte-identical to the pre-migration value.
func incidentRoutingFormatEnvelopeTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}
