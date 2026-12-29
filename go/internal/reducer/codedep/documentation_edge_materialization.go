// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codedep

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/handle"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const documentationEvidenceSource = "reducer/documentation"

// DocumentationEvidenceSource returns the evidence-source tag stamped on
// documentation DOCUMENTS and DOCUMENTS_REPO edges by
// DocumentationEdgeMaterializationHandler.
func DocumentationEvidenceSource() string {
	return documentationEvidenceSource
}

// DocumentationEdgeMaterializationHandler projects DOCUMENTS edges from exact
// documentation entity mentions to the code entities, workloads, cloud
// resources, or repositories they resolve to (issue #2231), plus
// DOCUMENTS_REPO edges from structured documentation repository links
// (#12263). It owns identity-only DocumentationSection nodes; section
// bodies stay in the Postgres content/fact store (design 430).
type DocumentationEdgeMaterializationHandler struct {
	FactLoader           factload.FactLoader
	EdgeWriter           sharedintent.EdgeWriter
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	// Instruments records the eshu_dp_reducer_input_invalid_facts_total
	// counter for a documentation_entity_mention fact quarantined by the
	// typed decode seam (Contract System v1 Wave 4e). A nil Instruments is a
	// no-op: the counter is skipped but the quarantine still surfaces
	// through Result.SubSignals and the structured error log.
	Instruments    *telemetry.Instruments
	ScopeRepos     handle.ScopeRepos    // Nil resolves graph-wide (#5385).
	WorkloadLookup handle.SiblingReader // Nil keeps legacy rows (#5385).
	// DocumentGraph writes the generation's DocumentationDocument nodes and
	// their AlertRule DOCUMENTED_IN bridge after the DOCUMENTS edges (#12263).
	// cmd/reducer always wires it; nil, in handler tests only, writes no
	// document nodes.
	DocumentGraph *docgraph.Projector
}

// Handle executes the documentation edge materialization path.
func (h DocumentationEdgeMaterializationHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainDocumentationMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"documentation materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("documentation materialization fact loader is required")
	}
	if h.EdgeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("documentation materialization edge writer is required")
	}

	slog.InfoContext(
		ctx, "documentation materialization started",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(intent.Domain)),
	)

	envelopes, err := loadDocumentationMaterializationFacts(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for documentation materialization: %w", err)
	}

	deltaScope, deltaQuarantined, err := buildDocumentationDeltaScopeWithQuarantine(envelopes, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("build documentation delta scope: %w", err)
	}
	rows, mentionQuarantined, err := ExtractDocumentationEdgeRowsWithQuarantine(envelopes, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("extract documentation edge rows: %w", err)
	}
	rows, err = h.resolveWorkloadTargets(ctx, intent, rows)
	if err != nil {
		return reducercontract.Result{}, err
	}
	linkRows, linkQuarantined, err := docgraph.LinkEdgeRows(envelopes, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("extract documentation link rows: %w", err)
	}
	rows = append(rows, linkRows...)
	quarantined := append(append(deltaQuarantined, mentionQuarantined...), linkQuarantined...)
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainDocumentationMaterialization, intent.ScopeID, intent.GenerationID, quarantined)

	skipRetract, err := h.shouldSkipDocumentationRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	if !skipRetract {
		if err := h.EdgeWriter.RetractEdges(
			ctx,
			reducercontract.DomainDocumentationEdges,
			buildDocumentationRetractRows([]string{intent.ScopeID}, deltaScope),
			documentationEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract canonical documentation edges: %w", err)
		}
	}

	writeRows := buildDocumentationIntentRows(rows, intent.ScopeID)
	if len(writeRows) > 0 {
		if _, err := h.EdgeWriter.WriteEdges(
			ctx,
			reducercontract.DomainDocumentationEdges,
			writeRows,
			documentationEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical documentation edges: %w", err)
		}
	}
	if h.DocumentGraph != nil {
		if _, err := h.DocumentGraph.Project(ctx, envelopes, intent.ScopeID, intent.GenerationID, docgraph.DeltaDocuments{
			Delta:       deltaScope.hasDelta,
			DocumentIDs: deltaScope.documentIDs,
		}); err != nil {
			return reducercontract.Result{}, err
		}
	}

	slog.InfoContext(
		ctx, "documentation materialization completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.Int("edge_count", len(writeRows)),
	)

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainDocumentationMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("materialized %d canonical documentation edges", len(writeRows)),
		CanonicalWrites: len(writeRows),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

func (h DocumentationEdgeMaterializationHandler) shouldSkipDocumentationRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for documentation retract: %w", err)
	}
	return !hasPrior, nil
}

// ExtractDocumentationEdgeRows builds DOCUMENTS edge rows from documentation
// entity mention facts. Only a mention whose ResolutionStatus is exact and that
// carries exactly one candidate ref produces an edge; ambiguous, unmatched, and
// multi-candidate mentions do not, preserving correlation truth. A candidate
// whose kind is service is skipped because no Service graph node exists.
//
// It keeps its pre-typing error-free signature (no quarantine slice, no
// error) because it is the entry point the existing table tests
// (documentation_edge_materialization_test.go) exercise directly; it
// delegates to ExtractDocumentationEdgeRowsWithQuarantine and discards the
// quarantine/error results, mirroring the kubernetes_live wave's
// BuildKubernetesCorrelationDecisions pattern.
//
// TEST-ONLY SHIM — no production caller. The reducer intent path
// (DocumentationEdgeMaterializationHandler.Handle) calls
// ExtractDocumentationEdgeRowsWithQuarantine directly so it can propagate a
// fatal decode error and record quarantines; this wrapper's discard of both
// exists solely to serve the pre-existing single-return table tests. Do NOT
// wire this into a production path: because it drops the error, a fatal
// decode failure (an unsupported schema major, escalated by
// factdecode.PartitionDecodeFailures) would surface as silently truncated rows. A
// production consumer MUST call the WithQuarantine variant and handle its
// error. TestExtractDocumentationEdgeRowsUnsupportedMajorIsFatal covers the
// fatal path on the WithQuarantine function.
func ExtractDocumentationEdgeRows(envelopes []facts.Envelope, scopeID string) []map[string]any {
	rows, _, _ := ExtractDocumentationEdgeRowsWithQuarantine(envelopes, scopeID)
	return rows
}

