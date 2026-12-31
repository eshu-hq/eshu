// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
)

func retentionHash(kind, value string) string {
	return deltachain.RetentionHashID(kind, value)
}

// compareKeyset is the documented result order of ListActiveFactsByKinds. It
// compares strings bytewise, which matches the database order for the ASCII
// ids the fixtures use under the C-like ordering of digits and hyphens.
func compareKeyset(a, b facts.Envelope) int {
	for _, c := range []int{
		strings.Compare(a.FactKind, b.FactKind),
		strings.Compare(a.ScopeID, b.ScopeID),
		strings.Compare(a.GenerationID, b.GenerationID),
		a.ObservedAt.Compare(b.ObservedAt),
		strings.Compare(a.FactID, b.FactID),
	} {
		if c != 0 {
			return c
		}
	}
	return 0
}

func factIDs(rows []facts.Envelope) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.FactID)
	}
	return ids
}

// TestListActiveFactsByKindsLive proves on live PostgreSQL: tombstone
// exclusion, active-generation-only reads, keyset continuity across page
// boundaries that split timestamp ties, and the documented result order.
func TestListActiveFactsByKindsLive(t *testing.T) {
	db := openLiveDB(t)
	code, cloud := kindForFamily(t, "code"), kindForFamily(t, "cloud_infra")
	seedBulk(t, db, []string{code, cloud})
	ctx := context.Background()

	t.Run("tombstones_and_superseded_generations_are_excluded", func(t *testing.T) {
		rows, err := newLiveReader(db, 500).ListActiveFactsByKinds(ctx, []string{code})
		if err != nil {
			t.Fatalf("ListActiveFactsByKinds() error = %v", err)
		}
		if want := expectedActiveLive(t, db, code); len(rows) != want {
			t.Fatalf("rows = %d, want %d live active rows", len(rows), want)
		}
		if tombstones := mustCount(t, db, `SELECT count(*) FROM fact_records WHERE fact_kind = $1 AND is_tombstone`, code); tombstones == 0 {
			t.Fatal("fixture holds no tombstones: the exclusion check proves nothing")
		}
		for _, row := range rows {
			if row.IsTombstone {
				t.Fatalf("tombstone %s returned", row.FactID)
			}
			if !strings.HasSuffix(row.GenerationID, "-2") {
				t.Fatalf("row %s from non-active generation %s", row.FactID, row.GenerationID)
			}
			if row.FactKind != code {
				t.Fatalf("row %s has kind %s, want %s", row.FactID, row.FactKind, code)
			}
		}
	})

	t.Run("keyset_pages_neither_repeat_nor_skip_rows", func(t *testing.T) {
		// 997 divides neither the per-kind row count nor the tie groups, so
		// page boundaries land inside runs of equal observed_at.
		paged, err := newLiveReader(db, 997).ListActiveFactsByKinds(ctx, []string{cloud, code})
		if err != nil {
			t.Fatalf("paged read: %v", err)
		}
		single, err := newLiveReader(db, 1_000_000).ListActiveFactsByKinds(ctx, []string{cloud, code})
		if err != nil {
			t.Fatalf("single-page read: %v", err)
		}
		if !slices.Equal(factIDs(paged), factIDs(single)) {
			t.Fatalf("paged read differs from single-page read: %d vs %d rows", len(paged), len(single))
		}
		seen := make(map[string]struct{}, len(paged))
		for _, id := range factIDs(paged) {
			if _, dup := seen[id]; dup {
				t.Fatalf("fact %s returned twice across page boundaries", id)
			}
			seen[id] = struct{}{}
		}
		if want := expectedActiveLive(t, db, code) + expectedActiveLive(t, db, cloud); len(paged) != want {
			t.Fatalf("rows = %d, want %d", len(paged), want)
		}
		if !slices.IsSortedFunc(paged, compareKeyset) {
			t.Fatal("rows are not ordered by (fact_kind, scope_id, generation_id, observed_at, fact_id)")
		}
		if paged[0].FactKind != cloud || paged[len(paged)-1].FactKind != code {
			t.Fatalf("kinds must be read in sorted order: first %s, last %s", paged[0].FactKind, paged[len(paged)-1].FactKind)
		}
	})

	t.Run("same_scope_read_excludes_tombstones_and_pages", func(t *testing.T) {
		const scope, generation = "scope-00001", "gen-00001-2"
		paged, err := newLiveReader(db, 3).ListFactsByKind(ctx, scope, generation, []string{code})
		if err != nil {
			t.Fatalf("ListFactsByKind() error = %v", err)
		}
		want := liveRowsPerKind - liveRowsPerKind/liveTombstoneMod
		if len(paged) != want {
			t.Fatalf("rows = %d, want %d", len(paged), want)
		}
		single, err := newLiveReader(db, 1000).ListFactsByKind(ctx, scope, generation, []string{code})
		if err != nil || !slices.Equal(factIDs(paged), factIDs(single)) {
			t.Fatalf("page size changed the result: err=%v", err)
		}
		other, err := newLiveReader(db, 1000).ListFactsByKind(ctx, scope, "gen-00001-1", []string{code})
		if err != nil || len(other) != want {
			t.Fatalf("superseded generation read by id = %d rows, err %v; a same-scope read names its generation", len(other), err)
		}
	})

	t.Run("max_rows_fails_closed_at_exact_boundary", func(t *testing.T) {
		want := expectedActiveLive(t, db, code)
		exact := newLiveReader(db, 500)
		exact.env.MaxRows = want
		got, err := exact.ListActiveFactsByKinds(ctx, []string{code})
		if err != nil || len(got) != want {
			t.Fatalf("MaxRows=%d got len=%d err=%v, want %d rows", want, len(got), err, want)
		}

		for _, capRows := range []int{want - 1, 1000} {
			bounded := newLiveReader(db, 500)
			bounded.env.MaxRows = capRows
			_, err := bounded.ListActiveFactsByKinds(ctx, []string{code})
			var limitErr *RowLimitExceededError
			if !errors.As(err, &limitErr) || limitErr.Limit != capRows {
				t.Fatalf("MaxRows=%d error = %v, want *RowLimitExceededError with Limit=%d", capRows, err, capRows)
			}
		}
	})
}

