// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/manifestdep"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// ActivePackageOwnershipFactLoader exposes the cross-scope package-registry
// facts needed to resolve an import coordinate to its owning repository:
// package identity facts plus exact/derived ownership and publication
// correlation facts. The loader is bounded by the active package-registry
// generation, never the file corpus, so the code-import projection inherits the
// same cost profile as the #3598 package-consumption join.
type ActivePackageOwnershipFactLoader interface {
	ListActivePackageOwnershipFacts(ctx context.Context) ([]facts.Envelope, error)
}

// scopeCodeImportFileFactLoader is an optional narrow loader implemented by the
// Postgres FactStore (#12994) that projects each scope-local "file" payload in
// SQL to repo_id, relative_path, optional language, parsed_file_data->imports,
// and (on manifest basenames) parsed_file_data->variables.
type scopeCodeImportFileFactLoader interface {
	ListScopeCodeImportFileFacts(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, error)
}

// ActiveInTreeManifestOwnerLoader exposes active in-tree package manifest
// owner declarations (package.json, pom.xml, composer.json, pyproject.toml)
// across indexed repositories so manifest dependencies and code imports resolve
// without requiring an external package-registry collector (issue #12707).
type ActiveInTreeManifestOwnerLoader interface {
	ListActiveInTreeManifestOwners(ctx context.Context) ([]manifestdep.OwnerDeclaration, error)
}

// InTreeManifestOwnerLoader reports whether loader provides active in-tree manifest owner declarations.
func InTreeManifestOwnerLoader(loader factload.FactLoader) ActiveInTreeManifestOwnerLoader {
	if loader == nil {
		return nil
	}
	manifestLoader, _ := loader.(ActiveInTreeManifestOwnerLoader)
	return manifestLoader
}

// CodeImportOwnershipLoader reports whether the wired factload.FactLoader can serve the
// bounded cross-scope package-ownership facts the code-import projection needs.
// The default reducer binary wires the Postgres FactStore, which satisfies the
// interface; test doubles and fact-only profiles that do not implement it leave
// the code-import domain unregistered so no intent is silently dropped.
func CodeImportOwnershipLoader(loader factload.FactLoader) (ActivePackageOwnershipFactLoader, bool) {
	if loader == nil {
		return nil, false
	}
	owner, ok := loader.(ActivePackageOwnershipFactLoader)
	return owner, ok
}

// CodeImportRepoEdgeHandler projects repo-to-repo DEPENDS_ON edges from per-file
// external import sources correlated to package-registry ownership (issue
// #3642). It runs in the git-repository scope so the per-file `file` facts that
// carry import identity are scope-local; owner identity is resolved from
// cross-scope package-registry facts through the sanctioned (ecosystem, name)
// join used by #3598.
//
// The handler emits durable repo-dependency projection intents through the
// shared crossrepo.RepoDependencyIntentWriter lane; the existing repo-dependency
// projection runner drains them into canonical DEPENDS_ON edges with an
// idempotent MERGE keyed on (source_repo, target_repo). When the intent writer
// or the ownership loader is nil the handler is a no-op, so a deployment without
// package-registry ingestion stays unaffected.
type CodeImportRepoEdgeHandler struct {
	FactLoader                 factload.FactLoader
	OwnershipLoader            ActivePackageOwnershipFactLoader
	ManifestOwnerLoader        ActiveInTreeManifestOwnerLoader
	RepoDependencyIntentWriter crossrepo.RepoDependencyIntentWriter
	Instruments                *telemetry.Instruments
	Tracer                     trace.Tracer
	// Now overrides the wall clock for deterministic intent created_at in tests.
	Now func() time.Time
}

