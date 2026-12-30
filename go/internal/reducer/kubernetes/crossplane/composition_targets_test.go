// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type spyCompositionTargetStore struct {
	replaceCalls []struct {
		scopeID      string
		generationID string
		targets      []CompositionTargetKey
	}
	updateCalls []struct {
		scopeID         string
		generationID    string
		key             CompositionTargetKey
		confirmedXRDUID string
	}
	hasNewKey  bool
	replaceErr error
	updateErr  error
	onReplace  func()
}

func (s *spyCompositionTargetStore) ReplaceScopeTargets(
	_ context.Context,
	scopeID, generationID string,
	targets []CompositionTargetKey,
) (bool, error) {
	copied := append([]CompositionTargetKey(nil), targets...)
	s.replaceCalls = append(s.replaceCalls, struct {
		scopeID      string
		generationID string
		targets      []CompositionTargetKey
	}{scopeID: scopeID, generationID: generationID, targets: copied})
	if s.replaceErr != nil {
		return false, s.replaceErr
	}
	if s.onReplace != nil {
		s.onReplace()
	}
	return s.hasNewKey, nil
}

func (s *spyCompositionTargetStore) UpdateConfirmedXRD(
	_ context.Context,
	scopeID, generationID string,
	key CompositionTargetKey,
	confirmedXRDUID string,
) error {
	s.updateCalls = append(s.updateCalls, struct {
		scopeID         string
		generationID    string
		key             CompositionTargetKey
		confirmedXRDUID string
	}{scopeID: scopeID, generationID: generationID, key: key, confirmedXRDUID: confirmedXRDUID})
	return s.updateErr
}

type sequencedCrossplaneSnapshotLoader struct {
	loads     int
	snapshots [][]facts.Envelope
	errOnLoad int
}

func (l *sequencedCrossplaneSnapshotLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return nil, errors.New("unexpected ListFacts")
}

func (l *sequencedCrossplaneSnapshotLoader) ListFactsByKind(_ context.Context, _, _, _ string) ([]facts.Envelope, error) {
	return nil, errors.New("unexpected ListFactsByKind")
}

func (l *sequencedCrossplaneSnapshotLoader) ListActiveCrossplaneSatisfiedByFacts(_ context.Context, _ string) ([]facts.Envelope, error) {
	l.loads++
	if l.errOnLoad == l.loads {
		return nil, errors.New("reload failure")
	}
	idx := l.loads - 1
	if idx >= len(l.snapshots) {
		idx = len(l.snapshots) - 1
	}
	return l.snapshots[idx], nil
}

type selectiveExistenceReader struct {
	queries        []string
	params         []map[string]any
	confirmedPairs map[string]struct{}
	err            error
}

func (r *selectiveExistenceReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.queries = append(r.queries, cypher)
	r.params = append(r.params, params)
	if r.err != nil {
		return nil, r.err
	}
	rows, _ := params["rows"].([]map[string]any)
	var out []map[string]any
	for _, row := range rows {
		pair := row["claim_uid"].(string) + "->" + row["xrd_uid"].(string)
		if _, ok := r.confirmedPairs[pair]; ok {
			out = append(out, map[string]any{
				"confirmed_claim_uid": row["claim_uid"],
				"confirmed_xrd_uid":   row["xrd_uid"],
			})
		}
	}
	return out, nil
}

