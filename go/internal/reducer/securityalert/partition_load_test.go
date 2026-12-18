// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// kindOnlyAlertLoader serves the kind-filtered generation read only, like a
// loader that predates the indexed partition read.
type kindOnlyAlertLoader struct {
	scopeFacts  []facts.Envelope
	kindCalls   int
	kindsLoaded [][]string
}

func (l *kindOnlyAlertLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *kindOnlyAlertLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	l.kindCalls++
	l.kindsLoaded = append(l.kindsLoaded, append([]string(nil), kinds...))
	var out []facts.Envelope
	for _, envelope := range l.scopeFacts {
		if slices.Contains(kinds, envelope.FactKind) {
			out = append(out, envelope)
		}
	}
	return out, nil
}

// partitionAwareAlertLoader adds the indexed partition read with the storage
// contract: alert kind only, live and tombstoned, exact raw repository_id
// membership, generation order preserved.
type partitionAwareAlertLoader struct {
	kindOnlyAlertLoader
	partitionErr   error
	partitionCalls int
	scopeID        string
	generationID   string
	repositoryIDs  []string
}

func (l *partitionAwareAlertLoader) ListSecurityAlertPartitionFacts(
	_ context.Context,
	scopeID string,
	generationID string,
	repositoryIDs []string,
) ([]facts.Envelope, error) {
	l.partitionCalls++
	l.scopeID, l.generationID = scopeID, generationID
	l.repositoryIDs = append([]string(nil), repositoryIDs...)
	if l.partitionErr != nil {
		return nil, l.partitionErr
	}
	var out []facts.Envelope
	for _, envelope := range l.scopeFacts {
		if envelope.FactKind != facts.SecurityAlertRepositoryAlertFactKind {
			continue
		}
		raw, ok := envelope.Payload["repository_id"].(string)
		if ok && slices.Contains(repositoryIDs, raw) {
			out = append(out, envelope)
		}
	}
	return out, nil
}

func partitionLoadAlert(factID, repoID string, tombstone bool) facts.Envelope {
	payload := map[string]any{"provider": "github_dependabot", "package_id": "pkg:npm/" + factID}
	if repoID != "" {
		payload["repository_id"] = repoID
	}
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "scope-12962",
		GenerationID: "gen-12962",
		FactKind:     facts.SecurityAlertRepositoryAlertFactKind,
		IsTombstone:  tombstone,
		Payload:      payload,
	}
}

// partitionLoadCorpus mixes every row class the partition filter decides on:
// in-partition live alerts and tombstones, alerts of other repositories, an
// unscoped alert, and a package registry fact.
func partitionLoadCorpus() []facts.Envelope {
	return []facts.Envelope{
		partitionLoadAlert("alert-01", "repo-a", false),
		partitionLoadAlert("alert-02", "repo-z", false),
		partitionLoadAlert("alert-03", "repo-b", false),
		partitionLoadAlert("alert-04", "repo-a", true),
		partitionLoadAlert("alert-05", "", false),
		{
			FactID:       "registry-01",
			ScopeID:      "scope-12962",
			GenerationID: "gen-12962",
			FactKind:     chain.PackageRegistryPackageFactKind,
			Payload:      map[string]any{"package_id": "pkg:npm/left-pad", "repository_id": "repo-a"},
		},
		partitionLoadAlert("alert-06", "repo-c", true),
		partitionLoadAlert("alert-07", "repo-y", true),
		partitionLoadAlert("alert-08", "repo-c", false),
	}
}

func partitionLoadIntent(payload map[string]any) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-12962",
		ScopeID:      "scope-12962",
		GenerationID: "gen-12962",
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
		Payload:      payload,
	}
}

func partitionLoadPayload(index int, includeUnscoped bool, repoIDs ...string) map[string]any {
	return map[string]any{
		"partition_index":          index,
		"partition_count":          3,
		"partition_repository_ids": repoIDs,
		"include_unscoped_alerts":  includeUnscoped,
	}
}

func envelopeIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	return ids
}

