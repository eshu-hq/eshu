// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestInboundSourcesFailLoudlyOnBudget is the #9781 pass-level budget gate: when
// the store sets an inbound byte budget, the closure's anchor-scoped inbound
// load fails with ErrRelationshipFactLoadBudgetExceeded instead of holding the
// whole corpus, and the stats still report the row that crossed the budget so
// the inbound metric is recorded on the failure path.
func TestInboundSourcesFailLoudlyOnBudget(t *testing.T) {
	t.Parallel()

	catalog := parityCatalog()
	owed := parityOwed()
	owedRepos := make(map[string]backfill.RepositoryGenerationIdentity, len(owed))
	for repoID := range owed {
		scopeID := "git:" + repoID
		owedRepos[repoID] = backfill.RepositoryGenerationIdentity{
			RepoID: repoID, ScopeID: scopeID, GenerationID: parityGeneration(scopeID),
		}
	}

	store := Store{
		Backfill:      backfill.Store{DB: &parityQueryer{t: t, corpus: parityCorpus()}},
		InboundBudget: backfill.RelationshipFactLoadBudget{MaxBytes: 1},
	}
	load := make(map[backfill.ScopeGenerationPartition]struct{})
	sourceRepoIDs := make(map[string]struct{})
	stats, err := store.addInboundTargetedMaintenanceSources(
		context.Background(), catalog, owedRepos, load, sourceRepoIDs, nil,
	)
	if !errors.Is(err, backfill.ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	if !strings.Contains(err.Error(), "partition ") {
		t.Fatalf("err = %v, want offending partition named in error", err)
	}
	if stats.Rows == 0 || stats.Bytes == 0 {
		t.Fatalf("stats = %+v, want the crossing row reported", stats)
	}
}

// TestInboundSourcesMultiPartitionExceedsCumulativeBudgetSucceeds is the #12941
// per-partition streaming budget gate: when a shared repository is referenced
// across many partitions whose combined raw payload bytes exceed InboundBudget,
// the streaming closure succeeds as long as every single partition stays under
// InboundBudget, producing the exact same load and sourceRepoIDs sets as an
// unbounded pass.
func TestInboundSourcesMultiPartitionExceedsCumulativeBudgetSucceeds(t *testing.T) {
	t.Parallel()

	catalog := parityCatalog()
	owed := parityOwed()
	owedRepos := make(map[string]backfill.RepositoryGenerationIdentity, len(owed))
	for repoID := range owed {
		scopeID := "git:" + repoID
		owedRepos[repoID] = backfill.RepositoryGenerationIdentity{
			RepoID: repoID, ScopeID: scopeID, GenerationID: parityGeneration(scopeID),
		}
	}

	unboundedLoad := make(map[backfill.ScopeGenerationPartition]struct{})
	unboundedSources := make(map[string]struct{})
	unboundedStore := Store{Backfill: backfill.Store{DB: &parityQueryer{t: t, corpus: parityCorpus()}}}
	unboundedStats, err := unboundedStore.addInboundTargetedMaintenanceSources(
		context.Background(), catalog, owedRepos, unboundedLoad, unboundedSources, nil,
	)
	if err != nil {
		t.Fatalf("unbounded addInboundTargetedMaintenanceSources: %v", err)
	}
	if unboundedStats.Bytes <= 0 || len(unboundedLoad) < 3 {
		t.Fatalf("unexpected unbounded baseline: stats=%+v load=%d", unboundedStats, len(unboundedLoad))
	}

	// Pick a per-partition budget strictly below the cumulative fleet bytes but
	// above the largest individual partition's bytes so the legacy fleet-wide
	// cap would have failed while per-partition streaming must succeed.
	var maxPartitionBytes int64
	if _, err := backfill.StreamAnchorScopedRelationshipFactsByPartition(
		context.Background(),
		&parityQueryer{t: t, corpus: parityCorpus()},
		backfill.RepositoryScopedCatalog(catalog, owed),
		backfill.RelationshipFactLoadBudget{},
		func(_ context.Context, _ backfill.ScopeGenerationPartition, group []facts.Envelope) error {
			// Sum exact raw payload bytes emitted by parityQueryer for this partition.
			q := &parityQueryer{t: t}
			var partBytes int64
			for _, env := range group {
				for _, pf := range parityCorpus() {
					if pf.factID == env.FactID {
						partBytes += int64(len(q.payloadText(pf)))
						break
					}
				}
			}
			if partBytes > maxPartitionBytes {
				maxPartitionBytes = partBytes
			}
			return nil
		},
	); err != nil {
		t.Fatalf("measure max partition bytes: %v", err)
	}
	perPartitionBudget := maxPartitionBytes + 32
	if perPartitionBudget >= unboundedStats.Bytes {
		t.Fatalf("test setup invalid: perPartitionBudget=%d >= cumulative=%d", perPartitionBudget, unboundedStats.Bytes)
	}

	// Control: the legacy buffered loader rejects this exact budget.
	if _, _, bufErr := backfill.LoadAnchorScopedRelationshipFactsBudget(
		context.Background(),
		&parityQueryer{t: t, corpus: parityCorpus()},
		backfill.RepositoryScopedCatalog(catalog, owed),
		catalog,
		backfill.RelationshipFactLoadBudget{MaxBytes: perPartitionBudget},
	); !errors.Is(bufErr, backfill.ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("buffered control err = %v, want ErrRelationshipFactLoadBudgetExceeded", bufErr)
	}

	streamLoad := make(map[backfill.ScopeGenerationPartition]struct{})
	streamSources := make(map[string]struct{})
	streamStore := Store{
		Backfill:      backfill.Store{DB: &parityQueryer{t: t, corpus: parityCorpus()}},
		InboundBudget: backfill.RelationshipFactLoadBudget{MaxBytes: perPartitionBudget},
	}
	streamStats, err := streamStore.addInboundTargetedMaintenanceSources(
		context.Background(), catalog, owedRepos, streamLoad, streamSources, nil,
	)
	if err != nil {
		t.Fatalf("streaming addInboundTargetedMaintenanceSources failed under per-partition budget %d (cumulative %d): %v",
			perPartitionBudget, unboundedStats.Bytes, err)
	}
	if streamStats != unboundedStats {
		t.Fatalf("streamStats = %+v, want %+v", streamStats, unboundedStats)
	}
	if !reflect.DeepEqual(streamLoad, unboundedLoad) {
		t.Fatalf("streamLoad = %v, want %v", streamLoad, unboundedLoad)
	}
	if !reflect.DeepEqual(streamSources, unboundedSources) {
		t.Fatalf("streamSources = %v, want %v", streamSources, unboundedSources)
	}
}

// TestInboundSourcesStreamingMatchesBufferedParity pins exact parity between
// streaming addInboundTargetedMaintenanceSources and the buffered reference
// (LoadAnchorScopedRelationshipFactsBudget + partition grouping) across all
// routes including ArgoCD external/self config repos, Flux, and GCP scopes.
func TestInboundSourcesStreamingMatchesBufferedParity(t *testing.T) {
	t.Parallel()

	catalog := parityCatalog()
	owed := parityOwed()
	owedRepos := make(map[string]backfill.RepositoryGenerationIdentity, len(owed))
	for repoID := range owed {
		scopeID := "git:" + repoID
		owedRepos[repoID] = backfill.RepositoryGenerationIdentity{
			RepoID: repoID, ScopeID: scopeID, GenerationID: parityGeneration(scopeID),
		}
	}

	bufferedQueryer := &parityQueryer{t: t, corpus: parityCorpus()}
	inbound, bufStats, err := backfill.LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), bufferedQueryer, backfill.RepositoryScopedCatalog(catalog, owed), catalog,
		backfill.RelationshipFactLoadBudget{},
	)
	if err != nil {
		t.Fatalf("buffered LoadAnchorScopedRelationshipFactsBudget: %v", err)
	}
	bufLoad := make(map[backfill.ScopeGenerationPartition]struct{})
	bufSources := make(map[string]struct{})
	groups := make(map[backfill.ScopeGenerationPartition][]facts.Envelope)
	for _, env := range inbound {
		part := backfill.ScopeGenerationPartition{ScopeID: env.ScopeID, GenerationID: env.GenerationID}
		groups[part] = append(groups[part], env)
	}
	for part, group := range groups {
		var configFacts []facts.Envelope
		if refs := relationships.ResolveArgoCDGeneratorConfigRepos(group, catalog); len(refs) > 0 {
			ids := make([]string, 0, len(refs))
			for _, ref := range refs {
				ids = append(ids, ref.ConfigRepoID)
			}
			configFacts, err = backfill.LoadArgoCDGeneratorConfigFacts(context.Background(), bufferedQueryer, ids)
			if err != nil {
				t.Fatalf("buffered config load: %v", err)
			}
		}
		touched := false
		for _, ev := range relationships.DedupeEvidenceFacts(
			relationships.DiscoverEvidence(backfill.MergeRelationshipFacts(group, configFacts), catalog),
		) {
			if ev.SourceRepoID == "" || ev.TargetRepoID == "" {
				continue
			}
			_, srcOwed := owed[ev.SourceRepoID]
			_, dstOwed := owed[ev.TargetRepoID]
			if !srcOwed && !dstOwed {
				continue
			}
			touched = true
			bufSources[ev.SourceRepoID] = struct{}{}
		}
		if touched {
			bufLoad[part] = struct{}{}
		}
	}

	streamLoad := make(map[backfill.ScopeGenerationPartition]struct{})
	streamSources := make(map[string]struct{})
	streamStore := Store{Backfill: backfill.Store{DB: &parityQueryer{t: t, corpus: parityCorpus()}}}
	streamStats, err := streamStore.addInboundTargetedMaintenanceSources(
		context.Background(), catalog, owedRepos, streamLoad, streamSources, nil,
	)
	if err != nil {
		t.Fatalf("streaming addInboundTargetedMaintenanceSources: %v", err)
	}
	if streamStats != bufStats {
		t.Fatalf("stats mismatch: stream=%+v buffered=%+v", streamStats, bufStats)
	}
	if !reflect.DeepEqual(streamLoad, bufLoad) {
		t.Fatalf("load mismatch: stream=%v buffered=%v", streamLoad, bufLoad)
	}
	if !reflect.DeepEqual(streamSources, bufSources) {
		t.Fatalf("sources mismatch: stream=%v buffered=%v", streamSources, bufSources)
	}
}