// Handle executes code-import repo-edge projection for one git-repository scope.
func (h CodeImportRepoEdgeHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainCodeImportRepoEdge {
		return reducercontract.Result{}, fmt.Errorf(
			"code_import_repo_edge handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("code import repo edge fact loader is required")
	}

	var span trace.Span
	if h.tracerStartSkippable() {
		ctx, span = h.Tracer.Start(ctx, telemetry.SpanCodeImportRepoEdge)
		defer span.End()
	}

	if h.RepoDependencyIntentWriter == nil || (h.OwnershipLoader == nil && h.ManifestOwnerLoader == nil) {
		return h.skippedResult(intent, "code import repo edge writer or ownership loader not wired"), nil
	}

	// Load-split attribution (#11082): the ownership load is a fleet-wide
	// scan while the file load is scope-local, so a slow item must name its
	// load. Each step records its span attribute as soon as it finishes, so
	// a hang between the two loads still leaves the completed step
	// attributed on the span (#11096). Both durations and the ownership row
	// count also ride the completion log; no new metric family is added.
	fileLoadStart := time.Now()
	fileEnvelopes, fileLoadMode, err := h.loadScopeFileFacts(ctx, intent.ScopeID, intent.GenerationID)
	fileLoad := time.Since(fileLoadStart)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load file facts for code import repo edge: %w", err)
	}
	if span != nil {
		span.SetAttributes(
			attribute.Int64("eshu.reducer.code_import_repo_edge.file_load_ms", fileLoad.Milliseconds()),
			attribute.String("eshu.reducer.code_import_repo_edge.file_load_mode", fileLoadMode),
		)
	}

	var (
		ownershipEnvelopes []facts.Envelope
		ownershipLoad      time.Duration
		quarantined        []factdecode.QuarantinedFact
		owners             codeImportOwnerIndex
	)
	if h.OwnershipLoader != nil {
		ownershipLoadStart := time.Now()
		ownershipEnvelopes, err = h.OwnershipLoader.ListActivePackageOwnershipFacts(ctx)
		ownershipLoad = time.Since(ownershipLoadStart)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("load active package ownership facts: %w", err)
		}
		if span != nil {
			span.SetAttributes(
				attribute.Int64("eshu.reducer.code_import_repo_edge.ownership_load_ms", ownershipLoad.Milliseconds()),
				attribute.Int("eshu.reducer.code_import_repo_edge.ownership_rows", len(ownershipEnvelopes)),
			)
		}
		var (
			ownershipDecisions     []correlation.PackageSourceDecision
			publicationDecisions   []correlation.PackagePublicationDecision
			ownershipQuarantined   []factdecode.QuarantinedFact
			publicationQuarantined []factdecode.QuarantinedFact
		)
		ownershipDecisions, ownershipQuarantined, err = decodePackageOwnershipCorrelationDecisions(ownershipEnvelopes)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("decode package ownership correlations: %w", err)
		}
		publicationDecisions, publicationQuarantined, err = decodePackagePublicationCorrelationDecisions(ownershipEnvelopes)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("decode package publication correlations: %w", err)
		}
		quarantined = append(ownershipQuarantined, publicationQuarantined...)
		owners = buildCodeImportOwnerIndex(
			ownershipEnvelopes,
			ownershipDecisions,
			publicationDecisions,
		)
	}
	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx,
		h.Instruments,
		reducercontract.DomainCodeImportRepoEdge,
		intent.ScopeID,
		intent.GenerationID,
		quarantined,
	)

	var (
		manifestOwners        manifestdep.OwnerIndex
		manifestUpsertIntents []sharedintent.Row
		manifestRefresh       []sharedintent.Row
		manifestCounts        manifestdep.Counts
		manifestRefreshCounts manifestdep.RefreshCounts
	)
	if h.ManifestOwnerLoader != nil {
		manifestOwnerDecls, manifestErr := h.ManifestOwnerLoader.ListActiveInTreeManifestOwners(ctx)
		if manifestErr != nil {
			return reducercontract.Result{}, fmt.Errorf("load active in-tree manifest owners: %w", manifestErr)
		}
		manifestOwners = manifestdep.BuildOwnerIndex(manifestOwnerDecls)
		owners = mergeManifestOwnersIntoCodeImportIndex(owners, manifestOwners)
		manifestInput := manifestdep.RepoDependencyInput{
			ScopeID:       intent.ScopeID,
			GenerationID:  intent.GenerationID,
			SourceRunID:   manifestdep.SourceRunID(intent.ScopeID),
			CreatedAt:     h.now(),
			FileEnvelopes: fileEnvelopes,
			Owners:        manifestOwners,
		}
		manifestUpsertIntents, manifestCounts = manifestdep.BuildRepoDependencyIntents(manifestInput)
		manifestRefresh, manifestRefreshCounts = manifestdep.BuildRepoEdgeRefreshIntents(manifestInput)
	}

	edgeInput := CodeImportRepoDependencyInput{
		ScopeID:       intent.ScopeID,
		GenerationID:  intent.GenerationID,
		SourceRunID:   codeImportRepoEdgeSourceRunID(intent.ScopeID),
		CreatedAt:     h.now(),
		FileEnvelopes: fileEnvelopes,
		Owners:        owners,
	}

	counts := classifyCodeImportEdges(edgeInput)
	upsertIntents := BuildCodeImportRepoDependencyIntents(edgeInput)
	// Refresh-first: consumers that appear in this full snapshot but resolve no
	// owner this generation must still reprocess so the shared lane retracts any
	// projection/code-imports edge they held in a prior generation. Without these
	// the stale DEPENDS_ON edge would persist because the upsert build emits
	// nothing for them (mirrors the #3598 package-consumption refresh pattern).
	refreshIntents := BuildCodeImportRepoEdgeRefreshIntents(edgeInput)

	h.emitCounters(ctx, counts, len(upsertIntents))
	if len(refreshIntents) > 0 {
		h.emitRefreshCounter(ctx, len(refreshIntents))
	}
	h.logCompleted(ctx, intent, counts, len(upsertIntents), manifestCounts, manifestRefreshCounts, fileLoadMode, fileLoad, ownershipLoad, len(ownershipEnvelopes))

	intents := slices.Concat(upsertIntents, refreshIntents, manifestUpsertIntents, manifestRefresh)
	if len(intents) == 0 {
		return h.succeededResult(intent, counts, 0, manifestCounts, manifestRefreshCounts, inputInvalidCount), nil
	}
	if err := h.RepoDependencyIntentWriter.UpsertIntents(ctx, intents); err != nil {
		return reducercontract.Result{}, fmt.Errorf("upsert code import repo dependency intents: %w", err)
	}
	return h.succeededResult(intent, counts, len(upsertIntents), manifestCounts, manifestRefreshCounts, inputInvalidCount), nil
}

