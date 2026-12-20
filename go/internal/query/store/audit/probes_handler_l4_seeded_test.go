// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// changedSinceRecordedStores is every store token the repository changed-since
// route reads across changedSinceHandlerProbes: the legacy fact_records diff
// and tombstone probe (collector kinds only, through the NOT LIKE
// 'reducer\_%' exclusion), the retention-expiry lookup, and the four
// link-ledger tables the ledger read switch adds. ingestion_scopes and
// scope_generations are read too, but they are structural tables, so Classify
// gives them no token.
var changedSinceRecordedStores = []string{
	audit.StoreFactRecordsCollector,
	audit.ReadTablePrefix + "changed_since_key_state",
	audit.ReadTablePrefix + "changed_since_link_deltas",
	audit.ReadTablePrefix + "changed_since_links",
	audit.ReadTablePrefix + "changed_since_scope_cursor",
	audit.ReadTablePrefix + "generation_retention_events",
}

// withScopedGrants returns base plus a scoped-grant variant of each probe, the
// derivation handlerProbes applies to every registered family.
func withScopedGrants(base []handlerProbe) []handlerProbe {
	return append(append([]handlerProbe{}, base...), scopedGrantProbes(base)...)
}

// TestChangedSinceDeclarationNamesEveryRecordedStore is the seeded pair for
// the freshness.changed_since declaration. RED: the old declaration, which
// named only the two lifecycle tables although its notes describe a
// fact_records diff, misses every store the route reads. GREEN: the matrix
// declaration covers every read of every probe in every grant state.
func TestChangedSinceDeclarationNamesEveryRecordedStore(t *testing.T) {
	probes := withScopedGrants(changedSinceHandlerProbes())
	var parts []audit.Used
	for _, r := range registeredRunsFor(t, probes) {
		if r.reads == 0 && !scopedVariant(r.probe.variant) {
			t.Errorf("%s issued no read: the probe drives nothing", r.probe.variant)
		}
		parts = append(parts, r.used)
	}
	all := audit.Union(parts...)
	if len(all.Unresolved) != 0 {
		t.Fatalf("changed-since reads classified unresolved: %v", all.Unresolved)
	}
	if got := storeSet(all); !slices.Equal(got, changedSinceRecordedStores) {
		t.Fatalf("changed-since stores = %v, want %v (a canned chain stopped early, or the route changed)", got, changedSinceRecordedStores)
	}
	old := []string{audit.ReadTablePrefix + "scope_generations", audit.ReadTablePrefix + "ingestion_scopes"}
	var missing []string
	for _, violation := range audit.UndeclaredFor("freshness.changed_since", old, all) {
		missing = append(missing, violation.Store)
	}
	if !slices.Equal(missing, changedSinceRecordedStores) {
		t.Errorf("RED: the old declaration missed %v, want every recorded store %v", missing, changedSinceRecordedStores)
	}
	declared := declaredStores(t)["freshness.changed_since"]
	for i, p := range probes {
		for _, violation := range audit.UndeclaredFor("freshness.changed_since", declared, parts[i]) {
			t.Errorf("GREEN: %s reads %s but declares %v", p.variant, violation, declared)
		}
	}
}

// changedSinceCanaryStatements returns every statement the changed-since
// probes issue, labelled by variant, from their registered runs.
func changedSinceCanaryStatements(t testing.TB) []canaryStatement {
	t.Helper()
	var out []canaryStatement
	for _, r := range registeredRunsFor(t, changedSinceHandlerProbes()) {
		for _, statement := range r.statements {
			out = append(out, canaryStatement{r.probe.variant, statement.SQL, statement.Args})
		}
	}
	return out
}

