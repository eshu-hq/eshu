// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/truth"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	// DNSRecordNodesNotReadyFailureClass classifies readiness deferral as
	// non-counting retryable in reducer_queue_readiness_sql.go so intents wait until
	// same-scope or sibling-scope CloudResource nodes commit.
	DNSRecordNodesNotReadyFailureClass = "dns_record_nodes_not_ready"

	dnsEvidenceSource = "reducer/cloud-dns"
	dnsRecordLabel    = "DNSRecord"
)

// DNSRecordStore persists generation-scoped DNS read-model rows and queries
// active sibling cloud resources within a provider account.
type DNSRecordStore interface {
	ReplaceGenerationRecords(ctx context.Context, scopeID, generationID string, records []clouddns.Record) error
	LoadActiveAccountResources(ctx context.Context, provider, accountID string) ([]clouddns.AccountResourceFact, error)
}

// SiblingScopeLister reports active or pending sibling resource scopes in the
// same provider account and whether their canonical CloudResource nodes phase
// has committed. When unset on Handler, Handler falls back to type-asserting Store.
type SiblingScopeLister interface {
	ListAccountSiblingScopes(ctx context.Context, provider, accountID, excludeScopeID string) ([]clouddns.AccountSiblingScope, error)
}

// DNSRecordGraphWriter projects canonical :DNSRecord nodes and closed-vocabulary
// IN_ZONE / ROUTES_TO graph edges without fabricating :CloudResource endpoints.
type DNSRecordGraphWriter interface {
	WriteDNSRecordNodes(ctx context.Context, nodes []map[string]any, scopeID, generationID, evidenceSource string) error
	WriteDNSRecordEdges(ctx context.Context, edges []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractDNSRecordEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	RetractStaleDNSRecordEdges(ctx context.Context, scopeID, generationID, evidenceSource string) error
	RetractStaleDNSRecordNodes(ctx context.Context, scopeID, generationID, evidenceSource string) error
}

// MaterializationDomainDefinition returns the additive domain contract for
// multi-cloud DNS record materialization.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainDNSRecordMaterialization,
		Summary: "materialize multi-cloud DNS records into Postgres read model and :DNSRecord / IN_ZONE / exact ROUTES_TO graph truth",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		CrossScopeDependencies: crossscope.DependenciesForRegistration(reducercontract.DomainDNSRecordMaterialization),
		TruthContract: truth.Contract{
			CanonicalKind: "dns_record_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// Handler reduces DomainDNSRecordMaterialization intents into Postgres and Neo4j.
type Handler struct {
	FactLoader           factload.FactLoader
	Store                DNSRecordStore
	GraphWriter          DNSRecordGraphWriter
	ReadinessLookup      gpphase.ReadinessLookup
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	SiblingScopes        SiblingScopeLister
	ReadinessWaits       crossscope.ReadinessWaitLedger
	ReadinessMaxWait     time.Duration
	Now                  func() time.Time
	Logger               *slog.Logger
	Tracer               trace.Tracer
	Instruments          *telemetry.Instruments
}

// Handle processes one DomainDNSRecordMaterialization reducer intent.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainDNSRecordMaterialization {
		return reducercontract.Result{}, fmt.Errorf("dns record materialization handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("dns record materialization fact loader is required")
	}
	if h.Store == nil {
		return reducercontract.Result{}, fmt.Errorf("dns record materialization store is required")
	}
	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerDNSRecordMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	loadStart := time.Now()
	envelopes, err := factload.LoadFactsForKinds(
		ctx, h.FactLoader, intent.ScopeID, intent.GenerationID,
		[]string{
			cloud.AWSDNSRecordFactKind,
			cloud.GCPDNSRecordFactKind,
			cloud.AzureDNSRecordFactKind,
			cloud.CloudflareDNSRecordFactKind,
			cloud.AWSResourceFactKind,
			cloud.GCPCloudResourceFactKind,
			cloud.AzureCloudResourceFactKind,
			cloud.CloudflareZoneFactKind,
		},
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for dns record materialization: %w", err)
	}
	loadDuration := time.Since(loadStart)

	if !h.cloudResourceNodesReady(intent, envelopes) {
		return reducercontract.Result{}, dnsRecordNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
		}
	}

	existingWait, waitFound, err := crossscope.ReadWait(ctx, h.ReadinessWaits, intent.ScopeID, reducercontract.DomainDNSRecordMaterialization, crossscope.ReadinessCycleAnchor(intent))
	if err != nil {
		return reducercontract.Result{}, err
	}

	extractStart := time.Now()
	decodedDNS, quarantined, err := decodeDNSRecordEnvelopes(envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx, h.Instruments, reducercontract.DomainDNSRecordMaterialization,
		intent.ScopeID, intent.GenerationID, quarantined,
	)

	accounts := collectDistinctProviderAccounts(decodedDNS)
	pendingSiblings, err := h.listPendingSiblingScopes(ctx, intent.ScopeID, accounts)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if len(pendingSiblings) > 0 && h.ReadinessWaits == nil {
		return reducercontract.Result{}, dnsRecordNodesNotReadyError{
			scopeID:      intent.ScopeID,
			generationID: intent.GenerationID,
			pendingCount: len(pendingSiblings),
		}
	}

	waitDecision, hasWait := h.evaluateSiblingWaitDecision(intent, existingWait, waitFound, pendingSiblings)
	if hasWait && !waitDecision.Commit {
		if err := h.applySiblingWaitDecision(ctx, intent, waitDecision); err != nil {
			return reducercontract.Result{}, err
		}
		if waitDecision.Defer {
			return reducercontract.Result{}, dnsRecordNodesNotReadyError{
				scopeID:      intent.ScopeID,
				generationID: intent.GenerationID,
				pendingCount: len(pendingSiblings),
			}
		}
		return reducercontract.Result{
			IntentID: intent.IntentID,
			Domain:   reducercontract.DomainDNSRecordMaterialization,
			Status:   reducercontract.ResultStatusSucceeded,
			EvidenceSummary: fmt.Sprintf(
				"dns sibling readiness wait settled in generation %s; %d pending sibling(s) expired",
				intent.GenerationID, len(pendingSiblings),
			),
			SubSignals: factdecode.InputInvalidSubSignals(inputInvalidCount),
		}, nil
	}

	joinIdx, err := h.buildDNSJoinIndex(ctx, intent.ScopeID, envelopes, accounts)
	if err != nil {
		return reducercontract.Result{}, err
	}

	pgRecords, nodeRows, edgeRows, tally := buildMaterializedDNSRows(intent, decodedDNS, joinIdx, quarantined)
	extractDuration := time.Since(extractStart)

	if err := h.Store.ReplaceGenerationRecords(ctx, intent.ScopeID, intent.GenerationID, pgRecords); err != nil {
		return reducercontract.Result{}, fmt.Errorf("replace generation dns records in postgres: %w", err)
	}

	recommit := crossscope.CommittedInGeneration(existingWait, waitFound, intent.GenerationID)
	writeDuration, retractDuration, skipRetract, err := h.syncGraph(ctx, intent, nodeRows, edgeRows, recommit)
	if err != nil {
		return reducercontract.Result{}, err
	}

	if hasWait {
		if err := h.applySiblingWaitDecision(ctx, intent, waitDecision); err != nil {
			return reducercontract.Result{}, err
		}
		if waitDecision.Defer {
			return reducercontract.Result{}, dnsRecordNodesNotReadyError{
				scopeID:      intent.ScopeID,
				generationID: intent.GenerationID,
				pendingCount: len(pendingSiblings),
			}
		}
	}

	h.recordMetrics(ctx, tally)
	h.logCompletion(ctx, intent, tally, inputInvalidCount, skipRetract, loadDuration, extractDuration, writeDuration, retractDuration, time.Since(totalStart))

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainDNSRecordMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		CanonicalWrites: len(nodeRows) + len(edgeRows),
		EvidenceSummary: fmt.Sprintf(
			"materialized %d DNS record(s) and %d graph edge(s); %d input_invalid fact(s) quarantined",
			tally.totalMaterialized, tally.totalEdges, inputInvalidCount,
		),
		SubSignals: factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

func (h Handler) buildDNSJoinIndex(
	ctx context.Context,
	scopeID string,
	envelopes []facts.Envelope,
	accounts []providerAccountKey,
) (*resourceJoinIndex, error) {
	joinIdx := newResourceJoinIndex()
	for _, env := range envelopes {
		joinIdx.indexEnvelope(env)
	}
	for _, pair := range accounts {
		accountResources, err := h.Store.LoadActiveAccountResources(ctx, pair.provider, pair.accountID)
		if err != nil {
			return nil, fmt.Errorf("load active account resources for dns join (%s/%s): %w", pair.provider, pair.accountID, err)
		}
		joinIdx.indexAccountResourceFacts(accountResources, scopeID)
	}
	return joinIdx, nil
}

func (h Handler) syncGraph(
	ctx context.Context,
	intent reducercontract.Intent,
	nodeRows []map[string]any,
	edgeRows []map[string]any,
	forceRetract bool,
) (writeDuration, retractDuration time.Duration, skipRetract bool, err error) {
	if h.GraphWriter == nil {
		return 0, 0, true, nil
	}
	sameGenRefresh := forceRetract || intent.AttemptCount > 1 || strings.TrimSpace(intent.RequeueReason) != ""
	writeStart := time.Now()
	if err := h.GraphWriter.WriteDNSRecordNodes(ctx, nodeRows, intent.ScopeID, intent.GenerationID, dnsEvidenceSource); err != nil {
		return 0, 0, false, fmt.Errorf("write canonical dns record nodes: %w", err)
	}
	if sameGenRefresh {
		retractStart := time.Now()
		if err := h.GraphWriter.RetractDNSRecordEdges(ctx, []string{intent.ScopeID}, intent.GenerationID, dnsEvidenceSource); err != nil {
			return 0, 0, false, fmt.Errorf("retract dns record edges before refresh: %w", err)
		}
		retractDuration += time.Since(retractStart)
	}
	if err := h.GraphWriter.WriteDNSRecordEdges(ctx, edgeRows, intent.ScopeID, intent.GenerationID, dnsEvidenceSource); err != nil {
		return 0, retractDuration, false, fmt.Errorf("write canonical dns record edges: %w", err)
	}
	writeDuration = time.Since(writeStart) - retractDuration

	if !sameGenRefresh {
		skipRetract, err = h.shouldSkipRetract(ctx, intent)
		if err != nil {
			return writeDuration, 0, false, err
		}
		if skipRetract {
			return writeDuration, 0, true, nil
		}
	}
	retractStart := time.Now()
	if !sameGenRefresh {
		if err := h.GraphWriter.RetractStaleDNSRecordEdges(ctx, intent.ScopeID, intent.GenerationID, dnsEvidenceSource); err != nil {
			return writeDuration, retractDuration, false, fmt.Errorf("retract stale dns record edges: %w", err)
		}
	}
	if err := h.GraphWriter.RetractStaleDNSRecordNodes(ctx, intent.ScopeID, intent.GenerationID, dnsEvidenceSource); err != nil {
		return writeDuration, retractDuration, false, fmt.Errorf("retract stale dns record nodes: %w", err)
	}
	retractDuration += time.Since(retractStart)
	return writeDuration, retractDuration, false, nil
}

func (h Handler) cloudResourceNodesReady(intent reducercontract.Intent, envelopes []facts.Envelope) bool {
	if h.ReadinessLookup == nil {
		return true
	}
	var hasAWS, hasGCP, hasAzure, hasCloudflare bool
	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.AWSResourceFactKind:
			hasAWS = true
		case cloud.GCPCloudResourceFactKind:
			hasGCP = true
		case cloud.AzureCloudResourceFactKind:
			hasAzure = true
		case cloud.CloudflareZoneFactKind, cloud.CloudflareDNSRecordFactKind:
			hasCloudflare = true
		}
	}
	checks := []struct {
		present bool
		prefix  string
	}{
		{present: hasAWS, prefix: "aws_resource_materialization:"},
		{present: hasGCP, prefix: "gcp_resource_materialization:"},
		{present: hasAzure, prefix: "azure_resource_materialization:"},
		{present: hasCloudflare, prefix: "cloudflare_resource_materialization:"},
	}
	for _, c := range checks {
		if !c.present {
			continue
		}
		key, ok := gpphase.KeyFromScope(intent.ScopeID, intent.GenerationID, []string{c.prefix + intent.ScopeID}, gpphase.KeyspaceCloudResourceUID)
		if !ok {
			return false
		}
		ready, found := h.ReadinessLookup(key, gpphase.PhaseCanonicalNodesCommitted)
		if !found || !ready {
			return false
		}
	}
	return true
}

