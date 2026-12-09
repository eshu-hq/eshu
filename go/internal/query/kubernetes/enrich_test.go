// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// keyedLiveStore answers LookupLiveObjects by (cluster_id, object_id) keys and
// the scope grant, the way BuildLookupLiveObjectsQuery does.
type keyedLiveStore struct {
	fakeLiveObjectStore
	err error
}

func (s *keyedLiveStore) LookupLiveObjects(_ context.Context, l LiveObjectLookup) ([]ResourceRow, error) {
	s.calls++
	s.lastLookup = &l
	if s.err != nil {
		return nil, s.err
	}
	want := make(map[ObjectKey]struct{}, len(l.Keys))
	for _, k := range l.Keys {
		want[k] = struct{}{}
	}
	var out []ResourceRow
	for _, r := range s.rows {
		if _, ok := want[ObjectKey{ClusterID: r.ClusterID, ObjectID: r.ObjectID}]; !ok {
			continue
		}
		if !l.Grant.AllScopes && !slices.Contains(l.Grant.AllowedScopeIDs, r.ScopeID) && !slices.Contains(l.Grant.AllowedRepositoryIDs, r.ScopeID) {
			continue
		}
		out = append(out, r)
		if len(out) == l.Limit {
			break
		}
	}
	return out, nil
}

type errRepoBinder struct{ err error }

func (b errRepoBinder) BindRepoLiveObjects(context.Context, string, ResourceGrant, int) (RepoBinding, error) {
	return RepoBinding{}, b.err
}

func liveRows(n int, scope string) ([]ResourceRow, []ObjectKey) {
	rows := make([]ResourceRow, 0, n)
	keys := make([]ObjectKey, 0, n)
	for i := range n {
		id := fmt.Sprintf("obj-%02d", i)
		rows = append(rows, ResourceRow{ObjectID: id, ClusterID: "c1", Kind: "Deployment", Name: id, ScopeID: scope})
		keys = append(keys, ObjectKey{ClusterID: "c1", ObjectID: id})
	}
	return rows, keys
}

func TestLiveEnricherAttachesBoundObjects(t *testing.T) {
	rows, keys := liveRows(3, "scope-a")
	store := &keyedLiveStore{fakeLiveObjectStore: fakeLiveObjectStore{rows: rows}}
	binder := &fakeRepoBinder{binding: RepoBinding{Keys: keys}}
	section, err := LiveEnricher{Store: store, Binder: binder}.ForRepository(context.Background(), "repo-1", ResourceGrant{AllScopes: true})
	if err != nil {
		t.Fatalf("ForRepository() error = %v", err)
	}
	if binder.repo != "repo-1" {
		t.Fatalf("binder repo = %q, want repo-1", binder.repo)
	}
	if section.Status != LiveSectionAttached || section.Count != 3 || len(section.Objects) != 3 || section.Truncated {
		t.Fatalf("section = %+v, want attached with 3 objects", section)
	}
	if store.lastLookup.Limit != LiveEnrichmentMaxObjects+1 || len(store.lastLookup.Keys) != 3 {
		t.Fatalf("lookup = %+v, want limit %d over 3 keys", store.lastLookup, LiveEnrichmentMaxObjects+1)
	}
}

func TestLiveEnricherBoundsAndFlagsTruncation(t *testing.T) {
	rows, keys := liveRows(LiveEnrichmentMaxObjects+5, "scope-a")
	store := &keyedLiveStore{fakeLiveObjectStore: fakeLiveObjectStore{rows: rows}}
	binder := &fakeRepoBinder{binding: RepoBinding{Keys: keys, Truncated: true}}
	section, err := LiveEnricher{Store: store, Binder: binder}.ForRepository(context.Background(), "repo-1", ResourceGrant{AllScopes: true})
	if err != nil {
		t.Fatalf("ForRepository() error = %v", err)
	}
	if len(section.Objects) != LiveEnrichmentMaxObjects || section.Count != LiveEnrichmentMaxObjects || !section.Truncated || !section.BindingTruncated {
		t.Fatalf("section objects=%d count=%d truncated=%v binding_truncated=%v, want %d/%d/true/true",
			len(section.Objects), section.Count, section.Truncated, section.BindingTruncated, LiveEnrichmentMaxObjects, LiveEnrichmentMaxObjects)
	}
}

