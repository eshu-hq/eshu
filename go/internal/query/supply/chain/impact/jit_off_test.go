// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// routeFake is the route tests' reader: the recording queryer plus a snapshot
// beginner whose transaction records the order of what ran inside it, so a test
// can prove which statements ran under a transaction-local jit = off and that
// nothing touches the transaction after it ends.
type routeFake struct {
	*cov7StoreQueryer
	mu     sync.Mutex
	events []string
}

func (f *routeFake) record(event string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
}

func (f *routeFake) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	f.record("begin")
	return &routeFakeTx{fake: f}, nil
}

type routeFakeTx struct {
	fake  *routeFake
	ended bool
}

func (tx *routeFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	tx.fake.record(tx.event(query))
	return tx.fake.QueryContext(ctx, query, args...)
}

func (tx *routeFakeTx) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	tx.fake.record(tx.event(query))
	return tx.fake.QueryRowContext(ctx, query, args...)
}

// event names a statement run inside the transaction: the jit switch, or the
// read of one route.
func (tx *routeFakeTx) event(query string) string {
	if tx.ended {
		return "USED AFTER END"
	}
	if strings.Contains(query, "set_config('jit'") {
		return "jit_off"
	}
	if route := routeOf(query); route != "" {
		return "read:" + string(route)
	}
	return "other"
}

func (tx *routeFakeTx) Commit() error   { tx.fake.record("commit"); tx.ended = true; return nil }
func (tx *routeFakeTx) Rollback() error { tx.fake.record("rollback"); tx.ended = true; return nil }

// TestJITIsOffOnlyForTheSupplementAndImageReads pins the ruling's JIT rule: the two
// routes (and no other) run their one statement inside a short read transaction
// after a transaction-local jit = off. The supplement route's V reads were measured
// per plan state (custom plan about 82 percent faster; generic plan 68 percent for
// the list and neutral for the counts); the image route takes the wrapper by ruling
// with no measured pair of its own (its QA median is a B3 return line). The setting
// is transaction-local (set_config(..., true)), never session or pool wide, and the
// transaction ends before the call returns.
func TestJITIsOffOnlyForTheSupplementAndImageReads(t *testing.T) {
	t.Parallel()
	for _, tc := range existenceFilters {
		wantJIT := tc.want == RouteWinnersSupplement || tc.want == RouteSupportsImage
		for what, call := range map[string]func(*routeFake) error{
			"list": func(f *routeFake) error {
				filter := FindingFilter{Limit: 10, Status: "affected_exact", ImageRef: tc.image, DetectionProfile: tc.profile}
				if tc.granted {
					filter.AllowedScopeIDs = []string{"scope:a"}
				}
				_, err := NewPostgresFindingStoreWithReadStore(f, true).ListSupplyChainImpactFindings(t.Context(), filter)
				return err
			},
			"count": func(f *routeFake) error {
				filter := AggregateFilter{Status: "affected_exact", ImageRef: tc.image, DetectionProfile: tc.profile}
				if tc.granted {
					filter.AllowedRepositoryIDs = []string{"repository:r"}
				}
				_, err := NewPostgresAggregateStoreWithReadStore(f, true).CountSupplyChainImpactFindings(t.Context(), filter)
				return err
			},
			"inventory": func(f *routeFake) error {
				filter := AggregateFilter{Status: "affected_exact", ImageRef: tc.image, DetectionProfile: tc.profile}
				if tc.granted {
					filter.AllowedRepositoryIDs = []string{"repository:r"}
				}
				_, err := NewPostgresAggregateStoreWithReadStore(f, true).SupplyChainImpactInventory(t.Context(), filter, InventoryByStatus, 10, 0)
				return err
			},
			"grouped": func(f *routeFake) error {
				store := NewPostgresGroupedInventoryStoreWithReadStore(f, true, nil)
				store.Now = func() time.Time { return time.Now().UTC() }
				filter := AggregateFilter{ImageRef: tc.image, DetectionProfile: tc.profile}
				if tc.granted {
					filter.AllowedScopeIDs = []string{"scope:a"}
				}
				_, err := store.SupplyChainImpactGroupedInventory(t.Context(), filter, GroupedInventoryByService, 10, 0)
				return err
			},
		} {
			t.Run(tc.name+"/"+what, func(t *testing.T) {
				t.Parallel()
				fake := routeQueryer()
				if err := call(fake); err != nil {
					t.Fatalf("%s = %v", what, err)
				}
				got := strings.Join(fake.events, ",")
				if !wantJIT {
					if got != "" {
						t.Fatalf("route %q opened a transaction: %s", tc.want, got)
					}
					return
				}
				want := "begin,jit_off,read:" + string(tc.want) + ",commit"
				if got != want {
					t.Fatalf("route %q ran %q, want %q", tc.want, got, want)
				}
			})
		}
	}
}

