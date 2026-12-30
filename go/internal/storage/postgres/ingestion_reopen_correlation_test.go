// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// TestReopenSucceededReducerWorkItemsReplaysListedItems proves the generic
// correlation reopen lists succeeded work items per domain and calls
// ReopenSucceeded (one guarded UPDATE) for each, skipping blank IDs. This is the
// rc-1 keystone: deployable_unit_correlation must be replayed after the resolved
// DEPLOYS_FROM relationships it consumes exist.
func TestReopenSucceededReducerWorkItemsReplaysListedItems(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 26, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		// One gated list query (#8283) returns two changed ids, a blank that
		// must be skipped, and one unchanged id the gate leaves succeeded.
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"work-item-1", true}, {"", true}, {"work-item-2", true}, {"work-item-3", false}}},
		},
		execResults: []sql.Result{
			rowsAffectedResult{rowsAffected: 2},
		},
	}
	store := IngestionStore{database: db, Now: func() time.Time { return now }}

	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"deployable_unit_correlation"},
	)
	if err != nil {
		t.Fatalf("ReopenSucceededReducerWorkItems() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("list query count = %d, want %d", got, want)
	}
	if got := db.queries[0]; !strings.Contains(got.query, "domain = $1") ||
		!strings.Contains(got.query, "status = 'succeeded'") {
		t.Fatalf("list query = %q, want domain-parameterized succeeded selection", got.query)
	}
	if got, want := got0Arg(db.queries[0].args), "deployable_unit_correlation"; got != want {
		t.Fatalf("list query domain arg = %v, want %v", got, want)
	}
	if got := db.queries[0].query; got != backfill.ListDeployableUnitReopenCandidatesQuery {
		t.Fatalf("deployable_unit_correlation list query is not the changed-evidence listing:\n%s", got)
	}
	// Two changed non-blank ids => ONE ordered set-based batch reopen UPDATE +
	// ONE pg_notify wake; the blank id and the unchanged id are skipped.
	reopenCount, notifyCount := 0, 0
	for _, exec := range db.execs {
		switch {
		case strings.Contains(exec.query, "UPDATE fact_work_items"):
			reopenCount++
			if !strings.Contains(exec.query, `ORDER BY work_item_id COLLATE "C" ASC`) ||
				!strings.Contains(exec.query, "FOR NO KEY UPDATE") {
				t.Fatalf("batch reopen query missing L1 lock ordering:\n%s", exec.query)
			}
			ids, ok := exec.args[1].(array.StringArray)
			if !ok || !reflect.DeepEqual([]string(ids), []string{"work-item-1", "work-item-2"}) {
				t.Fatalf("batch reopen ids = %T (%v), want [work-item-1 work-item-2]", exec.args[1], exec.args[1])
			}
		case strings.Contains(exec.query, "pg_notify"):
			notifyCount++
		default:
			t.Fatalf("unexpected reopen exec query: %s", exec.query)
		}
	}
	if got, want := reopenCount, 1; got != want {
		t.Fatalf("reopen UPDATE count = %d, want %d (single set-based batch)", got, want)
	}
	if got, want := notifyCount, 1; got != want {
		t.Fatalf("reopen pg_notify count = %d, want %d", got, want)
	}
}

// TestReopenSucceededReducerWorkItemsSkipsBlankDomains proves whitespace-only or
// empty domains never reach the database.
func TestReopenSucceededReducerWorkItemsSkipsBlankDomains(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := IngestionStore{database: db, Now: time.Now}

	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"", "   "},
	)
	if err != nil {
		t.Fatalf("ReopenSucceededReducerWorkItems() error = %v, want nil", err)
	}
	if got := len(db.queries); got != 0 {
		t.Fatalf("blank domains issued %d queries, want 0", got)
	}
	if got := len(db.execs); got != 0 {
		t.Fatalf("blank domains issued %d execs, want 0", got)
	}
}