// TestRecordTargetedMaintenanceInboundMetrics pins that the pass records the
// inbound rows and bytes counters once per pass, from the result fields, so an
// operator reads the load the inbound budget bounds even on a budget failure.
func TestRecordTargetedMaintenanceInboundMetrics(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("tgt9781-inbound"),
	)
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	result := TargetedMaintenanceResult{InboundRows: 42, InboundBytes: 12345}
	recordTargetedMaintenance(
		context.Background(), trace.SpanFromContext(context.Background()),
		instruments, time.Now(), nil, result, nil,
	)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if got := int64CounterValue(rm, "eshu_dp_deferred_backfill_targeted_inbound_rows_total"); got != 42 {
		t.Fatalf("inbound rows = %d, want 42", got)
	}
	if got := int64CounterValue(rm, "eshu_dp_deferred_backfill_targeted_inbound_bytes_total"); got != 12345 {
		t.Fatalf("inbound bytes = %d, want 12345", got)
	}
}

// int64CounterValue returns the accumulated value of one Int64Counter by name.
func int64CounterValue(rm metricdata.ResourceMetrics, name string) int64 {
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name != name {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				return 0
			}
			var total int64
			for _, point := range sum.DataPoints {
				total += point.Value
			}
			return total
		}
	}
	return 0
}

