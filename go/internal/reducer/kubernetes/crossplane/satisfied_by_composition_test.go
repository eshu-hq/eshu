// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func crossplaneContentEntityEnvelopeWithPath(
	uid, entityType, pathKey, pathVal string,
	metadata map[string]any,
) facts.Envelope {
	payload := map[string]any{
		"entity_id":       uid,
		"entity_type":     entityType,
		"entity_metadata": metadata,
	}
	if pathKey != "" {
		payload[pathKey] = pathVal
	}
	return facts.Envelope{
		FactID:   "fact-" + uid,
		FactKind: "content_entity",
		Payload:  payload,
	}
}

func TestExtractCrossplaneCompositionImplementsPositiveAndPipelineMetadata(t *testing.T) {
	t.Parallel()

	xrd := crossplaneContentEntityEnvelopeWithPath(
		"xrd:rds", crossplaneEntityTypeXRD, "relative_path", "apis/database/xrd.yaml",
		map[string]any{
			"group":      "database.example.org",
			"kind":       "XPostgreSQL",
			"claim_kind": "PostgreSQL",
		},
	)
	// Same XRD seen twice (own-scope + cross-scope load) must dedupe, not ambiguously skip.
	xrdDup := crossplaneContentEntityEnvelopeWithPath(
		"xrd:rds", crossplaneEntityTypeXRD, "relative_path", "apis/database/xrd.yaml",
		map[string]any{
			"group":      "database.example.org",
			"kind":       "XPostgreSQL",
			"claim_kind": "PostgreSQL",
		},
	)
	pipelineComp := crossplaneContentEntityEnvelopeWithPath(
		"comp:rds-kcl", "CrossplaneComposition", "relative_path", "compositions/rds/composition.yaml",
		map[string]any{
			"composite_api_version": "database.example.org/v1alpha1",
			"composite_kind":        "XPostgreSQL",
			"mode":                  "Pipeline",
			"pipeline_step_count":   3,
			"function_refs":         []any{"function-kcl", "function-auto-ready"},
			"resource_count":        4,
		},
	)
	claim := crossplaneContentEntityEnvelopeWithPath(
		"k8s:claim-rds", crossplaneEntityTypeK8sResource, "relative_path", "claims/rds.yaml",
		map[string]any{
			"api_version": "database.example.org/v1alpha1",
			"kind":        "PostgreSQL",
		},
	)

	rows, tally, err := ExtractCrossplaneSatisfiedByEdgeRows([]facts.Envelope{
		claim, xrd, xrdDup, pipelineComp,
	})
	if err != nil {
		t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2: %#v", len(rows), rows)
	}
	// Deterministic sort by (rel_type, claim_uid, xrd_uid): IMPLEMENTS before SATISFIED_BY.
	if rows[0]["rel_type"] != "IMPLEMENTS" || rows[0]["claim_uid"] != "comp:rds-kcl" ||
		rows[0]["xrd_uid"] != "xrd:rds" || rows[0]["resolution_mode"] != "composition_composite_ref" ||
		rows[0]["claim_group"] != "database.example.org" || rows[0]["claim_kind"] != "XPostgreSQL" {
		t.Fatalf("rows[0] = %#v, want IMPLEMENTS comp:rds-kcl -> xrd:rds", rows[0])
	}
	if rows[1]["rel_type"] != "SATISFIED_BY" || rows[1]["claim_uid"] != "k8s:claim-rds" || rows[1]["xrd_uid"] != "xrd:rds" {
		t.Fatalf("rows[1] = %#v, want SATISFIED_BY k8s:claim-rds -> xrd:rds", rows[1])
	}
	if tally.materialized["composition_composite_ref"] != 1 {
		t.Errorf("tally.materialized[composition_composite_ref] = %d, want 1", tally.materialized["composition_composite_ref"])
	}
	if tally.ambiguousSkipped != 0 {
		t.Errorf("tally.ambiguousSkipped = %d, want 0", tally.ambiguousSkipped)
	}
}