// TestReopenSucceededReducerWorkItemsRequiresDB proves a nil db is a hard error
// rather than a silent no-op.
func TestReopenSucceededReducerWorkItemsRequiresDB(t *testing.T) {
	t.Parallel()

	store := IngestionStore{}
	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"deployable_unit_correlation"},
	)
	if err == nil {
		t.Fatal("ReopenSucceededReducerWorkItems() error = nil, want db-required error")
	}
	if !strings.Contains(err.Error(), "db is required") {
		t.Fatalf("error = %v, want db-required context", err)
	}
}

// TestReopenSucceededReducerWorkItemsPropagatesReopenError proves a failed
// reopen surfaces with the domain in the wrapped error rather than being
// swallowed.
func TestReopenSucceededReducerWorkItemsPropagatesReopenError(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 26, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"work-item-1", true}}},
		},
		execErrors: []error{errors.New("boom")},
	}
	store := IngestionStore{database: db, Now: func() time.Time { return now }}

	_, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"deployable_unit_correlation"},
	)
	if err == nil {
		t.Fatal("ReopenSucceededReducerWorkItems() error = nil, want reopen failure")
	}
	if !strings.Contains(err.Error(), "reopen deployable_unit_correlation work items") {
		t.Fatalf("error = %v, want domain-tagged reopen context", err)
	}
}

func got0Arg(args []any) any {
	if len(args) == 0 {
		return nil
	}
	return args[0]
}

// TestReopenCorrelationDomainLocksInWorkItemIDOrder pins lock-order rule L1
// (#11728) on the whole pass's reopenCorrelationDomain for both ungated and
// changed-evidence-gated correlation domains: when a listing returns rows in
// reverse work_item_id order (updated_at order), ReopenSucceeded UPDATEs must
// still execute in canonical ascending work_item_id order so concurrent
// maintenance reopen transactions cannot form a two-row lock cycle (40P01).
func TestReopenCorrelationDomainLocksInWorkItemIDOrder(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		domain string
		rows   [][]any
	}{
		{
			name:   "gated kubernetes_correlation_materialization",
			domain: "kubernetes_correlation_materialization",
			rows:   [][]any{{"work-item-c", true}, {"work-item-skip", false}, {"work-item-b", true}, {"work-item-a", true}},
		},
		{
			name:   "gated deployable_unit_correlation",
			domain: "deployable_unit_correlation",
			rows:   [][]any{{"work-item-c", true}, {"work-item-skip", false}, {"work-item-b", true}, {"work-item-a", true}},
		},
		{
			name:   "gated aws_cloud_runtime_drift",
			domain: "aws_cloud_runtime_drift",
			rows:   [][]any{{"work-item-c", true}, {"work-item-skip", false}, {"work-item-b", true}, {"work-item-a", true}},
		},
		{
			name:   "gated container_image_identity",
			domain: "container_image_identity",
			rows:   [][]any{{"work-item-c", true}, {"work-item-skip", false}, {"work-item-b", true}, {"work-item-a", true}},
		},
	}

	want := []string{"work-item-a", "work-item-b", "work-item-c"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeExecQueryer{
				queryResponses: []queueFakeRows{{rows: tc.rows}},
				execResults: []sql.Result{
					rowsAffectedResult{rowsAffected: int64(len(want))},
				},
			}
			store := IngestionStore{database: db, Now: func() time.Time { return now }}
			gotTransitioned, err := store.ReopenSucceededReducerWorkItems(
				context.Background(), nil, nil, []string{tc.domain},
			)
			if err != nil {
				t.Fatalf("ReopenSucceededReducerWorkItems(%s) error = %v, want nil", tc.domain, err)
			}
			if gotTransitioned != int64(len(want)) {
				t.Fatalf("transitioned = %d, want %d", gotTransitioned, len(want))
			}
			var gotOrder []string
			reopenExecs, notifyCount := 0, 0
			for _, exec := range db.execs {
				if strings.Contains(exec.query, "pg_notify") {
					notifyCount++
					continue
				}
				reopenExecs++
				if !strings.Contains(exec.query, `ORDER BY work_item_id COLLATE "C" ASC`) ||
					!strings.Contains(exec.query, "FOR NO KEY UPDATE") {
					t.Fatalf("%s batch reopen query missing L1 lock ordering:\n%s", tc.domain, exec.query)
				}
				if len(exec.args) < 2 {
					t.Fatalf("reopen exec args = %v, want [now, workItemIDs]", exec.args)
				}
				ids, ok := exec.args[1].(array.StringArray)
				if !ok {
					t.Fatalf("reopen exec arg[1] = %T (%v), want array.StringArray", exec.args[1], exec.args[1])
				}
				gotOrder = append(gotOrder, ids...)
			}
			if reopenExecs != 1 {
				t.Fatalf("%s reopen UPDATE count = %d, want 1 set-based batch", tc.domain, reopenExecs)
			}
			if !reflect.DeepEqual(gotOrder, want) {
				t.Fatalf("%s reopen UPDATE order = %v, want %v", tc.domain, gotOrder, want)
			}
			if notifyCount != 1 {
				t.Fatalf("%s pg_notify count = %d, want 1", tc.domain, notifyCount)
			}
		})
	}
}