func (h CodeImportRepoEdgeHandler) loadScopeFileFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, string, error) {
	if loader, ok := h.FactLoader.(scopeCodeImportFileFactLoader); ok {
		envelopes, err := loader.ListScopeCodeImportFileFacts(ctx, scopeID, generationID)
		if err != nil {
			return nil, "projected_file_payload", factload.ClassifyFactLoadError(err)
		}
		return envelopes, "projected_file_payload", nil
	}
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		scopeID,
		generationID,
		[]string{factload.FactKindFile},
	)
	if err != nil {
		return nil, "full_file_payload", err
	}
	return envelopes, "full_file_payload", nil
}

func (h CodeImportRepoEdgeHandler) tracerStartSkippable() bool {
	return h.Tracer != nil
}

func (h CodeImportRepoEdgeHandler) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func (h CodeImportRepoEdgeHandler) skippedResult(intent reducercontract.Intent, reason string) reducercontract.Result {
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainCodeImportRepoEdge,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: reason,
	}
}

func (h CodeImportRepoEdgeHandler) succeededResult(
	intent reducercontract.Intent,
	counts codeImportEdgeCounts,
	written int,
	manifestCounts manifestdep.Counts,
	manifestRefreshCounts manifestdep.RefreshCounts,
	inputInvalidCount int,
) reducercontract.Result {
	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainCodeImportRepoEdge,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"code import edges considered=%d written=%d skipped_relative=%d skipped_unresolved=%d skipped_ambiguous=%d skipped_no_owner=%d skipped_self=%d skipped_malformed_file=%d manifest_considered=%d manifest_written=%d manifest_skipped_ambiguous=%d manifest_skipped_no_owner=%d manifest_skipped_self=%d manifest_skipped_malformed_file=%d manifest_refresh_skipped_malformed_file=%d",
			counts.considered,
			written,
			counts.skippedRelative,
			counts.skippedUnresolved,
			counts.skippedAmbiguous,
			counts.skippedNoOwner,
			counts.skippedSelf,
			counts.skippedMalformedFile,
			manifestCounts.Considered,
			manifestCounts.Written,
			manifestCounts.SkippedAmbiguous,
			manifestCounts.SkippedNoOwner,
			manifestCounts.SkippedSelf,
			manifestCounts.SkippedMalformedFile,
			manifestRefreshCounts.SkippedMalformedFile,
		),
		SubSignals: factdecode.InputInvalidSubSignals(inputInvalidCount),
	}
}

