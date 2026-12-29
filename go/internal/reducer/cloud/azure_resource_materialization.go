// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

	azurev1 "github.com/eshu-hq/eshu-sdk/factschema/azure/v1"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// AzureResourceMaterializationDomainDefinition returns the domain definition for Azure resource materialization.
func AzureResourceMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainAzureResourceMaterialization,
		Summary: "materialize azure_cloud_resource facts into canonical CloudResource graph nodes",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "azure_resource_materialization",
			SourceLayers:  []truth.Layer{truth.LayerObservedResource},
		},
	}
}

const azureResourceEvidenceSource = "reducer/azure-resources"

// AzureResourceMaterializationHandler reduces one Azure resource materialization
// intent into canonical CloudResource node writes and publishes the
// canonical-nodes readiness phase that Azure relationship projection gates on.
type AzureResourceMaterializationHandler struct {
	FactLoader     factload.FactLoader
	NodeWriter     CloudResourceNodeWriter
	PhasePublisher gpphase.PhasePublisher
	PresenceWriter gpphase.EndpointPresenceWriter
	// Instruments records the eshu_dp_reducer_input_invalid_facts_total counter
	// for a per-fact quarantined azure_cloud_resource decode failure. A nil
	// Instruments only skips the counter increment; the quarantine and
	// structured error log still happen via factdecode.RecordQuarantinedFacts.
	Instruments *telemetry.Instruments
	// NodeRetracter deletes predecessor-only uids under the globally-gated
	// #6887 retract. Nil skips the retract so the domain stays safe to
	// register before the retract slice is wired.
	NodeRetracter CloudResourceNodeRetracter
	// PriorGeneration resolves the predecessor generation for the
	// generation-diff retract. Nil skips the retract.
	PriorGeneration reducercontract.PriorGenerationID
}