// TestLoadTriggerEnvelopesPartitionedUsesIndexedLoader proves a partition that
// excludes unscoped alerts reads through the indexed partition loader with the
// intent's scope generation and its repository ids sorted, and never issues
// the whole-generation kind read (#12962).
func TestLoadTriggerEnvelopesPartitionedUsesIndexedLoader(t *testing.T) {
	t.Parallel()

	loader := &partitionAwareAlertLoader{kindOnlyAlertLoader: kindOnlyAlertLoader{scopeFacts: partitionLoadCorpus()}}
	handler := SecurityAlertReconciliationHandler{FactLoader: loader}
	intent := partitionLoadIntent(partitionLoadPayload(1, false, "repo-c", " repo-a ", "repo-b", "repo-a"))

	envelopes, path, err := handler.loadTriggerEnvelopes(context.Background(), intent, parseSecurityAlertPartitionSpec(intent.Payload))
	if err != nil {
		t.Fatalf("loadTriggerEnvelopes() error = %v", err)
	}
	if path != triggerLoadPartitionIndexed {
		t.Fatalf("trigger load = %q, want %q", path, triggerLoadPartitionIndexed)
	}
	if loader.kindCalls != 0 {
		t.Fatalf("ListFactsByKind calls = %d, want 0 on the indexed partition path", loader.kindCalls)
	}
	if loader.partitionCalls != 1 {
		t.Fatalf("ListSecurityAlertPartitionFacts calls = %d, want 1", loader.partitionCalls)
	}
	if loader.scopeID != "scope-12962" || loader.generationID != "gen-12962" {
		t.Fatalf("partition read scope/generation = %q/%q, want scope-12962/gen-12962", loader.scopeID, loader.generationID)
	}
	if want := []string{"repo-a", "repo-b", "repo-c"}; !reflect.DeepEqual(loader.repositoryIDs, want) {
		t.Fatalf("partition read repository ids = %v, want sorted, trimmed, deduplicated %v", loader.repositoryIDs, want)
	}
	if got, want := envelopeIDs(envelopes), []string{"alert-01", "alert-03", "alert-04", "alert-06", "alert-08"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("partition envelopes = %v, want %v", got, want)
	}
}

// TestLoadTriggerEnvelopesKeepsGenerationReadOutsideScopedPartitions proves
// partition 0 (which owns unscoped alerts and package registry facts), an
// unpartitioned intent, and a loader without the indexed read all keep the
// kind-filtered generation read.
func TestLoadTriggerEnvelopesKeepsGenerationReadOutsideScopedPartitions(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		indexed      bool
		payload      map[string]any
		wantEnvelope []string
	}{
		{
			name:         "partition zero includes unscoped alerts",
			indexed:      true,
			payload:      partitionLoadPayload(0, true, "repo-a"),
			wantEnvelope: []string{"alert-01", "alert-04", "alert-05", "registry-01"},
		},
		{
			name:         "unpartitioned intent",
			indexed:      true,
			payload:      nil,
			wantEnvelope: envelopeIDs(partitionLoadCorpus()),
		},
		{
			name:         "loader without the indexed partition read",
			indexed:      false,
			payload:      partitionLoadPayload(2, false, "repo-c"),
			wantEnvelope: []string{"alert-06", "alert-08"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kindLoader := &kindOnlyAlertLoader{scopeFacts: partitionLoadCorpus()}
			partitionLoader := &partitionAwareAlertLoader{kindOnlyAlertLoader: kindOnlyAlertLoader{scopeFacts: partitionLoadCorpus()}}
			handler := SecurityAlertReconciliationHandler{FactLoader: kindLoader}
			if tc.indexed {
				handler.FactLoader = partitionLoader
			}
			intent := partitionLoadIntent(tc.payload)

			envelopes, path, err := handler.loadTriggerEnvelopes(context.Background(), intent, parseSecurityAlertPartitionSpec(intent.Payload))
			if err != nil {
				t.Fatalf("loadTriggerEnvelopes() error = %v", err)
			}
			if path != triggerLoadGenerationKinds {
				t.Fatalf("trigger load = %q, want %q", path, triggerLoadGenerationKinds)
			}
			if partitionLoader.partitionCalls != 0 {
				t.Fatalf("ListSecurityAlertPartitionFacts calls = %d, want 0", partitionLoader.partitionCalls)
			}
			kindCalls, kinds := kindLoader.kindCalls, kindLoader.kindsLoaded
			if tc.indexed {
				kindCalls, kinds = partitionLoader.kindCalls, partitionLoader.kindsLoaded
			}
			if kindCalls != 1 || !reflect.DeepEqual(kinds[0], securityAlertReconciliationTriggerKinds()) {
				t.Fatalf("ListFactsByKind calls = %d kinds = %v, want one trigger-kind read", kindCalls, kinds)
			}
			if got := envelopeIDs(envelopes); !reflect.DeepEqual(got, tc.wantEnvelope) {
				t.Fatalf("envelopes = %v, want %v", got, tc.wantEnvelope)
			}
		})
	}
}