// ExtractDocumentationEdgeRowsWithQuarantine is the typed-decode counterpart
// of ExtractDocumentationEdgeRows (Contract System v1 Wave 4e): it decodes
// each documentation_entity_mention envelope through the sdk/go/factschema
// seam (schemadecode.DecodeDocumentationEntityMention) instead of raw payloadcore.PayloadStr/
// payloadcore.MapSlice map lookups. A mention fact missing its required document_id, section_id,
// or resolution_status field is quarantined per-fact via
// factdecode.PartitionDecodeFailures rather than the pre-typing behavior of silently
// skipping the fact via the old `if targetID == "" || documentID == "" ||
// sectionID == "" { continue }` check (a missing key and a present-but-empty
// key were indistinguishable, and neither produced any operator signal).
// Every valid mention in the same batch still projects. An unsupported schema
// major is classified input_invalid by the contracts module (decodeLatestMajor
// tags it ClassificationInputInvalid), but factdecode.PartitionDecodeFailures escalates
// the ErrUnsupportedSchemaMajor sentinel to a FATAL error — isQuarantine=false,
// non-nil error returned here — so version skew fails the whole intent for
// durable triage rather than being quarantined per-fact and silently skipped
// (it can succeed once the reducer supports the major).
func ExtractDocumentationEdgeRowsWithQuarantine(envelopes []facts.Envelope, scopeID string) ([]map[string]any, []factdecode.QuarantinedFact, error) {
	rows := make([]map[string]any, 0)
	var quarantined []factdecode.QuarantinedFact
	seen := make(map[string]struct{})
	for _, env := range envelopes {
		if env.FactKind != docs.EntityMentionFactKind || env.IsTombstone {
			continue
		}
		mention, err := schemadecode.DecodeDocumentationEntityMention(env)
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
		if mention.ResolutionStatus != docs.MentionResolutionExact {
			continue
		}
		if len(mention.CandidateRefs) != 1 {
			continue
		}
		ref := mention.CandidateRefs[0]
		targetID := strings.TrimSpace(evidenceRefString(ref.ID))
		targetKind := strings.TrimSpace(evidenceRefString(ref.Kind))
		// Trim document_id/section_id/mention_kind exactly where the pre-typing
		// raw path did: payloadcore.PayloadStr returned strings.TrimSpace(fmt.Sprint(val))
		// (candidate_loader.go), so a surrounding-whitespace value was trimmed
		// before the empty check AND before the value flowed into the section
		// node uid. Preserving the trim here keeps the projected graph identity
		// byte-identical to pre-typing — a padded-but-non-empty "  doc1  "
		// still yields docsection:doc1|... rather than docsection:  doc1  |...,
		// and a whitespace-only value trims to "" and skips the edge below,
		// exactly as the raw path did. document_id/section_id are REQUIRED on
		// the typed struct, so an ABSENT key already quarantined above; a
		// PRESENT-but-empty (or whitespace-only) value is a valid decode that
		// still produces no edge here.
		documentID := strings.TrimSpace(mention.DocumentID)
		sectionID := strings.TrimSpace(mention.SectionID)
		if targetID == "" || documentID == "" || sectionID == "" {
			continue
		}
		if targetKind == "service" {
			continue
		}

		sectionUID := documentationSectionNodeUID(documentID, sectionID)
		key := sectionUID + "->" + targetID
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		rows = append(rows, map[string]any{
			"section_uid":      sectionUID,
			"scope_id":         scopeID,
			"document_id":      documentID,
			"section_id":       sectionID,
			"target_entity_id": targetID,
			"target_kind":      targetKind,
			"mention_kind":     strings.TrimSpace(evidenceRefString(mention.MentionKind)),
			"action":           reducercontract.IntentActionUpsert,
		})
	}
	return rows, quarantined, nil
}

// evidenceRefString dereferences an optional string pointer decoded from a
// documentationv1.EvidenceRef or documentationv1.EntityMention field, or
// documentationv1's other optional *string fields, returning "" for a nil
// pointer. It mirrors the pre-typing payloadcore.AnyToString/payloadcore.PayloadStr behavior of
// treating an absent optional value as the empty string.
func evidenceRefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// documentationSectionNodeUID is the stable identity for a documentation section
// graph node. It is derived from the logical (document, section) pair so a
// re-projected section MERGEs the same node across generations and content
// revisions.
func documentationSectionNodeUID(documentID string, sectionID string) string {
	return docgraph.SectionUID(documentID, sectionID)
}

func buildDocumentationIntentRows(rows []map[string]any, scopeID string) []sharedintent.Row {
	intents := make([]sharedintent.Row, 0, len(rows))
	for _, row := range rows {
		intents = append(intents, sharedintent.Row{
			ProjectionDomain: reducercontract.DomainDocumentationEdges,
			PartitionKey:     payloadcore.AnyToString(row["section_uid"]) + "->" + payloadcore.AnyToString(row["target_entity_id"]),
			RepositoryID:     scopeID,
			Payload:          payloadcore.CopyPayload(row),
		})
	}
	return intents
}