// TestReopenKubernetesCorrelationMaterializationIsOCIEpochGated is the #12231
// reopen-amplifier regression: every deferred-maintenance pass re-opened every
// succeeded kubernetes_correlation_materialization item even when no OCI
// evidence moved, re-running the identity load in the middle of git and cloud
// ingestion waves. The listing must carry the changed-evidence verdict computed
// from the OCI-only epoch (the arm the domain consumes, never the git or cloud
// arms) and leave unchanged items succeeded.
func TestReopenKubernetesCorrelationMaterializationIsOCIEpochGated(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{"work-item-changed", true}, {"work-item-quiet", false}}}},
		execResults:    []sql.Result{rowsAffectedResult{rowsAffected: 1}},
	}
	store := IngestionStore{database: db, Now: time.Now}
	transitioned, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"kubernetes_correlation_materialization"},
	)
	if err != nil {
		t.Fatalf("ReopenSucceededReducerWorkItems() error = %v, want nil", err)
	}
	if transitioned != 1 {
		t.Fatalf("transitioned = %d, want 1 (the quiet item stays succeeded)", transitioned)
	}
	if len(db.queries) != 1 {
		t.Fatalf("list query count = %d, want 1", len(db.queries))
	}
	query := db.queries[0].query
	for _, want := range []string{"input_changed", "oci_registry.image_manifest", "container_identity_reopen_epochs", "domain = $1"} {
		if !strings.Contains(query, want) {
			t.Fatalf("kubernetes correlation listing lacks %q:\n%s", want, query)
		}
	}
	for _, nonOCI := range []string{"content_entity", "aws_image_reference", "dockerfile_stages"} {
		if strings.Contains(query, nonOCI) {
			t.Fatalf("kubernetes correlation listing gates on non-OCI identity arm %q:\n%s", nonOCI, query)
		}
	}
	for _, exec := range db.execs {
		if len(exec.args) < 2 {
			continue
		}
		if ids, ok := exec.args[1].(array.StringArray); ok && !reflect.DeepEqual([]string(ids), []string{"work-item-changed"}) {
			t.Fatalf("reopened ids = %v, want [work-item-changed]", ids)
		}
	}
}