func TestExtractCrossplaneCompositionTargetKeysFiltersDedupesAndSorts(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		// Non-content_entity ignored.
		{FactKind: "file", Payload: map[string]any{"entity_type": "CrossplaneComposition"}},
		// Tombstone ignored.
		{
			FactKind:    "content_entity",
			IsTombstone: true,
			Payload: map[string]any{
				"entity_id":   "comp:tomb",
				"entity_type": "CrossplaneComposition",
				"entity_metadata": map[string]any{
					"composite_api_version": "z.example.org/v1",
					"composite_kind":        "XTomb",
				},
			},
		},
		// Non-composition ignored.
		crossplaneContentEntityEnvelope("xrd:1", crossplaneEntityTypeXRD, map[string]any{
			"group": "a.example.org", "kind": "XDB",
		}),
		// Excluded path ignored.
		crossplaneContentEntityEnvelopeWithPath("comp:fixture", crossplaneEntityTypeComposition, "relative_path", "testdata/comp.yaml", map[string]any{
			"composite_api_version": "test.example.org/v1", "composite_kind": "XTest",
		}),
		// Core apiVersion (no group) ignored.
		crossplaneContentEntityEnvelope("comp:core", crossplaneEntityTypeComposition, map[string]any{
			"composite_api_version": "v1", "composite_kind": "XCore",
		}),
		// Valid keys in unsorted order + duplicate.
		crossplaneContentEntityEnvelope("comp:b2", crossplaneEntityTypeComposition, map[string]any{
			"composite_api_version": "db.example.org/v1alpha1", "composite_kind": "XRedis",
		}),
		crossplaneContentEntityEnvelope("comp:b1", crossplaneEntityTypeComposition, map[string]any{
			"composite_api_version": "db.example.org/v1beta1", "composite_kind": "XPostgreSQL",
		}),
		crossplaneContentEntityEnvelope("comp:b1-dup", crossplaneEntityTypeComposition, map[string]any{
			"composite_api_version": "db.example.org/v1", "composite_kind": "XPostgreSQL",
		}),
		crossplaneContentEntityEnvelope("comp:a1", crossplaneEntityTypeComposition, map[string]any{
			"composite_api_version": "app.example.org/v1", "composite_kind": "XService",
		}),
	}

	got := extractCrossplaneCompositionTargetKeys(envelopes)
	want := []CompositionTargetKey{
		{CompositeGroup: "app.example.org", CompositeKind: "XService"},
		{CompositeGroup: "db.example.org", CompositeKind: "XPostgreSQL"},
		{CompositeGroup: "db.example.org", CompositeKind: "XRedis"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("extractCrossplaneCompositionTargetKeys() = %+v, want %+v", got, want)
	}
	if gotEmpty := extractCrossplaneCompositionTargetKeys(nil); gotEmpty != nil {
		t.Fatalf("extractCrossplaneCompositionTargetKeys(nil) = %+v, want nil", gotEmpty)
	}
}