// TestLoadTriggerEnvelopesClassifiesPartitionReadErrors proves a transient
// stream interruption on the indexed read stays retryable and unwrappable,
// and Handle wraps it as a fact load failure before any write.
func TestLoadTriggerEnvelopesClassifiesPartitionReadErrors(t *testing.T) {
	t.Parallel()

	loader := &partitionAwareAlertLoader{
		kindOnlyAlertLoader: kindOnlyAlertLoader{scopeFacts: partitionLoadCorpus()},
		partitionErr:        fmt.Errorf("list security alert partition facts: %w", io.ErrUnexpectedEOF),
	}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		Now:                         func() time.Time { return time.Unix(0, 0).UTC() },
	}
	intent := partitionLoadIntent(partitionLoadPayload(1, false, "repo-a"))

	_, _, err := handler.loadTriggerEnvelopes(context.Background(), intent, parseSecurityAlertPartitionSpec(intent.Payload))
	var retryable interface{ Retryable() bool }
	if !errors.As(err, &retryable) || !retryable.Retryable() {
		t.Fatalf("loadTriggerEnvelopes() error = %v, want a retryable fact load error", err)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("loadTriggerEnvelopes() error = %v, want io.ErrUnexpectedEOF in the chain", err)
	}

	_, handleErr := handler.Handle(context.Background(), intent)
	if handleErr == nil || !strings.HasPrefix(handleErr.Error(), "load security alert facts: ") {
		t.Fatalf("Handle() error = %v, want the load security alert facts wrap", handleErr)
	}
	if !errors.Is(handleErr, io.ErrUnexpectedEOF) || !errors.As(handleErr, &retryable) {
		t.Fatalf("Handle() error = %v, want the retryable cause preserved", handleErr)
	}
	if writer.calls != 0 {
		t.Fatalf("writer calls = %d, want 0 after a failed load", writer.calls)
	}
	if loader.kindCalls != 0 {
		t.Fatalf("ListFactsByKind calls = %d, want no silent fallback after a failed partition read", loader.kindCalls)
	}
}

// TestLoadTriggerEnvelopesIndexedPartitionParity proves, for every partition
// that excludes unscoped alerts, the indexed read returns exactly the rows the
// whole-generation read filtered in memory returns, in the same order, across
// live alerts, tombstones, unscoped alerts, package registry facts, and
// repositories outside the partition.
func TestLoadTriggerEnvelopesIndexedPartitionParity(t *testing.T) {
	t.Parallel()

	partitions := [][]string{
		{"repo-a"},
		{"repo-b", "repo-c"},
		{"repo-y", "repo-z"},
		{"repo-a", "repo-b", "repo-c", "repo-y", "repo-z"},
		{"repo-absent"},
	}
	for idx, repoIDs := range partitions {
		intent := partitionLoadIntent(partitionLoadPayload(idx+1, false, repoIDs...))
		spec := parseSecurityAlertPartitionSpec(intent.Payload)

		indexed := SecurityAlertReconciliationHandler{
			FactLoader: &partitionAwareAlertLoader{kindOnlyAlertLoader: kindOnlyAlertLoader{scopeFacts: partitionLoadCorpus()}},
		}
		generation := SecurityAlertReconciliationHandler{
			FactLoader: &kindOnlyAlertLoader{scopeFacts: partitionLoadCorpus()},
		}
		got, gotPath, err := indexed.loadTriggerEnvelopes(context.Background(), intent, spec)
		if err != nil {
			t.Fatalf("partition %v indexed load error = %v", repoIDs, err)
		}
		want, wantPath, err := generation.loadTriggerEnvelopes(context.Background(), intent, spec)
		if err != nil {
			t.Fatalf("partition %v generation load error = %v", repoIDs, err)
		}
		if gotPath != triggerLoadPartitionIndexed || wantPath != triggerLoadGenerationKinds {
			t.Fatalf("partition %v paths = %q/%q, want indexed/generation", repoIDs, gotPath, wantPath)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("partition %v indexed = %v, generation filtered = %v", repoIDs, envelopeIDs(got), envelopeIDs(want))
		}
	}
}