// TestKubernetesCorrelationOCIQueriesDeriveFromTheIdentityQueries locks the
// #12231 derivation: the OCI arm is a verbatim disjunct of the 7-arm filter
// (so the identity partial indexes still apply), and the OCI page and probe
// texts are the shipped identity texts with only that filter swapped.
func TestKubernetesCorrelationOCIQueriesDeriveFromTheIdentityQueries(t *testing.T) {
	t.Parallel()

	if !strings.Contains(identityFactFilterSQL, kubernetesCorrelationOCIFactFilterSQL) {
		t.Fatalf("OCI arm is not a verbatim disjunct of identityFactFilterSQL:\n%s", kubernetesCorrelationOCIFactFilterSQL)
	}
	for name, query := range map[string]string{
		"page":    listActiveKubernetesCorrelationOCISourceFactsQuery,
		"probe":   probeKubernetesCorrelationOCIEpochQuery,
		"listing": listKubernetesCorrelationReopenCandidatesQuery,
	} {
		if strings.Contains(query, identityFactFilterSQL) || !strings.Contains(query, kubernetesCorrelationOCIFactFilterSQL) {
			t.Fatalf("%s query did not swap the 7-arm filter for the OCI arm:\n%s", name, query)
		}
	}
	if strings.Contains(listActiveKubernetesCorrelationOCISourceFactsQuery, "OR FALSE") {
		t.Fatal("OCI stream query must not carry the retired OR FALSE SubPlan guard (#13184)")
	}
	if !strings.Contains(listActiveKubernetesCorrelationOCISourceFactsQuery, "JOIN fact_records AS fact") {
		t.Fatal("OCI stream query lost the active-generation JOIN (#13184)")
	}
	if !strings.Contains(recordKubernetesCorrelationReopenEpochQuery, "AND domain = 'kubernetes_correlation_materialization'") {
		t.Fatalf("record query does not fence on the kubernetes correlation domain:\n%s", recordKubernetesCorrelationReopenEpochQuery)
	}
	if !strings.Contains(recordContainerIdentityReopenEpochQuery, "AND domain = 'container_image_identity'") {
		t.Fatal("container identity record query lost its domain fence")
	}
}

// TestRecordKubernetesCorrelationReopenEpochRejectsLostClaim proves a zero-row
// upsert (the claim no longer holds the item) surfaces as a claim rejection.
func TestRecordKubernetesCorrelationReopenEpochRejectsLostClaim(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{execResults: []sql.Result{rowsAffectedResult{rowsAffected: 0}}}
	store := IngestionStore{database: db}
	err := store.RecordKubernetesCorrelationReopenEpoch(context.Background(), "work-1",
		time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC),
		reducercontract.KubernetesCorrelationReopenEpoch{EpochCount: 3, EpochFingerprint: "f"})
	if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("error = %v, want ErrExecutionClaimRejected", err)
	}
	if len(db.execs) != 1 || db.execs[0].query != recordKubernetesCorrelationReopenEpochQuery {
		t.Fatalf("execs = %+v, want one record upsert", db.execs)
	}
	if got := db.execs[0].args[5]; got != reducercontract.KubernetesCorrelationMaterializationLogicVersion {
		t.Fatalf("logic version arg = %v, want %d", got, reducercontract.KubernetesCorrelationMaterializationLogicVersion)
	}
}

// The topology epoch prober and recorder are the contract the reducer handler
// consumes (#12231); a signature drift fails compilation here.
var (
	_ reducercontract.KubernetesTopologyReopenEpochProber   = (*FactStore)(nil)
	_ reducercontract.KubernetesTopologyReopenEpochRecorder = IngestionStore{}
)