// TestSharedSnapshotKeepsOnePointInTimeViewLive proves that inputs read through
// one WithSnapshot see the same committed state even when another session
// commits a new fact and flips a scope's active generation between the reads,
// and that two standalone reads (no shared snapshot) do see the change.
func TestSharedSnapshotKeepsOnePointInTimeViewLive(t *testing.T) {
	db := openLiveDB(t)
	code, cloud := kindForFamily(t, "code"), kindForFamily(t, "cloud_infra")
	seedBulk(t, db, []string{code, cloud})
	ctx := context.Background()

	commitChange := func() {
		mustExec(t, db, `UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 'gen-00001-2'`)
		mustExec(t, db, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ('gen-00001-3', 'scope-00001', 'snapshot', now(), now(), 'active', now())`)
		mustExec(t, db, `UPDATE ingestion_scopes SET active_generation_id = 'gen-00001-3' WHERE scope_id = 'scope-00001'`)
		mustExec(t, db, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at)
			VALUES ('late-cloud', 'scope-00001', 'gen-00001-3', $1, fact_domain_family($1), 'late', 'git', 'late', now(), now())`, cloud)
	}

	wantCloud := expectedActiveLive(t, db, cloud)
	var firstCode, secondCode, snapshotCloud []facts.Envelope
	err := newLiveReader(db, 500).WithSnapshot(ctx, func(fr FactReader) error {
		var err error
		if firstCode, err = fr.ListActiveFactsByKinds(ctx, []string{code}); err != nil {
			return err
		}
		commitChange()
		if snapshotCloud, err = fr.ListActiveFactsByKinds(ctx, []string{cloud}); err != nil {
			return err
		}
		secondCode, err = fr.ListActiveFactsByKinds(ctx, []string{code})
		return err
	})
	if err != nil {
		t.Fatalf("WithSnapshot() error = %v", err)
	}
	if len(snapshotCloud) != wantCloud {
		t.Fatalf("cloud input saw %d rows after a concurrent commit, want the snapshot's %d", len(snapshotCloud), wantCloud)
	}
	for _, row := range snapshotCloud {
		if row.FactID == "late-cloud" {
			t.Fatal("a row committed after the snapshot began leaked into a later input")
		}
	}
	if !slices.Equal(factIDs(firstCode), factIDs(secondCode)) {
		t.Fatal("re-reading the same input inside one snapshot returned a different set")
	}

	// Positive control: outside a shared snapshot the committed change is visible.
	fresh, err := newLiveReader(db, 500).ListActiveFactsByKinds(ctx, []string{cloud})
	if err != nil {
		t.Fatalf("fresh read: %v", err)
	}
	if !slices.Contains(factIDs(fresh), "late-cloud") {
		t.Fatal("control read did not see the committed change: the isolation check proves nothing")
	}
}

// TestListActiveFactsByKindsFoldsDeltaOverBaseLive proves a delta-active scope
// returns its delta rows plus the surviving base rows, never delta rows alone.
func TestListActiveFactsByKindsFoldsDeltaOverBaseLive(t *testing.T) {
	db := openLiveDB(t)
	ctx := context.Background()
	insertLiveScope(t, db, "sd", "sd-delta")
	insertLiveGeneration(t, db, "sd-base", "sd", "completed", false, "c1", "")
	insertLiveGeneration(t, db, "sd-delta", "sd", "active", true, "", "c1")
	insert := func(id, gen, kind, key string, tombstone bool, payload string) {
		insertLiveFact(t, db, id, "sd", gen, kind, key, tombstone, payload)
	}
	insert("base-a", "sd-base", "file", "k-a", false, `{"relative_path":"a.go"}`)
	insert("base-b", "sd-base", "file", "k-b", false, `{"relative_path":"b.go"}`)
	insert("base-c", "sd-base", "file", "k-c", false, `{"relative_path":"c.go"}`)
	insert("delta-repo", "sd-delta", "repository", "repo", false, `{"delta_generation":true,"delta_relative_paths":["a.go"],"delta_deleted_relative_paths":["c.go"]}`)
	insert("delta-a", "sd-delta", "file", "k-a", false, `{"relative_path":"a.go"}`)
	insert("delta-c-tombstone", "sd-delta", "file", "k-c", true, `{"relative_path":"c.go"}`)

	rows, err := newLiveReader(db, 500).ListActiveFactsByKinds(ctx, []string{"file"})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v", err)
	}
	if !slices.IsSortedFunc(rows, compareKeyset) {
		t.Fatalf("delta-merged rows are not ordered by (fact_kind, scope_id, generation_id, observed_at, fact_id): %v", factIDs(rows))
	}
	if got, want := factIDs(rows), []string{"base-b", "delta-a"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v in keyset order: delta replaces base-a, tombstone removes base-c, base-b survives", got, want)
	}
}