// TestChangedSinceCanaryPinIsExercisedAndGoesStale is the seeded set for the
// kindBareColumnPins entry. RED: without it the canary flags alias fact in
// the legacy diff. GREEN: with it the changed-since statements pass. The pin
// accepts only alias fact in that statement, so another kindless alias there
// is still flagged, and a statement that no longer holds the pinned fragment
// leaves the pin stale and alias fact flagged again.
func TestChangedSinceCanaryPinIsExercisedAndGoesStale(t *testing.T) {
	t.Parallel()
	statements := changedSinceCanaryStatements(t)
	unpinned := kindCanaryProblems(statements, nil, nil)
	if len(unpinned) == 0 {
		t.Fatal("RED: the canary accepted the changed-since statements with no pin")
	}
	for _, problem := range unpinned {
		if !strings.Contains(problem, `fact_records alias "fact"`) || !strings.Contains(problem, "WITH prior_keys AS (") {
			t.Errorf("RED: a canary problem the pin does not cover: %s", problem)
		}
	}
	if got := kindCanaryProblems(statements, kindBareColumnPins, nil); len(got) != 0 {
		t.Errorf("GREEN: the canary rejected the pinned changed-since statements: %v", got)
	}
	var diff canaryStatement
	for _, statement := range statements {
		if strings.Contains(normalized(statement.sql), kindBareColumnPins[0].statement) {
			diff = statement
			break
		}
	}
	if diff.sql == "" {
		t.Fatal("no changed-since statement holds the pinned fragment")
	}
	other := diff
	other.sql = strings.Replace(diff.sql, "prior_duplicate_hashes AS (",
		"other_rows AS (SELECT other.payload FROM fact_records AS other WHERE other.scope_id = $1),\nprior_duplicate_hashes AS (", 1)
	got := kindCanaryProblems([]canaryStatement{other}, kindBareColumnPins, nil)
	if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, `fact_records alias "other"`) }) {
		t.Errorf("RED: the pin accepted a kindless alias it does not name: %v", got)
	}
	changed := diff
	changed.sql = strings.ReplaceAll(diff.sql, "JOIN suspect_keys AS suspect", "JOIN suspect_keys AS candidate")
	got = kindCanaryProblems([]canaryStatement{changed}, kindBareColumnPins, nil)
	if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, "no longer exercised") }) ||
		!slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, `fact_records alias "fact"`) }) {
		t.Errorf("RED: a changed statement left the pin exercised or alias fact accepted: %v", got)
	}
}