// TestReopenKubernetesTopologyMaterializationIsBridgeEpochGated is the #12231
// reopen-storm guard for the topology domain: its listing carries the
// changed-evidence verdict computed from the bridge-target epoch, so a quiet
// fleet leaves every succeeded item succeeded instead of re-running the
// cross-scope bridge lookups on every deferred-maintenance pass.
func TestReopenKubernetesTopologyMaterializationIsBridgeEpochGated(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{"topo-changed", true}, {"topo-quiet", false}}}},
		execResults:    []sql.Result{rowsAffectedResult{rowsAffected: 1}},
	}
	store := IngestionStore{database: db, Now: time.Now}
	transitioned, err := store.ReopenSucceededReducerWorkItems(
		context.Background(), nil, nil, []string{"kubernetes_topology_materialization"},
	)
	if err != nil {
		t.Fatalf("ReopenSucceededReducerWorkItems() error = %v, want nil", err)
	}
	if transitioned != 1 {
		t.Fatalf("transitioned = %d, want 1 (the quiet item stays succeeded)", transitioned)
	}
	if len(db.queries) != 1 {
		t.Fatalf("list query count = %d, want 1", len(db.queries))
	}
	query := db.queries[0].query
	if query != listKubernetesTopologyReopenCandidatesQuery {
		t.Fatalf("topology reopen did not run the epoch-gated listing:\n%s", query)
	}
	for _, want := range []string{"input_changed", "container_identity_reopen_epochs", "domain = $1"} {
		if !strings.Contains(query, want) {
			t.Fatalf("kubernetes topology listing lacks %q:\n%s", want, query)
		}
	}
	for _, other := range []string{"oci_registry.image_manifest", "content_entity", "aws_image_reference"} {
		if strings.Contains(query, other) {
			t.Fatalf("kubernetes topology listing gates on identity-epoch arm %q:\n%s", other, query)
		}
	}
	if !strings.Contains(query, "epoch.logic_version IS DISTINCT FROM "+
		strconv.Itoa(reducercontract.KubernetesTopologyMaterializationLogicVersion)) {
		t.Fatalf("listing does not bind the topology logic version:\n%s", query)
	}
	for _, exec := range db.execs {
		if len(exec.args) < 2 {
			continue
		}
		if ids, ok := exec.args[1].(array.StringArray); ok && !reflect.DeepEqual([]string(ids), []string{"topo-changed"}) {
			t.Fatalf("reopened ids = %v, want [topo-changed]", ids)
		}
	}
}

// TestKubernetesTopologyEpochProbeQueryShape pins the bridge-target epoch:
// exactly the producer domains whose output the bridges join against, read
// from the ACTIVE generation, plus active git scopes for Repository nodes. The
// token carries (domain, scope, generation) and never updated_at, and
// max_observed is a constant NULL, so timestamp churn cannot move the epoch.
// Only workload_materialization adds its claim stamp, TimeZone-free, so a
// same-generation replay re-opens topology. This is a shape guard; the
// semantics are proven on live PostgreSQL by
// TestKubernetesTopologyReopenEpochSemanticsAndPlanLive.
func TestKubernetesTopologyEpochProbeQueryShape(t *testing.T) {
	t.Parallel()

	query := probeKubernetesTopologyReopenEpochQuery
	// 5 (#13622) reopens recorded items once so partial-snapshot clusters prune
	// excluded ApplicationSets and deleted GitOps applications; the probe below
	// already covers repository (git scopes), kubernetes_topology_materialization,
	// and workload_materialization.
	if reducercontract.KubernetesTopologyMaterializationLogicVersion != 5 {
		t.Fatalf("KubernetesTopologyMaterializationLogicVersion = %d, want 5", reducercontract.KubernetesTopologyMaterializationLogicVersion)
	}
	for _, want := range []string{
		"'aws_resource_materialization'", "'ec2_instance_node_materialization'",
		"'dns_record_materialization'", "'workload_materialization'",
		"w.domain = 'kubernetes_topology_materialization'",
		"'kubernetes_topology_materialization:'",
		"FROM container_identity_reopen_epochs AS e",
		"WHERE e.work_item_id = w.work_item_id",
		"w.stage = 'reducer'", "w.status = 'succeeded'",
		"w.scope_id = s.scope_id", "w.generation_id = s.active_generation_id",
		"s.status = 'active'", "g.status = 'active'",
		"s.source_system = 'git'", "s.active_generation_id IS NOT NULL",
		"'repository:'", "NULL::timestamptz AS max_observed",
		"string_agg(token, '|' ORDER BY token)", "sha256(",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("topology epoch probe lacks %q:\n%s", want, query)
		}
	}
	// kubernetes_topology_materialization must NOT sit inside the
	// status='succeeded'-only IN (...) list, or a same-generation reopen
	// drops its own token while running and causes a reopen loop.
	if strings.Contains(query, "'workload_materialization', 'kubernetes_topology_materialization'") {
		t.Fatalf("kubernetes_topology_materialization must not be filtered solely on w.status = 'succeeded':\n%s", query)
	}
	if strings.Contains(query, "updated_at") || strings.Contains(query, "max(") || strings.Contains(query, "attempt_count") {
		t.Fatalf("topology epoch probe reads a churning or reset column:\n%s", query)
	}
	runMarker := "WHEN w.domain = 'workload_materialization'\n" +
		"                   THEN ':' || COALESCE((extract(epoch FROM w.last_attempt_at) * 1000000)::bigint::text, '')"
	if !strings.Contains(query, runMarker) || strings.Count(query, "last_attempt_at") != 1 {
		t.Fatalf("topology epoch probe must mark only workload_materialization runs by claim stamp:\n%s", query)
	}
	if !strings.Contains(kubernetesTopologyCurrentEpochCTE, query) ||
		!strings.Contains(listKubernetesTopologyReopenCandidatesQuery, query) {
		t.Fatal("topology listing does not embed the probe verbatim")
	}
	if !strings.Contains(recordKubernetesTopologyReopenEpochQuery, "AND domain = 'kubernetes_topology_materialization'") {
		t.Fatalf("record query does not fence on the topology domain:\n%s", recordKubernetesTopologyReopenEpochQuery)
	}
}