// TestExplainSwitchesJITOffOnlyBeforeTheKeyedSelectorRead pins ruling item-f-identity 4.1: the
// transaction-local jit switch is confined to the list, count, inventory and grouped reads of the
// supplement and image routes AND the ungranted explain selector reads — the decide-first keyed
// read and the identity-first finding-id read (#11370), which share the MATERIALIZED lazy-CTE
// shape the planner prices above jit_above_cost — each running it inside the snapshot already
// open, immediately before its statement. No other explain lookup (granted, public id, image
// selector, legacy selector) sets it.
func TestExplainSwitchesJITOffOnlyBeforeTheKeyedSelectorRead(t *testing.T) {
	t.Parallel()
	granted := []string{"scope:a"}
	for name, tc := range map[string]struct {
		filter  packet.ExplanationFilter
		wantJIT bool
	}{
		"granted selector": {packet.ExplanationFilter{CVEID: "CVE-2026-1", PackageID: "pkg:npm/p", AllowedScopeIDs: granted}, false},
		"ungranted public id then the identity-first fallback": {
			packet.ExplanationFilter{FindingID: "finding:a"}, true,
		},
		"ungranted image":        {packet.ExplanationFilter{CVEID: "CVE-2026-1", ImageRef: "registry.example/a:1"}, false},
		"ungranted public + img": {packet.ExplanationFilter{FindingID: "finding:a", ImageRef: "registry.example/a:1"}, false},
		"finding id with a package takes the identity-first read":    {packet.ExplanationFilter{FindingID: "finding:a", PackageID: "pkg:npm/p"}, true},
		"finding id with a repository takes the identity-first read": {packet.ExplanationFilter{FindingID: "finding:a", RepositoryID: "repository:a"}, true},
		"finding id with a subject digest takes the identity-first read": {
			packet.ExplanationFilter{FindingID: "finding:a", SubjectDigest: "sha256:x"}, true,
		},
		"ungranted CVE selector":              {packet.ExplanationFilter{CVEID: "CVE-2026-1", PackageID: "pkg:npm/p"}, true},
		"ungranted advisory selector":         {packet.ExplanationFilter{AdvisoryID: "GHSA-1", RepositoryID: "repository:a"}, true},
		"finding id miss then a CVE selector": {packet.ExplanationFilter{FindingID: "finding:a", CVEID: "CVE-2026-1"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := routeQueryer()
			_, _ = NewPostgresFindingStoreWithReadStore(fake, true).ExplainSupplyChainImpact(t.Context(), tc.filter)
			events := strings.Join(fake.events, ",")
			switch {
			case tc.wantJIT && !strings.Contains(events, "jit_off,read:supports_selector"):
				t.Fatalf("the keyed selector read did not run right after the jit switch: %s", events)
			case !tc.wantJIT && strings.Contains(events, "jit_off"):
				t.Fatalf("an explain that is not the keyed selector read switched jit off: %s", events)
			case strings.Contains(events, "USED AFTER END"):
				t.Fatalf("the snapshot was used after it ended: %s", events)
			}
		})
	}
}