// Handle executes one Azure resource materialization intent.
func (h AzureResourceMaterializationHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainAzureResourceMaterialization {
		return reducercontract.Result{}, fmt.Errorf("azure resource materialization handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("azure resource materialization fact loader is required")
	}
	if h.NodeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("azure resource materialization node writer is required")
	}

	loadStart := time.Now()
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, []string{cloud.AzureCloudResourceFactKind})
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for azure resource materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	extractStart := time.Now()
	rows, quarantined, err := ExtractAzureCloudResourceNodeRows(envelopes)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// factdecode.PartitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	// Per-fact isolation: a malformed azure_cloud_resource fact (a missing
	// required identity field) is quarantined as a visible input_invalid
	// dead-letter — counter + structured error log — while every valid fact
	// still materializes its node below and the canonical-nodes-committed phase
	// still publishes, so one bad fact never stalls the scope generation's node
	// substrate.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainAzureResourceMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	extractDuration := time.Since(extractStart)

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := time.Now()
		if err := h.NodeWriter.WriteCloudResourceNodes(ctx, rows, azureResourceEvidenceSource); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical azure cloud resource nodes: %w", err)
		}
		writeDuration = time.Since(writeStart)
		if err := gpphase.PublishEndpointPresence(ctx, h.PresenceWriter, gpphase.KeyspaceCloudResourceUID, intent.ScopeID, rows, time.Now().UTC()); err != nil {
			return reducercontract.Result{}, fmt.Errorf("record azure cloud resource endpoint presence: %w", err)
		}
	}

	// Retract predecessor-only nodes after the write succeeds and before the
	// phase publishes, mirroring the AWS handler: a retract failure fails the
	// intent so the durable queue retries it.
	retractStart := time.Now()
	retractedNodes, err := retractDeadCloudResourceNodes(
		ctx,
		h.FactLoader,
		h.PriorGeneration,
		h.NodeRetracter,
		intent.ScopeID,
		intent.GenerationID,
		[]string{cloud.AzureCloudResourceFactKind},
		func(prior []facts.Envelope) (map[string]struct{}, error) {
			priorRows, _, err := ExtractAzureCloudResourceNodeRows(prior)
			if err != nil {
				return nil, err
			}
			return cloudRowUIDSet(priorRows), nil
		},
		cloudRowUIDSet(rows),
		azureResourceEvidenceSource,
	)
	if err != nil {
		return reducercontract.Result{}, err
	}
	retractDuration := time.Since(retractStart)

	phasePublishStart := time.Now()
	if err := gpphase.PublishIntentGraphPhase(ctx, h.PhasePublisher, intent, gpphase.KeyspaceCloudResourceUID, gpphase.PhaseCanonicalNodesCommitted, time.Now().UTC()); err != nil {
		return reducercontract.Result{}, fmt.Errorf("publish canonical azure cloud resource nodes phase: %w", err)
	}
	phasePublishDuration := time.Since(phasePublishStart)

	logAzureResourceMaterializationCompleted(ctx, azureResourceMaterializationTiming{
		intent:               intent,
		factCount:            len(envelopes),
		nodeCount:            len(rows),
		loadDuration:         loadDuration,
		extractDuration:      extractDuration,
		writeDuration:        writeDuration,
		retractedNodes:       retractedNodes,
		retractDuration:      retractDuration,
		phasePublishDuration: phasePublishDuration,
		totalDuration:        time.Since(totalStart),
	})

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainAzureResourceMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("materialized %d canonical cloud resource node(s) from %d azure resource fact(s); %d dead node(s) retracted", len(rows), len(envelopes), retractedNodes),
		CanonicalWrites: len(rows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// ExtractAzureCloudResourceNodeRows projects azure_cloud_resource facts into
// deterministic CloudResource rows keyed by normalized ARM identity. Facts
// decode through the factschema.DecodeAzureCloudResource contracts seam; a
// fact missing a required identity field (arm_resource_id, resource_type,
// subscription_id, location) is routed through factdecode.PartitionDecodeFailures into
// the returned quarantine list rather than silently entering the join index
// under an empty-string identity segment. Any OTHER decode error (a transient
// condition factdecode.PartitionDecodeFailures does not quarantine) is returned fatally
// so the caller fails the whole intent.
func ExtractAzureCloudResourceNodeRows(envelopes []facts.Envelope) ([]map[string]any, []factdecode.QuarantinedFact, error) {
	if len(envelopes) == 0 {
		return nil, nil, nil
	}

	var quarantined []factdecode.QuarantinedFact
	byUID := make(map[string]map[string]any, len(envelopes))
	for _, env := range envelopes {
		if env.FactKind != cloud.AzureCloudResourceFactKind || env.IsTombstone {
			continue
		}
		row, uid, _, ok, err := azureCloudResourceNodeRow(env)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if !ok {
			continue
		}
		// #5007 Stage 1: the max-source_order_key contributor wins (latest
		// observation, source_fact_id tie-break), not the last fact by slice
		// order, so within-scope duplicate-uid resolution uses the identical
		// rule the owner ledger applies across scopes.
		if payloadcore.PreferMaxSourceOrderKey(byUID[uid], row) {
			byUID[uid] = row
		}
	}
	if len(byUID) == 0 {
		return nil, quarantined, nil
	}
	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	rows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		rows = append(rows, byUID[uid])
	}
	return rows, quarantined, nil
}