func TestLiveEnricherHonorsScopeGrant(t *testing.T) {
	rows, keys := liveRows(2, "scope-a")
	rows[1].ScopeID = "scope-b"
	store := &keyedLiveStore{fakeLiveObjectStore: fakeLiveObjectStore{rows: rows}}
	binder := &fakeRepoBinder{binding: RepoBinding{Keys: keys}}
	section, err := LiveEnricher{Store: store, Binder: binder}.ForRepository(context.Background(), "repo-1",
		ResourceGrant{AllowedScopeIDs: []string{"scope-a"}})
	if err != nil {
		t.Fatalf("ForRepository() error = %v", err)
	}
	if section.Count != 1 || section.Objects[0].ObjectID != "obj-00" {
		t.Fatalf("section = %+v, want only the granted scope-a object", section)
	}
	if !slices.Equal(store.lastLookup.Grant.AllowedScopeIDs, []string{"scope-a"}) {
		t.Fatalf("lookup grant = %+v, want the caller grant passed through", store.lastLookup.Grant)
	}
}

func TestLiveEnricherSkipsReadsWithoutGrantOrBinding(t *testing.T) {
	_, keys := liveRows(2, "scope-a")
	store := &keyedLiveStore{}
	binder := &fakeRepoBinder{binding: RepoBinding{Keys: keys}}
	enricher := LiveEnricher{Store: store, Binder: binder}

	section, err := enricher.ForRepository(context.Background(), "repo-1", ResourceGrant{})
	if err != nil || section.Status != LiveSectionNotGranted || binder.repo != "" || store.calls != 0 {
		t.Fatalf("empty grant: section=%+v err=%v binder=%q calls=%d, want not_granted with no reads", section, err, binder.repo, store.calls)
	}

	binder.binding = RepoBinding{}
	section, err = enricher.ForRepository(context.Background(), "repo-1", ResourceGrant{AllScopes: true})
	if err != nil || section.Status != LiveSectionNoBinding || store.calls != 0 || section.Objects == nil {
		t.Fatalf("no binding: section=%+v err=%v calls=%d, want no_binding, empty objects, no lookup", section, err, store.calls)
	}
}

func TestLiveEnricherReportsUnavailableAndReadFailures(t *testing.T) {
	section, err := LiveEnricher{}.ForRepository(context.Background(), "repo-1", ResourceGrant{AllScopes: true})
	if err != nil || section.Status != LiveSectionUnavailable || section.Objects == nil {
		t.Fatalf("unconfigured: section=%+v err=%v, want unavailable without error", section, err)
	}

	bindErr := errors.New("graph down")
	section, err = LiveEnricher{Store: &keyedLiveStore{}, Binder: errRepoBinder{err: bindErr}}.
		ForRepository(context.Background(), "repo-1", ResourceGrant{AllScopes: true})
	if !errors.Is(err, bindErr) || section.Status != LiveSectionReadFailed {
		t.Fatalf("binder failure: section=%+v err=%v, want read_failed wrapping the cause", section, err)
	}

	_, keys := liveRows(1, "scope-a")
	lookupErr := errors.New("pg down")
	section, err = LiveEnricher{Store: &keyedLiveStore{err: lookupErr}, Binder: &fakeRepoBinder{binding: RepoBinding{Keys: keys}}}.
		ForRepository(context.Background(), "repo-1", ResourceGrant{AllScopes: true})
	if !errors.Is(err, lookupErr) || section.Status != LiveSectionReadFailed || section.Objects == nil {
		t.Fatalf("lookup failure: section=%+v err=%v, want read_failed wrapping the cause", section, err)
	}
}

func TestGrantFromAccessMapsEmptyFilterToEmptyGrant(t *testing.T) {
	if !GrantFromAccess(querycontract.RepositoryAccessFilter{}).empty() {
		t.Fatal("zero access filter must map to an empty grant")
	}
}