func (h Handler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 || strings.TrimSpace(intent.RequeueReason) != "" {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for dns record retract: %w", err)
	}
	return !hasPrior, nil
}

func (h Handler) recordMetrics(ctx context.Context, tally dnsTally) {
	if h.Instruments == nil {
		return
	}
	for _, provider := range []string{providerAWS, providerGCP, providerAzure, providerCloudflare} {
		h.Instruments.RecordDNSRecordMaterializationRecordOutcome(ctx, provider, "materialized", int64(tally.records[provider]))
		h.Instruments.RecordDNSRecordMaterializationRecordOutcome(ctx, provider, "fingerprinted", int64(tally.fingerprinted[provider]))
		h.Instruments.RecordDNSRecordMaterializationRecordOutcome(ctx, provider, "skipped_invalid", int64(tally.skippedInvalid[provider]))
		h.Instruments.RecordDNSRecordMaterializationEdgeOutcome(ctx, provider, "in_zone", int64(tally.inZoneEdges[provider]))
		h.Instruments.RecordDNSRecordMaterializationEdgeOutcome(ctx, provider, "routes_to", int64(tally.routesToEdges[provider]))
		h.Instruments.RecordDNSRecordMaterializationEdgeOutcome(ctx, provider, "zone_unresolved", int64(tally.zoneUnresolved[provider]))
		h.Instruments.RecordDNSRecordMaterializationEdgeOutcome(ctx, provider, "target_unresolved", int64(tally.targetUnresolved[provider]))
		h.Instruments.RecordDNSRecordMaterializationEdgeOutcome(ctx, provider, "target_ambiguous", int64(tally.targetAmbiguous[provider]))
	}
}