// azureCloudResourceNodeRow decodes env through the contracts seam and builds
// its CloudResource node row. It returns the row, the row's uid, the join
// identity (NormalizedResourceID when present, falling back to
// ARMResourceID) the relationship join index keys on, whether the fact
// produced a materializable row, and a decode error. Returning the join
// identity here — rather than making a caller re-decode env to recover it —
// avoids a second full contracts-seam decode per resource fact in
// buildAzureCloudResourceJoinIndex, which the AWS migration's benchmark
// discipline (~10% diagnostic band) would otherwise flag as an avoidable
// regression on the relationship join-index build path.
func azureCloudResourceNodeRow(env facts.Envelope) (row map[string]any, uid string, resourceID string, ok bool, err error) {
	resource, err := schemadecode.DecodeAzureCloudResource(env)
	if err != nil {
		return nil, "", "", false, err
	}

	resourceID = azureNormalizedResourceIDForResource(resource)
	if resourceID == "" || resource.ResourceType == "" {
		return nil, "", "", false, nil
	}
	uid = cloudjoin.CloudResourceUID(resource.SubscriptionID, resource.Location, resource.ResourceType, resourceID)
	row = map[string]any{
		"uid":           uid,
		"arn":           "",
		"resource_id":   resourceID,
		"resource_type": resource.ResourceType,
		"name":          payloadcore.DerefString(resource.ResourceName),
		"state":         "",
		"account_id":    resource.SubscriptionID,
		"region":        normalizeToken(resource.Location),
		"service_kind":  payloadcore.DerefString(resource.ProviderNamespace),
		// correlation_anchors is always empty for azure_cloud_resource: the
		// Azure collector emitter never populates this key, so the typed
		// struct carries no CorrelationAnchors field and this preserves the
		// pre-typing byte-identical (always nil) output.
		"correlation_anchors":           []string(nil),
		"source_fact_id":                env.FactID,
		"stable_fact_key":               env.StableFactKey,
		"source_system":                 env.SourceRef.SourceSystem,
		"source_record_id":              env.SourceRef.SourceRecordID,
		"source_confidence":             string(env.SourceConfidence),
		"collector_kind":                env.CollectorKind,
		"scope_id":                      strings.TrimSpace(env.ScopeID), // source collector scope the scoped grant admits by (#12427)
		payloadcore.SourceOrderKeyField: payloadcore.SourceOrderKey(env),
		// running_image_ref/running_image_digest (issue #5450): Azure
		// resources are never a running-image source, but both keys must still
		// be PRESENT (not omitted) so canonicalCloudResourceUpsertCypher's
		// unconditional SET clause does not hit the pinned NornicDB
		// missing-map-key-in-UNWIND bug — see go/internal/reducer/
		// aws_resource_running_image.go's runningImageFieldsAbsent doc for the
		// live-proved mechanism.
		"running_image_ref":    "",
		"running_image_digest": "",
	}
	// workload_id/service_name/service_anchor_* (issue #5714/#5055): Azure
	// azureCloudResourceNodeRow never received the #4995 fix at all, so every
	// Azure CloudResource omitted these 7 keys — exposing every Azure node to
	// the same missing-map-key-in-UNWIND corruption a heterogeneous batch
	// triggers on the pinned NornicDB backend. Azure has no service-anchor
	// source today, so cloudResourceServiceAnchorFieldsAbsent's explicit
	// empty-value keys (aws_resource_service_anchor.go) are the correct
	// no-anchor values, just present rather than absent.
	applyCloudResourceServiceAnchorAbsentFields(row)
	// #12438 shape A': stamp the winning fact's scope/generation and verdicts.
	payloadcore.StampOwnerLiveness(row, env)
	payloadcore.StampOwnerAttributes(row, resource.ResourceType, env.Payload["attributes"])
	return row, uid, resourceID, true, nil
}

// azureNormalizedResourceIDForResource returns the preferred join/uid identity
// for a decoded azurev1.CloudResource: NormalizedResourceID when present,
// falling back to the required ARMResourceID otherwise. It mirrors the
// pre-typing azureNormalizedResourceID payload-map helper.
func azureNormalizedResourceIDForResource(resource azurev1.CloudResource) string {
	if normalized := payloadcore.DerefString(resource.NormalizedResourceID); normalized != "" {
		return normalized
	}
	return resource.ARMResourceID
}

type azureResourceMaterializationTiming struct {
	intent               reducercontract.Intent
	factCount            int
	nodeCount            int
	loadDuration         time.Duration
	extractDuration      time.Duration
	writeDuration        time.Duration
	retractedNodes       int
	retractDuration      time.Duration
	phasePublishDuration time.Duration
	totalDuration        time.Duration
}

func logAzureResourceMaterializationCompleted(ctx context.Context, timing azureResourceMaterializationTiming) {
	slog.InfoContext(
		ctx, "azure resource materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("fact_count", timing.factCount),
		slog.Int("node_count", timing.nodeCount),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("extract_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Int("retracted_node_count", timing.retractedNodes),
		slog.Float64("retract_duration_seconds", timing.retractDuration.Seconds()),
		slog.Float64("phase_publish_duration_seconds", timing.phasePublishDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