func (h CodeImportRepoEdgeHandler) emitCounters(ctx context.Context, counts codeImportEdgeCounts, written int) {
	if h.Instruments == nil {
		return
	}
	add := func(outcome string, value int) {
		if value <= 0 {
			return
		}
		h.Instruments.CodeImportRepoEdges.Add(
			ctx,
			int64(value),
			metric.WithAttributes(
				telemetry.AttrDomain(string(reducercontract.DomainRepoDependency)),
				telemetry.AttrOutcome(outcome),
			),
		)
	}
	add("considered", counts.considered)
	add("written", written)
	add("skipped_relative", counts.skippedRelative)
	add("skipped_unresolved", counts.skippedUnresolved)
	add("skipped_ambiguous", counts.skippedAmbiguous)
	add("skipped_no_owner", counts.skippedNoOwner)
	add("skipped_self", counts.skippedSelf)
	// A "file" fact whose outer envelope failed the codegraph decode seam
	// (missing repo_id/relative_path, or a non-object parsed_file_data) is
	// counted here so the accuracy hole issue #4749 closes has an
	// operator-visible signal on the existing eshu_dp_code_import_repo_edges_total
	// counter (bounded outcome label), not a silent skip.
	add("skipped_malformed_file", counts.skippedMalformedFile)
}

// emitRefreshCounter records the number of retract-only refresh intents
// emitted for consumers that produced no upsert edge this generation.
func (h CodeImportRepoEdgeHandler) emitRefreshCounter(ctx context.Context, count int) {
	if h.Instruments == nil || count <= 0 {
		return
	}
	h.Instruments.CodeImportRepoEdges.Add(
		ctx,
		int64(count),
		metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainRepoDependency)),
			telemetry.AttrOutcome("refreshed_no_owner"),
		),
	)
}

func (h CodeImportRepoEdgeHandler) logCompleted(
	ctx context.Context,
	intent reducercontract.Intent,
	counts codeImportEdgeCounts,
	written int,
	manifestCounts manifestdep.Counts,
	manifestRefreshCounts manifestdep.RefreshCounts,
	fileLoadMode string,
	fileLoad time.Duration,
	ownershipLoad time.Duration,
	ownershipRows int,
) {
	slog.InfoContext(
		ctx, "code import repo edge projection completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainCodeImportRepoEdge)),
		slog.Int("considered", counts.considered),
		slog.Int("written", written),
		slog.Int("skipped_relative", counts.skippedRelative),
		slog.Int("skipped_unresolved", counts.skippedUnresolved),
		slog.Int("skipped_ambiguous", counts.skippedAmbiguous),
		slog.Int("skipped_no_owner", counts.skippedNoOwner),
		slog.Int("skipped_self", counts.skippedSelf),
		slog.Int("manifest_considered", manifestCounts.Considered),
		slog.Int("manifest_written", manifestCounts.Written),
		slog.Int("manifest_skipped_ambiguous", manifestCounts.SkippedAmbiguous),
		slog.Int("manifest_skipped_no_owner", manifestCounts.SkippedNoOwner),
		slog.Int("manifest_skipped_self", manifestCounts.SkippedSelf),
		slog.Int("manifest_skipped_malformed_file", manifestCounts.SkippedMalformedFile),
		slog.Int("manifest_refresh_skipped_malformed_file", manifestRefreshCounts.SkippedMalformedFile),
		slog.String("file_load_mode", fileLoadMode),
		slog.Duration("file_load", fileLoad),
		slog.Duration("ownership_load", ownershipLoad),
		slog.Int("ownership_rows", ownershipRows),
	)
}

// codeImportRepoEdgeSourceRunID returns a deterministic acceptance source-run id
// for code-import repo-dependency intents. It is a stable function of the git
// scope ONLY, deliberately excluding the generation, so re-projecting the same
// scope in a new generation reuses the same shared-projection acceptance key and
// the repo-dependency lane treats the new edge as a refresh of the prior edge.
// It mirrors packageConsumptionRepoEdgeSourceRunID for the same reason.
func codeImportRepoEdgeSourceRunID(scopeID string) string {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return "code_import_repo_dependency"
	}
	return "code_import_repo_dependency:" + scopeID
}