func TestExtractCrossplaneCompositionNeverMatchesClaimKindAndFailsClosedOnAmbiguity(t *testing.T) {
	t.Parallel()

	xrd := crossplaneContentEntityEnvelope("xrd:rds", crossplaneEntityTypeXRD, map[string]any{
		"group":      "database.example.org",
		"kind":       "XPostgreSQL",
		"claim_kind": "PostgreSQL",
	})
	// Points at claim_kind instead of composite kind: must NOT match.
	compClaimKind := crossplaneContentEntityEnvelope("comp:wrong-kind", "CrossplaneComposition", map[string]any{
		"composite_api_version": "database.example.org/v1",
		"composite_kind":        "PostgreSQL",
	})
	// Missing group (core apiVersion): must NOT match.
	compCoreGroup := crossplaneContentEntityEnvelope("comp:core", "CrossplaneComposition", map[string]any{
		"composite_api_version": "v1",
		"composite_kind":        "XPostgreSQL",
	})
	// Missing composite_kind: must NOT match.
	compNoKind := crossplaneContentEntityEnvelope("comp:no-kind", "CrossplaneComposition", map[string]any{
		"composite_api_version": "database.example.org/v1",
		"composite_kind":        "",
	})

	rows, tally, err := ExtractCrossplaneSatisfiedByEdgeRows([]facts.Envelope{
		xrd, compClaimKind, compCoreGroup, compNoKind,
	})
	if err != nil {
		t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows() error = %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0: %#v", len(rows), rows)
	}
	if tally.ambiguousSkipped != 0 {
		t.Fatalf("tally.ambiguousSkipped = %d, want 0", tally.ambiguousSkipped)
	}

	// Ambiguity: two distinct XRDs sharing (spec.group, spec.names.kind).
	xrdA := crossplaneContentEntityEnvelope("xrd:dup-a", crossplaneEntityTypeXRD, map[string]any{
		"group": "cache.example.org", "kind": "XRedis", "claim_kind": "RedisA",
	})
	xrdB := crossplaneContentEntityEnvelope("xrd:dup-b", crossplaneEntityTypeXRD, map[string]any{
		"group": "cache.example.org", "kind": "XRedis", "claim_kind": "RedisB",
	})
	compAmbig := crossplaneContentEntityEnvelope("comp:redis", "CrossplaneComposition", map[string]any{
		"composite_api_version": "cache.example.org/v1alpha1",
		"composite_kind":        "XRedis",
	})
	rows, tally, err = ExtractCrossplaneSatisfiedByEdgeRows([]facts.Envelope{xrdA, xrdB, compAmbig})
	if err != nil {
		t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows(ambig) error = %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("ambiguous composition emitted rows: %#v", rows)
	}
	if tally.ambiguousSkipped != 1 {
		t.Fatalf("tally.ambiguousSkipped = %d, want 1", tally.ambiguousSkipped)
	}
}

func TestExtractCrossplaneSatisfiedByEdgeRowsSkipsExcludedPaths(t *testing.T) {
	t.Parallel()

	prodXRD := crossplaneContentEntityEnvelopeWithPath(
		"xrd:prod", crossplaneEntityTypeXRD, "relative_path", "apis/database/xrd.yaml",
		map[string]any{"group": "database.example.org", "kind": "XPostgreSQL", "claim_kind": "PostgreSQL"},
	)
	excludedXRD := crossplaneContentEntityEnvelopeWithPath(
		"xrd:fixture", crossplaneEntityTypeXRD, "relative_path", "apis/testdata/xrd.yaml",
		map[string]any{"group": "database.example.org", "kind": "XPostgreSQL", "claim_kind": "PostgreSQL"},
	)
	excludedClaim := crossplaneContentEntityEnvelopeWithPath(
		"k8s:example-claim", crossplaneEntityTypeK8sResource, "path", "examples/claim.yaml",
		map[string]any{"api_version": "database.example.org/v1", "kind": "PostgreSQL"},
	)
	excludedComp := crossplaneContentEntityEnvelopeWithPath(
		"comp:patch", "CrossplaneComposition", "relative_path", "overlays/prod/rds-patch.yaml",
		map[string]any{"composite_api_version": "database.example.org/v1", "composite_kind": "XPostgreSQL"},
	)
	prodClaim := crossplaneContentEntityEnvelopeWithPath(
		"k8s:prod-claim", crossplaneEntityTypeK8sResource, "relative_path", "claims/prod.yaml",
		map[string]any{"api_version": "database.example.org/v1", "kind": "PostgreSQL"},
	)
	prodComp := crossplaneContentEntityEnvelopeWithPath(
		"comp:prod", "CrossplaneComposition", "relative_path", "compositions/rds.yaml",
		map[string]any{"composite_api_version": "database.example.org/v1", "composite_kind": "XPostgreSQL"},
	)

	// Because excludedXRD is skipped, prodXRD is NOT ambiguous!
	rows, tally, err := ExtractCrossplaneSatisfiedByEdgeRows([]facts.Envelope{
		prodXRD, excludedXRD, excludedClaim, excludedComp, prodClaim, prodComp,
	})
	if err != nil {
		t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows() error = %v", err)
	}
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		got = append(got, row["rel_type"].(string)+":"+row["claim_uid"].(string)+"->"+row["xrd_uid"].(string))
	}
	want := []string{
		"IMPLEMENTS:comp:prod->xrd:prod",
		"SATISFIED_BY:k8s:prod-claim->xrd:prod",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v (ambiguous=%d)", got, want, tally.ambiguousSkipped)
	}
}