// evidenceRowsTouchingRepo projects evidence onto the rows whose source or
// target is repoID, in the same stable form touchingOwed uses.
func evidenceRowsTouchingRepo(evidence []relationships.EvidenceFact, repoID string) []string {
	rows := make([]string, 0, len(evidence))
	for _, fact := range evidence {
		if fact.SourceRepoID != repoID && fact.TargetRepoID != repoID {
			continue
		}
		rows = append(rows, strings.Join([]string{
			string(fact.EvidenceKind), string(fact.RelationshipType),
			fact.SourceRepoID, fact.TargetRepoID, fact.TargetEntityID,
			detailString(fact, "path"), detailString(fact, "matched_value"),
		}, "|"))
	}
	sort.Strings(rows)
	return rows
}

// TestAnchorScopedLoadParityPerRepository is the #9781 evidence-parity diff,
// per owed repository: DiscoverEvidence over the full corpus and over the
// narrowed anchor-scoped load must emit identical evidence for every owed
// repository, so the threshold is ZERO lost rows per repository. It logs the
// per-repository table (full rows, narrowed rows, lost rows) for the handoff.
func TestAnchorScopedLoadParityPerRepository(t *testing.T) {
	t.Parallel()

	catalog := parityCatalog()
	owed := parityOwed()
	full := relationships.DedupeEvidenceFacts(
		relationships.DiscoverEvidence(parityEnvelopes(t, parityCorpus()), catalog),
	)

	queryer := &parityQueryer{t: t, corpus: parityCorpus()}
	narrowed, _, err := backfill.LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), queryer, backfill.RepositoryScopedCatalog(catalog, owed), catalog,
		backfill.RelationshipFactLoadBudget{},
	)
	if err != nil {
		t.Fatalf("LoadAnchorScopedRelationshipFactsBudget: %v", err)
	}
	narrowedEvidence := relationships.DedupeEvidenceFacts(
		relationships.DiscoverEvidence(narrowed, catalog),
	)

	t.Logf("repository | full rows | narrowed rows | lost rows")
	totalLost := 0
	for _, repoID := range slices.Sorted(maps.Keys(owed)) {
		fullRows := evidenceRowsTouchingRepo(full, repoID)
		narrowedRows := evidenceRowsTouchingRepo(narrowedEvidence, repoID)
		lost := missingRows(fullRows, narrowedRows)
		totalLost += len(lost)
		t.Logf("%s | %d | %d | %d", repoID, len(fullRows), len(narrowedRows), len(lost))
		if len(lost) != 0 {
			t.Errorf("repo %s lost %d evidence rows: %v", repoID, len(lost), lost)
		}
	}
	if totalLost != 0 {
		t.Fatalf("narrowed load lost %d evidence rows across owed repositories", totalLost)
	}
	t.Logf("total owed repositories=%d full_evidence_rows=%d narrowed_evidence_rows=%d lost=%d",
		len(owed), len(full), len(narrowedEvidence), totalLost)
}