// TestCloudResourceListPinAttributesEveryKind is the seeded set for the
// cloud resource list kindFreeReads pin. RED: unpinned, every list statement
// is unresolved. GREEN: pinned, each attributes the owner ledger and both
// fact_records tokens (plus graph when owning_repo_id resolves WorkloadInstance
// USES edges), which the declaration names, and a declaration without any of
// those tokens fails. A scope-ids-only grant without repository access on
// owning_repo_id fails closed with zero reads. The pin applies to the list read
// alone: the store's runtime-digest and candidate-inventory statements, whose
// liveness check carries no AppSync exclusion, stay unresolved.
func TestCloudResourceListPinAttributesEveryKind(t *testing.T) {
	t.Parallel()
	const cloudResourceList = "platform_impact.cloud_resource_list"
	declared := declaredStores(t)[cloudResourceList]
	if !slices.Contains(declared, audit.StoreGraph) {
		t.Errorf("the declaration %v must name graph for hydration and WorkloadInstance ownership", declared)
	}
	wantSQL := []string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer, audit.ReadTablePrefix + "graph_node_owner"}
	for _, r := range registeredRunsFor(t, withScopedGrants(cloudResourceListHandlerProbes())) {
		p := r.probe
		hasOwningRepo := strings.Contains(p.variant, "extended filters") || strings.Contains(p.variant, "owning_repo_id")
		scopeIDsOnly := strings.HasSuffix(p.variant, ", scoped grant, scope ids only")
		if hasOwningRepo && scopeIDsOnly {
			if len(r.graphReads) != 0 || len(r.statements) != 0 {
				t.Errorf("%s: scope-ids-only grant on owning_repo_id must fail closed with zero reads, got graph=%d sql=%d", p.variant, len(r.graphReads), len(r.statements))
			}
			continue
		}
		// Unscoped summary and resource-types probes without management_origin,
		// owning_repo_id, or q aggregate directly against Neo4j :CloudResource
		// nodes; scoped variants stay on the fail-closed Postgres graph_node_owner store.
		if p.variant == "summary by resource_type" ||
			p.variant == "summary by provider" ||
			p.variant == "summary by service_kind" ||
			p.variant == "resource types catalog" ||
			p.variant == "resource types filtered" {
			if len(r.graphReads) != 1 || len(r.statements) != 0 {
				t.Errorf("%s: unscoped summary must execute 1 graph read and 0 SQL reads, got graph=%d sql=%d", p.variant, len(r.graphReads), len(r.statements))
				continue
			}
			used := audit.ClassifyGraph(r.graphReads...)
			if got := storeSet(used); !slices.Equal(got, []string{audit.StoreGraph}) || len(used.Unresolved) != 0 {
				t.Errorf("GREEN %s: stores = %v unresolved = %v, want [%s]", p.variant, got, used.Unresolved, audit.StoreGraph)
			}
			if got := audit.UndeclaredFor(cloudResourceList, declared, used); len(got) != 0 {
				t.Errorf("GREEN %s: reads %v beyond %v", p.variant, got, declared)
			}
			narrowed := slices.DeleteFunc(slices.Clone(declared), func(s string) bool { return s == audit.StoreGraph })
			if len(audit.UndeclaredFor(cloudResourceList, narrowed, used)) == 0 {
				t.Errorf("RED %s: a declaration without %s passed", p.variant, audit.StoreGraph)
			}
			continue
		}
		wantGraphReads := 0
		want := wantSQL
		if hasOwningRepo {
			wantGraphReads = 1
			want = slices.Concat([]string{audit.StoreGraph}, wantSQL)
			slices.Sort(want)
		}
		// #12438/#12444: summary, resource-types, and origin-filtered list variants
		// first probe the dual stamped markers
		// (graph_node_owner_backfill_state). The probe's default-false EXISTS
		// also triggers the runner's Found second pass, so a run records the
		// legacy builder (marker absent) and the stamped builders (marker
		// present) as one run, doubling its per-pass graph reads. The
		// origin-inputs builder in the Found pass reads
		// cloud_resource_origin_inputs for management_origin variants.
		if strings.HasPrefix(p.variant, "summary") || strings.HasPrefix(p.variant, "resource types") || strings.Contains(p.variant, "extended filters") {
			want = slices.Concat(want, []string{audit.ReadTablePrefix + "graph_node_owner_backfill_state"})
			if strings.Contains(p.variant, "management_origin") || strings.Contains(p.variant, "extended filters") {
				want = slices.Concat(want, []string{audit.ReadTablePrefix + "cloud_resource_origin_inputs"})
			}
			slices.Sort(want)
			wantGraphReads *= 2
		}
		if len(r.graphReads) != wantGraphReads {
			t.Errorf("%s: recorded %d graph reads, want %d", p.variant, len(r.graphReads), wantGraphReads)
		}
		if len(r.statements) == 0 {
			t.Fatalf("%s issued no read", p.variant)
		}
		// Origin-aware summary and origin-filtered list queries (#12419) explicitly
		// join reducer_cloud_resource_identity and terraform_state_resource in SQL,
		// so they resolve both fact_records tokens even without kindFreeReads pins.
		explicitOriginKinds := strings.Contains(p.variant, "management_origin") || strings.Contains(p.variant, "extended filters")
		unpinned := audit.ClassifyWithKindFreeReads(nil, r.statements...)
		if !explicitOriginKinds && !hasNoKindReason(unpinned) {
			t.Errorf("RED %s: the unpinned list read resolved: stores %v", p.variant, storeSet(unpinned))
		}
		used := audit.Union(classifyStatements(r.statements...), audit.ClassifyGraph(r.graphReads...))
		if got := storeSet(used); !slices.Equal(got, want) || len(used.Unresolved) != 0 {
			t.Errorf("GREEN %s: stores = %v unresolved = %v, want %v", p.variant, got, used.Unresolved, want)
		}
		if got := audit.UndeclaredFor(cloudResourceList, declared, used); len(got) != 0 {
			t.Errorf("GREEN %s: reads %v beyond %v", p.variant, got, declared)
		}
		requiredDrops := []string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer}
		if hasOwningRepo {
			requiredDrops = append(requiredDrops, audit.StoreGraph)
		}
		for _, drop := range requiredDrops {
			narrowed := slices.DeleteFunc(slices.Clone(declared), func(s string) bool { return s == drop })
			if len(audit.UndeclaredFor(cloudResourceList, narrowed, used)) == 0 {
				t.Errorf("RED %s: a declaration without %s passed", p.variant, drop)
			}
		}
	}
	recorder := &audit.Recorder{}
	store := query.NewPostgresCloudResourceListStoreWithReadStore(recorder)
	ctx := context.Background()
	_, _ = store.CurrentAuthorizedCloudResourceUIDs(ctx, []string{"uid:a"}, true, nil, nil)
	_, _ = store.CurrentAuthorizedCloudResourcesByDigest(ctx, []string{"sha256:a"}, true, nil, nil)
	if got := len(recorder.Statements()); got != 2 {
		t.Fatalf("sibling statements = %d, want 2", got)
	}
	for _, statement := range recorder.Statements() {
		if used := audit.Classify(statement); !hasNoKindReason(used) {
			t.Errorf("the list pin applied to a sibling statement: stores %v: %.80s", storeSet(used), strings.TrimSpace(statement.SQL))
		}
	}
}