func TestHandleCompositionTargetConfirmationAndDekkerBarrier(t *testing.T) {
	t.Parallel()

	comp := crossplaneContentEntityEnvelope("comp:rds", crossplaneEntityTypeComposition, map[string]any{
		"composite_api_version": "database.example.org/v1alpha1",
		"composite_kind":        "XPostgreSQL",
	})
	xrd := crossplaneContentEntityEnvelope("xrd:rds", crossplaneEntityTypeXRD, map[string]any{
		"group":      "database.example.org",
		"kind":       "XPostgreSQL",
		"claim_kind": "PostgreSQL",
	})
	key := CompositionTargetKey{CompositeGroup: "database.example.org", CompositeKind: "XPostgreSQL"}
	intent := reducercontract.Intent{
		IntentID:     "intent-comp-1",
		ScopeID:      "scope-comp",
		GenerationID: "gen-comp-1",
		Domain:       reducercontract.DomainCrossplaneSatisfiedByMaterialization,
	}

	t.Run("dekker_post_commit_reload_resolves_newly_visible_xrd_and_confirms", func(t *testing.T) {
		t.Parallel()
		// First load sees only the Composition (XRD activated concurrently);
		// ReplaceScopeTargets inserts a new key (hasNewKey=true) so Handle
		// reloads once, resolves IMPLEMENTS -> xrd:rds, confirms scope+evidence,
		// and stamps confirmed_xrd_uid="xrd:rds".
		loader := &sequencedCrossplaneSnapshotLoader{
			snapshots: [][]facts.Envelope{{comp}, {comp, xrd}},
		}
		store := &spyCompositionTargetStore{hasNewKey: true}
		writer := &noopCrossplaneEdgeWriter{}
		reader := &selectiveExistenceReader{confirmedPairs: map[string]struct{}{"comp:rds->xrd:rds": {}}}
		ledger := &recordingLedger{}

		h := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:          loader,
			EdgeWriter:          writer,
			RedriveTargetLedger: ledger,
			EdgeExistenceReader: reader,
			CompositionTargets:  store,
		}
		res, err := h.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if !strings.Contains(res.EvidenceSummary, "1 Crossplane edge(s) (0 SATISFIED_BY, 1 IMPLEMENTS)") {
			t.Fatalf("EvidenceSummary = %q, want explicit SATISFIED_BY + IMPLEMENTS counts", res.EvidenceSummary)
		}
		if loader.loads != 2 {
			t.Fatalf("loader.loads = %d, want 2 (initial + single Dekker reload)", loader.loads)
		}
		if len(writer.written) != 1 || writer.written[0]["rel_type"] != "IMPLEMENTS" || writer.written[0]["xrd_uid"] != "xrd:rds" {
			t.Fatalf("written = %#v, want 1 IMPLEMENTS -> xrd:rds", writer.written)
		}
		if len(reader.queries) != 1 || !strings.Contains(reader.queries[0], "IMPLEMENTS {scope_id: $scope_id, evidence_source: $evidence_source}") {
			t.Fatalf("existence queries = %#v, want single scoped IMPLEMENTS confirmation query", reader.queries)
		}
		if reader.params[0]["scope_id"] != "scope-comp" || reader.params[0]["evidence_source"] != crossplaneSatisfiedByEdgeEvidenceSource {
			t.Fatalf("existence params = %#v, want scope_id=scope-comp and evidence_source=%s", reader.params[0], crossplaneSatisfiedByEdgeEvidenceSource)
		}
		if len(store.updateCalls) != 1 || store.updateCalls[0].confirmedXRDUID != "xrd:rds" || store.updateCalls[0].key != key {
			t.Fatalf("updateCalls = %+v, want confirmed_xrd_uid=xrd:rds for %+v", store.updateCalls, key)
		}
		if len(ledger.recorded) != 0 {
			t.Fatalf("claim ledger recorded %v, want empty for composition-only scope", ledger.recorded)
		}
	})

	t.Run("dekker_skips_reload_when_hasNewKey_false_or_all_keys_resolved", func(t *testing.T) {
		t.Parallel()
		// hasNewKey=false with unresolved key -> no reload, stamps "".
		loaderNoNew := &sequencedCrossplaneSnapshotLoader{snapshots: [][]facts.Envelope{{comp}, {comp, xrd}}}
		storeNoNew := &spyCompositionTargetStore{hasNewKey: false}
		hNoNew := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:         loaderNoNew,
			EdgeWriter:         &noopCrossplaneEdgeWriter{},
			CompositionTargets: storeNoNew,
		}
		if _, err := hNoNew.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(noNewKey) error = %v", err)
		}
		if loaderNoNew.loads != 1 {
			t.Fatalf("loaderNoNew.loads = %d, want 1", loaderNoNew.loads)
		}
		if len(storeNoNew.updateCalls) != 1 || storeNoNew.updateCalls[0].confirmedXRDUID != "" {
			t.Fatalf("storeNoNew.updateCalls = %+v, want empty confirmed_xrd_uid", storeNoNew.updateCalls)
		}

		// hasNewKey=true with all keys already resolved -> no reload.
		loaderResolved := &sequencedCrossplaneSnapshotLoader{snapshots: [][]facts.Envelope{{comp, xrd}}}
		storeResolved := &spyCompositionTargetStore{hasNewKey: true}
		hResolved := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:          loaderResolved,
			EdgeWriter:          &noopCrossplaneEdgeWriter{},
			EdgeExistenceReader: &selectiveExistenceReader{confirmedPairs: map[string]struct{}{"comp:rds->xrd:rds": {}}},
			CompositionTargets:  storeResolved,
		}
		if _, err := hResolved.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(alreadyResolved) error = %v", err)
		}
		if loaderResolved.loads != 1 {
			t.Fatalf("loaderResolved.loads = %d, want 1 (skip reload when already resolved)", loaderResolved.loads)
		}
		if len(storeResolved.updateCalls) != 1 || storeResolved.updateCalls[0].confirmedXRDUID != "xrd:rds" {
			t.Fatalf("storeResolved.updateCalls = %+v, want xrd:rds", storeResolved.updateCalls)
		}
	})

	t.Run("partial_confirmation_ambiguity_nil_reader_and_errors_stay_conservative", func(t *testing.T) {
		t.Parallel()
		comp2 := crossplaneContentEntityEnvelope("comp:rds-2", crossplaneEntityTypeComposition, map[string]any{
			"composite_api_version": "database.example.org/v1alpha1",
			"composite_kind":        "XPostgreSQL",
		})
		// 2 compositions for same key, only 1 confirmed -> must stamp "".
		storePartial := &spyCompositionTargetStore{}
		hPartial := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:          staticCrossplaneFactLoader{envelopes: []facts.Envelope{comp, comp2, xrd}},
			EdgeWriter:          &noopCrossplaneEdgeWriter{},
			EdgeExistenceReader: &selectiveExistenceReader{confirmedPairs: map[string]struct{}{"comp:rds->xrd:rds": {}}},
			CompositionTargets:  storePartial,
		}
		if _, err := hPartial.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(partial) error = %v", err)
		}
		if len(storePartial.updateCalls) != 1 || storePartial.updateCalls[0].confirmedXRDUID != "" {
			t.Fatalf("partial confirmation stamped %+v, want empty string", storePartial.updateCalls)
		}

		// Both confirmed against same xrd -> stamps "xrd:rds".
		storeBoth := &spyCompositionTargetStore{}
		hBoth := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader: staticCrossplaneFactLoader{envelopes: []facts.Envelope{comp, comp2, xrd}},
			EdgeWriter: &noopCrossplaneEdgeWriter{},
			EdgeExistenceReader: &selectiveExistenceReader{confirmedPairs: map[string]struct{}{
				"comp:rds->xrd:rds":   {},
				"comp:rds-2->xrd:rds": {},
			}},
			CompositionTargets: storeBoth,
		}
		if _, err := hBoth.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(both) error = %v", err)
		}
		if len(storeBoth.updateCalls) != 1 || storeBoth.updateCalls[0].confirmedXRDUID != "xrd:rds" {
			t.Fatalf("full confirmation stamped %+v, want xrd:rds", storeBoth.updateCalls)
		}

		// Ambiguity (2 XRDs for same composite key): 0 edges written, stamps "".
		xrd2 := crossplaneContentEntityEnvelope("xrd:rds-2", crossplaneEntityTypeXRD, map[string]any{
			"group": "database.example.org", "kind": "XPostgreSQL",
		})
		storeAmbig := &spyCompositionTargetStore{}
		writerAmbig := &noopCrossplaneEdgeWriter{}
		hAmbig := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:          staticCrossplaneFactLoader{envelopes: []facts.Envelope{comp, xrd, xrd2}},
			EdgeWriter:          writerAmbig,
			EdgeExistenceReader: &selectiveExistenceReader{confirmedPairs: map[string]struct{}{"comp:rds->xrd:rds": {}}},
			CompositionTargets:  storeAmbig,
		}
		if _, err := hAmbig.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(ambig) error = %v", err)
		}
		if len(writerAmbig.written) != 0 {
			t.Fatalf("ambig wrote %#v, want 0 rows", writerAmbig.written)
		}
		if len(storeAmbig.updateCalls) != 1 || storeAmbig.updateCalls[0].confirmedXRDUID != "" {
			t.Fatalf("ambig stamped %+v, want empty string", storeAmbig.updateCalls)
		}

		// EdgeExistenceReader nil -> stamps "" conservatively.
		storeNilReader := &spyCompositionTargetStore{}
		hNilReader := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:         staticCrossplaneFactLoader{envelopes: []facts.Envelope{comp, xrd}},
			EdgeWriter:         &noopCrossplaneEdgeWriter{},
			CompositionTargets: storeNilReader,
		}
		if _, err := hNilReader.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(nilReader) error = %v", err)
		}
		if len(storeNilReader.updateCalls) != 1 || storeNilReader.updateCalls[0].confirmedXRDUID != "" {
			t.Fatalf("nilReader stamped %+v, want empty string", storeNilReader.updateCalls)
		}

		// Confirmation query error -> logs, stamps "", never fails Handle.
		storeReadErr := &spyCompositionTargetStore{}
		hReadErr := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:          staticCrossplaneFactLoader{envelopes: []facts.Envelope{comp, xrd}},
			EdgeWriter:          &noopCrossplaneEdgeWriter{},
			EdgeExistenceReader: &selectiveExistenceReader{err: errors.New("neo4j timeout")},
			CompositionTargets:  storeReadErr,
		}
		if _, err := hReadErr.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(confirmErr) error = %v, want nil", err)
		}
		if len(storeReadErr.updateCalls) != 1 || storeReadErr.updateCalls[0].confirmedXRDUID != "" {
			t.Fatalf("confirmErr stamped %+v, want empty string", storeReadErr.updateCalls)
		}

		// UpdateConfirmedXRD error -> logs, never fails Handle.
		storeUpdErr := &spyCompositionTargetStore{updateErr: errors.New("pg hiccup")}
		hUpdErr := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:          staticCrossplaneFactLoader{envelopes: []facts.Envelope{comp, xrd}},
			EdgeWriter:          &noopCrossplaneEdgeWriter{},
			EdgeExistenceReader: &selectiveExistenceReader{confirmedPairs: map[string]struct{}{"comp:rds->xrd:rds": {}}},
			CompositionTargets:  storeUpdErr,
		}
		if _, err := hUpdErr.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(updateErr) error = %v, want nil", err)
		}
	})

	t.Run("replace_error_and_reload_error_fail_handle_and_empty_scope_replaces", func(t *testing.T) {
		t.Parallel()
		replaceErr := errors.New("replace boom")
		storeErr := &spyCompositionTargetStore{replaceErr: replaceErr}
		writer := &noopCrossplaneEdgeWriter{}
		hErr := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:         staticCrossplaneFactLoader{envelopes: []facts.Envelope{comp, xrd}},
			EdgeWriter:         writer,
			CompositionTargets: storeErr,
		}
		if _, err := hErr.Handle(context.Background(), intent); !errors.Is(err, replaceErr) {
			t.Fatalf("Handle(replaceErr) = %v, want errors.Is(replaceErr)", err)
		}
		if len(writer.written) != 0 {
			t.Fatalf("replace error still wrote edges: %#v", writer.written)
		}

		loaderReloadErr := &sequencedCrossplaneSnapshotLoader{
			snapshots: [][]facts.Envelope{{comp}},
			errOnLoad: 2,
		}
		hReloadErr := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:         loaderReloadErr,
			EdgeWriter:         &noopCrossplaneEdgeWriter{},
			CompositionTargets: &spyCompositionTargetStore{hasNewKey: true},
		}
		if _, err := hReloadErr.Handle(context.Background(), intent); err == nil || !strings.Contains(err.Error(), "reload failure") {
			t.Fatalf("Handle(reloadErr) = %v, want wrapped reload failure", err)
		}

		// Empty composition scope still calls ReplaceScopeTargets(nil) so stale rows are deleted.
		storeEmpty := &spyCompositionTargetStore{}
		hEmpty := CrossplaneSatisfiedByMaterializationHandler{
			FactLoader:         staticCrossplaneFactLoader{envelopes: []facts.Envelope{xrd}},
			EdgeWriter:         &noopCrossplaneEdgeWriter{},
			CompositionTargets: storeEmpty,
		}
		if _, err := hEmpty.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle(empty) error = %v", err)
		}
		if len(storeEmpty.replaceCalls) != 1 || len(storeEmpty.replaceCalls[0].targets) != 0 {
			t.Fatalf("empty scope replaceCalls = %+v, want 1 call with 0 targets", storeEmpty.replaceCalls)
		}
		if len(storeEmpty.updateCalls) != 0 {
			t.Fatalf("empty scope updateCalls = %+v, want 0", storeEmpty.updateCalls)
		}
	})
}