type closureBudgetTestDB struct {
	repoDB  repositoryGenerationDB
	inbound *parityQueryer
	memos   [][3]string
}

func (d closureBudgetTestDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case backfill.LookupDeferredBackfillPartitionMemosQuery:
		return &partitionRows{rows: d.memos}, nil
	case backfill.ListDeferredScopedRelationshipFactRecordsQuery:
		return &partitionRows{}, nil
	case backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery,
		backfill.ListKeyedCatalogAnchorCandidateKeysQuery,
		backfill.HydratePartitionRelationshipFactRecordsQuery,
		backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
		backfill.ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery,
		backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery:
		return d.inbound.QueryContext(ctx, query, args...)
	default:
		return d.repoDB.QueryContext(ctx, query, args...)
	}
}

func (closureBudgetTestDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

// TestClosureExcludesOwedMonorepoSelfMatchesFromInboundBudget proves (#12960)
// that resolveTargetedMaintenanceClosure excludes already-loaded owed
// partitions from the inbound stream so a monorepo whose own self-matching
// files exceed InboundBudget succeeds while non-owed inbound partitions are
// still discovered and non-owed partitions over InboundBudget still fail loudly.
func TestClosureExcludesOwedMonorepoSelfMatchesFromInboundBudget(t *testing.T) {
	t.Parallel()

	monoRepo := "repository:r_mono"
	callerRepo := "repository:r_caller"
	monoPart := backfill.ScopeGenerationPartition{ScopeID: "git:" + monoRepo, GenerationID: parityGeneration("git:" + monoRepo)}
	callerPart := backfill.ScopeGenerationPartition{ScopeID: "git:" + callerRepo, GenerationID: parityGeneration("git:" + callerRepo)}

	catalog := []relationships.CatalogEntry{
		{RepoID: monoRepo, Aliases: []string{"mono-svc"}},
		{RepoID: callerRepo, Aliases: []string{"caller-svc"}},
	}
	params, ok := backfill.BuildDeferredScopedFactQueryParams(catalog)
	if !ok {
		t.Fatal("BuildDeferredScopedFactQueryParams returned ok=false")
	}

	selfOversized := parityContent("f-mono-self-huge", monoRepo, "docs/self.yaml", "terraform",
		`app_repo = "mono-svc" # `+strings.Repeat("x", 4096))
	callerSmall := parityContent("f-caller-ref", callerRepo, "main.tf", "terraform",
		`app_repo = "mono-svc"`)

	newStore := func(corpus []parityFact, budget int64) Store {
		return Store{
			Backfill: backfill.Store{DB: closureBudgetTestDB{
				repoDB: repositoryGenerationDB{
					owed:     [][3]string{{monoRepo, monoPart.ScopeID, monoPart.GenerationID}},
					affected: [][3]string{{monoRepo, monoPart.ScopeID, monoPart.GenerationID}, {callerRepo, callerPart.ScopeID, callerPart.GenerationID}},
				},
				inbound: &parityQueryer{t: t, corpus: corpus},
			}},
			InboundBudget: backfill.RelationshipFactLoadBudget{MaxBytes: budget},
			PhaseCommitted: func(context.Context, db.ExecQueryer, backfill.ScopeGenerationPartition) (bool, error) {
				return true, nil
			},
		}
	}

	// Self-matching owed monorepo fact is >4 KiB, well above the 2 KiB budget,
	// while the external caller's fact is ~300 B. Closure must succeed and pull
	// in callerPart.
	store := newStore([]parityFact{selfOversized, callerSmall}, 2048)
	active := map[backfill.ScopeGenerationPartition]struct{}{monoPart: {}}
	closure, stats, err := store.resolveTargetedMaintenanceClosure(
		context.Background(), catalog, params, true, active,
		relationships.TerraformRemoteStateIndex{Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{}},
	)
	if err != nil {
		t.Fatalf("resolveTargetedMaintenanceClosure() error = %v, want nil", err)
	}
	if _, ok := closure.load[monoPart]; !ok {
		t.Fatalf("closure.load missing owed partition %v", monoPart)
	}
	if _, ok := closure.load[callerPart]; !ok {
		t.Fatalf("closure.load missing inbound caller partition %v", callerPart)
	}
	if _, ok := closure.affectedRepos[callerRepo]; !ok {
		t.Fatalf("closure.affectedRepos missing caller %q", callerRepo)
	}
	if stats.Rows != 1 {
		t.Fatalf("inbound stats.Rows = %d, want 1 (only non-owed caller)", stats.Rows)
	}

	// Negative: a non-owed inbound partition exceeding InboundBudget still fails
	// loudly with ErrRelationshipFactLoadBudgetExceeded.
	callerHuge := parityContent("f-caller-ref", callerRepo, "main.tf", "terraform",
		`app_repo = "mono-svc" # `+strings.Repeat("y", 4096))
	failStore := newStore([]parityFact{selfOversized, callerHuge}, 2048)
	_, _, err = failStore.resolveTargetedMaintenanceClosure(
		context.Background(), catalog, params, true, active,
		relationships.TerraformRemoteStateIndex{Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{}},
	)
	if !errors.Is(err, backfill.ErrRelationshipFactLoadBudgetExceeded) || !strings.Contains(err.Error(), callerPart.ScopeID) {
		t.Fatalf("oversized non-owed err = %v, want ErrRelationshipFactLoadBudgetExceeded naming %s", err, callerPart.ScopeID)
	}
}

func TestInboundExcludedPartitionsMemoPolicy(t *testing.T) {
	t.Parallel()
	loadedOwed := backfill.ScopeGenerationPartition{ScopeID: "git:r1", GenerationID: "g1"}
	memoRepo := backfill.ScopeGenerationPartition{ScopeID: "git:r2", GenerationID: "g2"}
	memoCloud := backfill.ScopeGenerationPartition{ScopeID: "gcp:proj", GenerationID: "g3"}
	unloadedRepo := backfill.ScopeGenerationPartition{ScopeID: "git:r4", GenerationID: "g4"}
	owed := map[backfill.ScopeGenerationPartition]struct{}{loadedOwed: {}, memoRepo: {}, memoCloud: {}}
	load := map[backfill.ScopeGenerationPartition]struct{}{loadedOwed: {}, memoRepo: {}, memoCloud: {}}
	skipped := map[backfill.ScopeGenerationPartition]struct{}{memoRepo: {}, memoCloud: {}}
	owedRepos := map[string]backfill.RepositoryGenerationIdentity{
		"r2": {RepoID: "r2", ScopeID: memoRepo.ScopeID, GenerationID: memoRepo.GenerationID},
		"r4": {RepoID: "r4", ScopeID: unloadedRepo.ScopeID, GenerationID: unloadedRepo.GenerationID},
	}
	got := inboundExcludedPartitions(owed, owedRepos, load, skipped)
	want := map[backfill.ScopeGenerationPartition]struct{}{loadedOwed: {}, memoRepo: {}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("inboundExcludedPartitions() = %v, want %v", got, want)
	}
}