func (h Handler) logCompletion(
	ctx context.Context,
	intent reducercontract.Intent,
	tally dnsTally,
	inputInvalidCount int,
	skipRetract bool,
	loadDuration, extractDuration, writeDuration, retractDuration, totalDuration time.Duration,
) {
	slog.InfoContext(
		ctx, "dns record materialization completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(intent.Domain)),
		slog.Int("materialized_records", tally.totalMaterialized),
		slog.Int("materialized_edges", tally.totalEdges),
		slog.Int("input_invalid_count", inputInvalidCount),
		slog.Bool("skip_retract", skipRetract),
		slog.Int64("load_ms", loadDuration.Milliseconds()),
		slog.Int64("extract_ms", extractDuration.Milliseconds()),
		slog.Int64("write_ms", writeDuration.Milliseconds()),
		slog.Int64("retract_ms", retractDuration.Milliseconds()),
		slog.Int64("total_ms", totalDuration.Milliseconds()),
	)
}

func (h Handler) nowTime() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func (h Handler) evaluateSiblingWaitDecision(
	intent reducercontract.Intent,
	existingWait crossscope.ReadinessWait,
	waitFound bool,
	pendingSiblings []string,
) (crossscope.WaitDecision, bool) {
	if h.ReadinessWaits == nil || (len(pendingSiblings) == 0 && (!waitFound || existingWait.Cleared())) {
		return crossscope.WaitDecision{Commit: true}, false
	}
	return crossscope.DecideWait(crossscope.WaitInput{
		Existing:       existingWait,
		Found:          waitFound,
		ScopeID:        intent.ScopeID,
		Domain:         reducercontract.DomainDNSRecordMaterialization,
		GenerationID:   intent.GenerationID,
		CycleStartedAt: intent.CycleStartedAt,
		Missing:        pendingSiblings,
		Now:            h.nowTime(),
		MaxWait:        h.ReadinessMaxWait,
	}), true
}