func TestConfirmedCompositionKeyXRDUIDDirectEdges(t *testing.T) {
	t.Parallel()

	pairs := map[string]struct{}{
		"c1->x1": {},
		"c2->x2": {},
	}
	if got := confirmedCompositionKeyXRDUID([]map[string]any{
		{"claim_uid": "c1", "xrd_uid": "x1"},
		{"claim_uid": "c2", "xrd_uid": "x2"},
	}, pairs); got != "" {
		t.Fatalf("distinct confirmed XRDs returned %q, want empty", got)
	}
	if got := confirmedCompositionKeyXRDUID([]map[string]any{
		{"claim_uid": "c1", "xrd_uid": ""},
	}, pairs); got != "" {
		t.Fatalf("empty xrd_uid returned %q, want empty", got)
	}
	if hasUnresolvedCompositionTargetKey(nil, nil) {
		t.Fatal("hasUnresolvedCompositionTargetKey(nil, nil) = true, want false")
	}
	// A SATISFIED_BY row for the same (group, kind) must NOT count as resolving
	// a Composition target key (only IMPLEMENTS counts).
	k := CompositionTargetKey{CompositeGroup: "db.example.org", CompositeKind: "XPostgreSQL"}
	if !hasUnresolvedCompositionTargetKey([]CompositionTargetKey{k}, []map[string]any{
		{"rel_type": crossplaneSatisfiedByRelType, "claim_group": k.CompositeGroup, "claim_kind": k.CompositeKind},
	}) {
		t.Fatal("SATISFIED_BY row falsely satisfied composition target key")
	}
	// confirmWrittenCrossplaneImplementsEdges preserves error wrapping (%w).
	sentinel := errors.New("graph boom")
	h := CrossplaneSatisfiedByMaterializationHandler{
		EdgeExistenceReader: &selectiveExistenceReader{err: sentinel},
	}
	_, err := h.confirmWrittenCrossplaneImplementsEdges(context.Background(), "scope-1", []map[string]any{
		{"rel_type": crossplaneImplementsRelType, "claim_uid": "comp:1", "xrd_uid": "xrd:1"},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("confirmWrittenCrossplaneImplementsEdges() err = %v, want errors.Is(sentinel)", err)
	}
}