type recordingLedger struct {
	recorded []string
}

func (l *recordingLedger) RecordRedriven(_ context.Context, targetScopeID, group, claimKind string) error {
	l.recorded = append(l.recorded, targetScopeID+":"+group+"/"+claimKind)
	return nil
}

type spyExistenceReader struct {
	queriedCandidates []map[string]any
	confirmAll        bool
}

func (s *spyExistenceReader) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	rows, _ := params["rows"].([]map[string]any)
	s.queriedCandidates = append(s.queriedCandidates, rows...)
	if !s.confirmAll {
		return nil, nil
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"confirmed_claim_uid": row["claim_uid"],
			"confirmed_xrd_uid":   row["xrd_uid"],
		})
	}
	return out, nil
}

type noopCrossplaneEdgeWriter struct {
	written []map[string]any
}

func (w *noopCrossplaneEdgeWriter) WriteCrossplaneSatisfiedByEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.written = append(w.written, rows...)
	return nil
}

func (w *noopCrossplaneEdgeWriter) RetractCrossplaneSatisfiedByEdges(_ context.Context, _ []string, _, _ string) error {
	return nil
}

type staticCrossplaneFactLoader struct {
	envelopes []facts.Envelope
}

func (l staticCrossplaneFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

func (l staticCrossplaneFactLoader) ListFactsByKind(_ context.Context, _, _, _ string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

func TestHandleNeverRecordsCompositionImplementsInRedriveLedger(t *testing.T) {
	t.Parallel()

	xrd := crossplaneContentEntityEnvelope("xrd:rds", crossplaneEntityTypeXRD, map[string]any{
		"group": "database.example.org", "kind": "XPostgreSQL", "claim_kind": "PostgreSQL",
	})
	comp := crossplaneContentEntityEnvelope("comp:rds", "CrossplaneComposition", map[string]any{
		"composite_api_version": "database.example.org/v1", "composite_kind": "XPostgreSQL",
	})
	claim := crossplaneContentEntityEnvelope("k8s:rds", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "database.example.org/v1", "kind": "PostgreSQL",
	})

	ledger := &recordingLedger{}
	reader := &spyExistenceReader{confirmAll: true}
	writer := &noopCrossplaneEdgeWriter{}
	handler := CrossplaneSatisfiedByMaterializationHandler{
		FactLoader:          staticCrossplaneFactLoader{envelopes: []facts.Envelope{xrd, comp, claim}},
		EdgeWriter:          writer,
		RedriveTargetLedger: ledger,
		EdgeExistenceReader: reader,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCrossplaneSatisfiedByMaterialization,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.written) != 2 {
		t.Fatalf("written = %d rows, want 2 (1 IMPLEMENTS + 1 SATISFIED_BY)", len(writer.written))
	}
	if len(reader.queriedCandidates) != 1 || reader.queriedCandidates[0]["claim_uid"] != "k8s:rds" {
		t.Fatalf("existence reader queried %#v, want ONLY the SATISFIED_BY row k8s:rds", reader.queriedCandidates)
	}
	wantLedger := []string{"scope-1:database.example.org/PostgreSQL"}
	if !slices.Equal(ledger.recorded, wantLedger) {
		t.Fatalf("ledger recorded %v, want %v (must never record IMPLEMENTS composition rows)", ledger.recorded, wantLedger)
	}

	// Composition-only scope must not query existence reader or write ledger at all.
	ledgerOnly := &recordingLedger{}
	readerOnly := &spyExistenceReader{confirmAll: true}
	handlerOnly := CrossplaneSatisfiedByMaterializationHandler{
		FactLoader:          staticCrossplaneFactLoader{envelopes: []facts.Envelope{xrd, comp}},
		EdgeWriter:          &noopCrossplaneEdgeWriter{},
		RedriveTargetLedger: ledgerOnly,
		EdgeExistenceReader: readerOnly,
	}
	if _, err := handlerOnly.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-2",
		ScopeID:      "scope-comp-only",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCrossplaneSatisfiedByMaterialization,
	}); err != nil {
		t.Fatalf("Handle(comp-only) error = %v", err)
	}
	if len(readerOnly.queriedCandidates) != 0 {
		t.Fatalf("comp-only scope queried existence reader: %#v", readerOnly.queriedCandidates)
	}
	if len(ledgerOnly.recorded) != 0 {
		t.Fatalf("comp-only scope recorded ledger: %v", ledgerOnly.recorded)
	}
}