func (h Handler) applySiblingWaitDecision(
	ctx context.Context,
	intent reducercontract.Intent,
	decision crossscope.WaitDecision,
) error {
	if err := crossscope.ApplyWaitDecision(
		ctx, h.ReadinessWaits, decision, intent.ScopeID, reducercontract.DomainDNSRecordMaterialization,
	); err != nil {
		return err
	}
	if decision.Outcome != "" {
		if h.Instruments != nil && h.Instruments.ReducerReadinessWaits != nil {
			h.Instruments.ReducerReadinessWaits.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainDNSRecordMaterialization)),
				telemetry.AttrOutcome(decision.Outcome),
			))
		}
		if h.Logger != nil {
			h.Logger.InfoContext(ctx, "dns record sibling readiness wait evaluated",
				log.ScopeID(intent.ScopeID),
				log.GenerationID(intent.GenerationID),
				log.Domain(string(reducercontract.DomainDNSRecordMaterialization)),
				slog.String("outcome", decision.Outcome),
				slog.Int("missing_count", len(decision.Row.MissingKeys)),
				slog.Duration("elapsed", decision.Elapsed),
			)
		}
	}
	return nil
}

type dnsRecordNodesNotReadyError struct {
	scopeID      string
	generationID string
	pendingCount int
}

func (e dnsRecordNodesNotReadyError) Error() string {
	if e.pendingCount > 0 {
		return fmt.Sprintf(
			"%d sibling cloud scope(s) pending or uncommitted canonical nodes for dns scope %s generation %s",
			e.pendingCount, e.scopeID, e.generationID,
		)
	}
	return fmt.Sprintf("canonical cloud resource nodes not committed for scope %s generation %s", e.scopeID, e.generationID)
}

func (dnsRecordNodesNotReadyError) Retryable() bool { return true }

func (dnsRecordNodesNotReadyError) FailureClass() string {
	return DNSRecordNodesNotReadyFailureClass
}