// TestLoadTriggerEnvelopesPaddedAndBlankRepositoryIDsRouteToPartitionZero
// proves whitespace-padded, blank, nil, and literal "<nil>" repository_id
// alerts are excluded from non-zero partitions on both the indexed and
// generation-read paths (exact parity with the expression index) and admitted
// exclusively by partition 0 (include_unscoped_alerts=true) so none are
// silently dropped or double-counted.
func TestLoadTriggerEnvelopesPaddedAndBlankRepositoryIDsRouteToPartitionZero(t *testing.T) {
	t.Parallel()

	corpus := append(partitionLoadCorpus(),
		partitionLoadAlert("alert-padded-live", " repo-a ", false),
		partitionLoadAlert("alert-padded-tomb", " repo-a ", true),
		partitionLoadAlert("alert-blank", "   ", false),
		partitionLoadAlert("alert-nil-literal", "<nil>", false),
		facts.Envelope{
			FactID:       "alert-nil-value",
			ScopeID:      "scope-12962",
			GenerationID: "gen-12962",
			FactKind:     facts.SecurityAlertRepositoryAlertFactKind,
			Payload:      map[string]any{"provider": "github_dependabot", "repository_id": nil},
		},
	)

	// Non-zero partition for repo-a must exclude all non-canonical rows on both
	// the indexed and generation-kind loaders.
	nonZeroIntent := partitionLoadIntent(partitionLoadPayload(1, false, "repo-a"))
	nonZeroSpec := parseSecurityAlertPartitionSpec(nonZeroIntent.Payload)
	indexed := SecurityAlertReconciliationHandler{
		FactLoader: &partitionAwareAlertLoader{kindOnlyAlertLoader: kindOnlyAlertLoader{scopeFacts: corpus}},
	}
	generation := SecurityAlertReconciliationHandler{
		FactLoader: &kindOnlyAlertLoader{scopeFacts: corpus},
	}
	gotIndexed, _, err := indexed.loadTriggerEnvelopes(context.Background(), nonZeroIntent, nonZeroSpec)
	if err != nil {
		t.Fatalf("non-zero indexed load error = %v", err)
	}
	gotGeneration, _, err := generation.loadTriggerEnvelopes(context.Background(), nonZeroIntent, nonZeroSpec)
	if err != nil {
		t.Fatalf("non-zero generation load error = %v", err)
	}
	wantNonZero := []string{"alert-01", "alert-04"}
	if got := envelopeIDs(gotIndexed); !reflect.DeepEqual(got, wantNonZero) {
		t.Fatalf("non-zero indexed = %v, want %v", got, wantNonZero)
	}
	if !reflect.DeepEqual(gotIndexed, gotGeneration) {
		t.Fatalf("non-zero indexed = %v, generation filtered = %v", envelopeIDs(gotIndexed), envelopeIDs(gotGeneration))
	}

	// Partition 0 (include_unscoped_alerts=true) owns repo-b plus every
	// unscoped, padded, blank, nil, and literal "<nil>" alert.
	partZeroIntent := partitionLoadIntent(partitionLoadPayload(0, true, "repo-b"))
	partZeroSpec := parseSecurityAlertPartitionSpec(partZeroIntent.Payload)
	gotPartZero, gotPath, err := indexed.loadTriggerEnvelopes(context.Background(), partZeroIntent, partZeroSpec)
	if err != nil {
		t.Fatalf("partition 0 load error = %v", err)
	}
	if gotPath != triggerLoadGenerationKinds {
		t.Fatalf("partition 0 path = %q, want %q", gotPath, triggerLoadGenerationKinds)
	}
	wantPartZero := []string{
		"alert-03",
		"alert-05",
		"registry-01",
		"alert-padded-live",
		"alert-padded-tomb",
		"alert-blank",
		"alert-nil-literal",
		"alert-nil-value",
	}
	if got := envelopeIDs(gotPartZero); !reflect.DeepEqual(got, wantPartZero) {
		t.Fatalf("partition 0 envelopes = %v, want %v", got, wantPartZero)
	}
}

func TestSecurityAlertBatchScopedManifestTargetsEmptyBatchReturnsUnscoped(t *testing.T) {
	t.Parallel()

	repoIndex := securityAlertActiveRepoIndex{
		scopeIDsByID: map[string][]string{
			"repo-1": {"git-repository-scope:repository:repo-1"},
		},
	}
	if scopeIDs, scoped := securityAlertBatchScopedManifestTargets(nil, repoIndex); scoped || len(scopeIDs) != 0 {
		t.Fatalf("securityAlertBatchScopedManifestTargets(nil) = (%v, %t), want (nil, false)", scopeIDs, scoped)
	}
}