// TestProbeKubernetesTopologyReopenEpochMapsRow proves the probe maps the
// (count, NULL max, fingerprint) row to an epoch with a nil max observed time.
func TestProbeKubernetesTopologyReopenEpochMapsRow(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{int64(4), sql.NullTime{}, "fp-topology"}}}}}
	got, err := NewFactStore(db).ProbeKubernetesTopologyReopenEpoch(context.Background())
	if err != nil {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() error = %v", err)
	}
	if got.EpochCount != 4 || got.EpochFingerprint != "fp-topology" || got.EpochMaxObservedAt != nil {
		t.Fatalf("epoch = %+v, want count=4 fp=fp-topology nil max", got)
	}
	if len(db.queries) != 1 || db.queries[0].query != probeKubernetesTopologyReopenEpochQuery {
		t.Fatalf("queries = %+v, want exactly the topology probe", db.queries)
	}
}

// TestRecordKubernetesTopologyReopenEpochRejectsLostClaim proves a zero-row
// upsert surfaces as a claim rejection and binds the topology logic version.
func TestRecordKubernetesTopologyReopenEpochRejectsLostClaim(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{execResults: []sql.Result{rowsAffectedResult{rowsAffected: 0}}}
	store := IngestionStore{database: db}
	err := store.RecordKubernetesTopologyReopenEpoch(context.Background(), "work-1",
		time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC),
		reducercontract.KubernetesTopologyReopenEpoch{EpochCount: 3, EpochFingerprint: "f"})
	if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("error = %v, want ErrExecutionClaimRejected", err)
	}
	if len(db.execs) != 1 || db.execs[0].query != recordKubernetesTopologyReopenEpochQuery {
		t.Fatalf("execs = %+v, want one record upsert", db.execs)
	}
	if got := db.execs[0].args[5]; got != reducercontract.KubernetesTopologyMaterializationLogicVersion {
		t.Fatalf("logic version arg = %v, want %d", got, reducercontract.KubernetesTopologyMaterializationLogicVersion)
	}
}