// TestListActiveFactsByKindsRefusesMissingDeltaBaseLive proves a delta-active
// scope with no resolvable base fails the read instead of returning a partial
// scope.
func TestListActiveFactsByKindsRefusesMissingDeltaBaseLive(t *testing.T) {
	db := openLiveDB(t)
	insertLiveScope(t, db, "sx", "sx-delta")
	insertLiveGeneration(t, db, "sx-delta", "sx", "active", true, "", "missing-commit")
	insertLiveFact(t, db, "x1", "sx", "sx-delta", "file", "k", false, `{}`)

	_, err := newLiveReader(db, 500).ListActiveFactsByKinds(context.Background(), []string{"file"})
	var refused *DeltaBaseRefusedError
	if !errors.As(err, &refused) || refused.ScopeID != "sx" {
		t.Fatalf("error = %v, want *DeltaBaseRefusedError for scope sx", err)
	}
}

// TestListActiveFactsByKindsRefusesMissingDeltaBaseWithNoLiveKindRowsLive
// proves a missing base still fails closed when the delta has 0 live rows of
// the requested kind.
func TestListActiveFactsByKindsRefusesMissingDeltaBaseWithNoLiveKindRowsLive(t *testing.T) {
	db := openLiveDB(t)
	insertLiveScope(t, db, "sz", "sz-delta")
	insertLiveGeneration(t, db, "sz-delta", "sz", "active", true, "", "missing-commit")
	insertLiveFact(t, db, "repo-only", "sz", "sz-delta", "repository", "repo", false, `{"delta_generation":true}`)

	_, err := newLiveReader(db, 500).ListActiveFactsByKinds(context.Background(), []string{"file"})
	var refused *DeltaBaseRefusedError
	if !errors.As(err, &refused) || refused.ScopeID != "sz" {
		t.Fatalf("error = %v, want *DeltaBaseRefusedError for scope sz with 0 live file rows", err)
	}
}

// TestListActiveFactsByKindsRefusesPrunedDeltaBaseWithNoLiveKindRowsLive
// proves a retention-pruned superseded base still fails closed when the delta
// has 0 live rows of the requested kind.
func TestListActiveFactsByKindsRefusesPrunedDeltaBaseWithNoLiveKindRowsLive(t *testing.T) {
	db := openLiveDB(t)
	insertLiveScope(t, db, "sp", "sp-delta")
	insertLiveGeneration(t, db, "sp-base", "sp", "superseded", false, "c1", "")
	insertLiveGeneration(t, db, "sp-delta", "sp", "active", true, "", "c1")
	mustExec(t, db, `INSERT INTO generation_retention_events
		(event_id, scope_id_hash, generation_id_hash, scope_class, policy_scope, policy_revision, reason, pruned_at)
		VALUES ('prune-sp', $1, $2, 'repository', 'generation', 'v1', 'retention', now())`,
		retentionHash("scope", "sp"), retentionHash("generation", "sp-base"))

	_, err := newLiveReader(db, 500).ListActiveFactsByKinds(context.Background(), []string{"file"})
	var refused *DeltaBaseRefusedError
	if !errors.As(err, &refused) || refused.ScopeID != "sp" {
		t.Fatalf("error = %v, want *DeltaBaseRefusedError for pruned scope sp with 0 live file rows", err)
	}
}

// TestListActiveFactsByKindsAllowsUnprunedBaseWithNoLiveKindRowsLive proves a
// valid unpruned base with 0 rows of the requested kind still succeeds.
func TestListActiveFactsByKindsAllowsUnprunedBaseWithNoLiveKindRowsLive(t *testing.T) {
	db := openLiveDB(t)
	insertLiveScope(t, db, "su", "su-delta")
	insertLiveGeneration(t, db, "su-base", "su", "completed", false, "c1", "")
	insertLiveGeneration(t, db, "su-delta", "su", "active", true, "", "c1")
	insertLiveFact(t, db, "base-repo", "su", "su-base", "repository", "repo", false, `{}`)
	insertLiveFact(t, db, "delta-repo", "su", "su-delta", "repository", "repo", false, `{"delta_generation":true}`)

	rows, err := newLiveReader(db, 500).ListActiveFactsByKinds(context.Background(), []string{"file"})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v, want success for unpruned base with 0 file rows", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0 file rows", len(rows))
	}
}
