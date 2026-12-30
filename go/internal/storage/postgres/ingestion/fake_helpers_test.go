// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type (
	SQLDB                       = pgshared.SQLDB
	SQLTx                       = pgshared.SQLTx
	ProjectorQueue              = projectorqueue.ProjectorQueue
	ReducerQueue                = reducerqueue.ReducerQueue
	rowsAffectedResult          = fakeResultWithRowsAffected
	projectorRowsAffectedResult = fakeResultWithRowsAffected
	guardFactCounts             = pgshared.GuardFactCounts
	successorPrior              = SuccessorPrior
	maintenanceReopenOwedRow    = reopen.MaintenanceReopenOwedRow
)

var (
	NewProjectorQueue                                  = projectorqueue.NewProjectorQueue
	NewReducerQueue                                    = reducerqueue.NewReducerQueue
	upsertIngestionScope                               = UpsertIngestionScope
	upsertScopeGeneration                              = UpsertScopeGeneration
	targetedProductionQueries                          = TargetedProductionQueries
	newSuccessorObserver                               = NewSuccessorObserver
	validateClaimMutationTenantBoundary                = pgshared.ValidateClaimMutationTenantBoundary
	sortedPartitions                                   = testfixtures.SortedPartitions
	publishPublicAdvisoryWithRetry                     = advisory.PublishPublicAdvisoryWithRetry
	planMaintenanceReopenWave                          = reopen.PlanMaintenanceReopenWave
	oldestOwedAge                                      = reopen.OldestOwedAge
	listProducerOwedConfigKinds                        = activation.ListProducerOwedConfigKinds
	producerEvidenceFactKindsFromFilter                = activation.ProducerEvidenceFactKindsFromFilter
	producerKeyedFactKindList                          = activation.ProducerKeyedFactKindList
	producerKeyedFactKinds                             = activation.ProducerKeyedFactKinds
	producerOwedOCIKeysQuery                           = activation.ProducerOwedOCIKeysQuery
	producerOCILinkageConjunct                         = activation.ProducerOCILinkageConjunct
	producerOwedDriftARNsQuery                         = activation.ProducerOwedDriftARNsQuery
	producerDriftLinkageConjunct                       = activation.ProducerDriftLinkageConjunct
	listProducerDependentOCIItemsQuery                 = activation.ListProducerDependentOCIItemsQuery
	listProducerDependentDriftItemsQuery               = activation.ListProducerDependentDriftItemsQuery
	producerTombstoneEvidenceArmSQL                    = activation.ProducerTombstoneEvidenceArmSQL
	producerEvidenceCoreSQL                            = activation.ProducerEvidenceCoreSQL
	producerQuoteKindListSQL                           = activation.ProducerQuoteKindListSQL
	producerEvidenceExistsQuery                        = activation.ProducerEvidenceExistsQuery
	producerEvidenceExistsUnprefilteredQuery           = activation.ProducerEvidenceExistsUnprefilteredQuery
	producerParseRefProbeSQL                           = activation.ProducerParseRefProbeSQL
	producerOwedConfigKindsQuery                       = activation.ProducerOwedConfigKindsQuery
	producerConfigLinkageConjunct                      = activation.ProducerConfigLinkageConjunct
	listProducerDependentDriftItemsByConfigQuery       = activation.ListProducerDependentDriftItemsByConfigQuery
	producerEvidenceFactKindPattern                    = regexp.MustCompile(`fact_kind\s+IN\s*\(([^)]*)\)|fact_kind\s*=\s*'([^']*)'`)
	identityFactFilterSQL                              = activefacts.IdentityFactFilterSQL
	kubernetesCorrelationOCIFactFilterSQL              = activefacts.KubernetesCorrelationOCIFactFilterSQL
	listActiveKubernetesCorrelationOCISourceFactsQuery = activefacts.ListActiveKubernetesCorrelationOCISourceFactsQuery
	probeKubernetesCorrelationOCIEpochQuery            = activefacts.ProbeKubernetesCorrelationOCIEpochQuery
	probeKubernetesTopologyReopenEpochQuery            = pgshared.ProbeKubernetesTopologyReopenEpochQuery
	kubernetesTopologyCurrentEpochCTE                  = reopen.KubernetesTopologyCurrentEpochCTE
	recordContainerIdentityReopenEpochQuery            = reopen.RecordContainerIdentityReopenEpochQuery
	recordKubernetesCorrelationReopenEpochQuery        = reopen.RecordKubernetesCorrelationReopenEpochQuery
	recordKubernetesTopologyReopenEpochQuery           = reopen.RecordKubernetesTopologyReopenEpochQuery
	lookupGraphProjectionPhaseStateSQL                 = phase.LookupGraphProjectionPhaseStateSQL
	successorGuardCountQuery                           = pgshared.SuccessorGuardCountQuery
	deltaUnionTargetQuery                              = deltachain.TargetQuery
	deltaUnionBaseQuery                                = deltachain.BaseQuery
	deltaUnionBasePrunedQuery                          = deltachain.BasePrunedQuery
)

const (
	scopeGateAdmitted             = ScopeGateAdmitted
	scopeGateReadmitted           = ScopeGateReadmitted
	scopeGateRefusedRetiring      = ScopeGateRefusedRetiring
	evidenceInsertColumns         = pgshared.EvidenceInsertColumns
	insertEvidenceFactBatchPrefix = pgshared.InsertEvidenceFactBatchPrefix
)

var (
	listContainerIdentityReopenCandidatesQuery     = reopen.ListContainerIdentityReopenCandidatesQuery
	listKubernetesCorrelationReopenCandidatesQuery = reopen.ListKubernetesCorrelationReopenCandidatesQuery
	listKubernetesTopologyReopenCandidatesQuery    = reopen.ListKubernetesTopologyReopenCandidatesQuery
	listMaintenanceReopenOwedQuery                 = reopen.ListMaintenanceReopenOwedQuery
	listMaintenanceReopenInFlightQuery             = reopen.ListMaintenanceReopenInFlightQuery
	insertMaintenanceReopenOwedQuery               = reopen.InsertMaintenanceReopenOwedQuery
	deleteMaintenanceReopenOwedQuery               = reopen.DeleteMaintenanceReopenOwedQuery
)

const columnsPerFactRow = pgshared.ColumnsPerFactRow

type fakeQueryCall struct {
	query       string
	args        []any
	execMode    pgx.QueryExecMode
	hasExecMode bool
}

func newFakeQueryCall(query string, args []any) fakeQueryCall {
	call := fakeQueryCall{query: query, args: args}
	if len(args) > 0 {
		if mode, ok := args[0].(pgx.QueryExecMode); ok {
			call.execMode = mode
			call.hasExecMode = true
			call.args = args[1:]
		}
	}
	return call
}

type fakeExecCall struct {
	query string
	args  []any
}

type fakeExecQueryer struct {
	mu                      sync.Mutex
	execs                   []fakeExecCall
	execErrors              []error
	execResults             []sql.Result
	queries                 []fakeQueryCall
	callOrder               []string
	recordCallOrder         bool
	queryResponses          []queueFakeRows
	deferredFactsByScope    map[string][][]any
	stagedActiveGenerations [][]any
	heldWorkItemRows        [][]any
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "exec:"+query)
	}
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if len(f.execErrors) > 0 {
		err := f.execErrors[0]
		f.execErrors = f.execErrors[1:]
		return nil, err
	}
	if len(f.execResults) > 0 {
		result := f.execResults[0]
		f.execResults = f.execResults[1:]
		return result, nil
	}
	return fakeResult{}, nil
}

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "query:"+query)
	}
	call := newFakeQueryCall(query, args)
	f.queries = append(f.queries, call)
	args = call.args

	if f.deferredFactsByScope != nil && query == backfill.ListDeferredScopedRelationshipFactRecordsQuery {
		scopeID, _ := scopeIDFromDeferredFactArgs(args)
		return &queueFakeRows{rows: f.deferredFactsByScope[scopeID]}, nil
	}
	if query == backfill.LookupDeferredBackfillPartitionMemosQuery ||
		isTerraformRemoteStateReaderScan(query) ||
		query == backfill.LookupArgoCDManifestScopeIndexQuery ||
		query == backfill.ListArgoCDBearingPartitionsQuery {
		return &queueFakeRows{}, nil
	}
	if query == backfill.DeferredRelationshipKeyFallbackProbeSQL ||
		query == backfill.OpenRepositoryRetirementsCountQuery {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}
	if query == reducerqueue.HeldWorkItemsQuery {
		return &queueFakeRows{rows: f.heldWorkItemRows}, nil
	}
	if strings.Contains(query, "JOIN fact_records AS f ON f.fact_id = t.fact_id") {
		return &queueFakeRows{}, nil
	}
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
		return &queueFakeRows{}, nil
	}
	if strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery) {
		rows := f.stagedActiveGenerationRow(args)
		if len(rows) == 0 {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{rows[0][0], "active"}}}, nil
	}
	if strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery) {
		return &queueFakeRows{rows: f.stagedActiveGenerationRow(args)}, nil
	}
	if len(f.queryResponses) == 0 {
		if strings.Contains(query, "SELECT (SELECT count(*) FROM done) AS matched") {
			return &queueFakeRows{rows: [][]any{{int64(1)}}}, nil
		}
		if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
			return &queueFakeRows{rows: fakeAcceptedFactIDRows(args)}, nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	if query == backfill.ActiveRepositoryGenerationsQuery {
		f.stagedActiveGenerations = append(f.stagedActiveGenerations, rows.rows...)
	}
	return &rows, nil
}

func (f *fakeExecQueryer) stagedActiveGenerationRow(args []any) [][]any {
	if len(args) == 0 {
		return nil
	}
	scopeID, ok := args[0].(string)
	if !ok {
		return nil
	}
	for _, row := range f.stagedActiveGenerations {
		if len(row) < 3 {
			continue
		}
		if rowScope, ok := row[1].(string); ok && rowScope == scopeID {
			return [][]any{{row[2]}}
		}
	}
	return nil
}

func scopeIDFromDeferredFactArgs(args []any) (string, bool) {
	if len(args) < 3 {
		return "", false
	}
	scopeID, ok := args[2].(string)
	return scopeID, ok
}

func isTerraformRemoteStateReaderScan(query string) bool {
	return strings.Contains(query, `@> '[{"data_type": "terraform_remote_state"}]'`)
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *int:
			switch value := row[i].(type) {
			case int:
				*target = value
			case int64:
				*target = int(value)
			default:
				return fmt.Errorf("row[%d] type = %T, want int or int64", i, row[i])
			}
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *[]float64:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *array.Float64Array:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *sql.NullString:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullString{}
			case string:
				*target = sql.NullString{String: value, Valid: true}
			case sql.NullString:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want sql.NullString, string, or nil", i, row[i])
			}
		case *sql.NullBool:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullBool{}
			case bool:
				*target = sql.NullBool{Bool: value, Valid: true}
			case sql.NullBool:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want sql.NullBool, bool, or nil", i, row[i])
			}
		case *sql.NullInt64:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullInt64{}
			case int64:
				*target = sql.NullInt64{Int64: value, Valid: true}
			case sql.NullInt64:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want sql.NullInt64, int64, or nil", i, row[i])
			}
		case *sql.NullTime:
			switch value := row[i].(type) {
			case nil:
				*target = sql.NullTime{}
			case time.Time:
				*target = sql.NullTime{Time: value, Valid: true}
			case sql.NullTime:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want sql.NullTime, time.Time, or nil", i, row[i])
			}
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *queueFakeRows) Err() error   { return r.rowErr }
func (r *queueFakeRows) Close() error { return nil }

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

type fakeResultWithRowsAffected struct {
	rowsAffected int64
}

func (r fakeResultWithRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResultWithRowsAffected) RowsAffected() (int64, error) { return r.rowsAffected, nil }

func isDeadlock(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "40P01") || strings.Contains(strings.ToLower(err.Error()), "deadlock detected")
}

type fakeQueryer struct {
	responses []fakeRows
	queries   []string
	args      [][]any
}

type fakeRows = queueFakeRows

func (q *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if len(q.responses) == 0 {
		return nil, fmt.Errorf("fakeQueryer: unexpected query: %s", query)
	}
	rows := q.responses[0]
	q.responses = q.responses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

func wavePartitionItems(n int) []reopen.WorkItemRef {
	items := make([]reopen.WorkItemRef, n)
	for i := 0; i < n; i++ {
		items[i] = reopen.WorkItemRef{
			WorkItemID: fmt.Sprintf("wi-%04d", i),
			Partition: backfill.ScopeGenerationPartition{
				ScopeID:      fmt.Sprintf("git:scope-%04d", i),
				GenerationID: fmt.Sprintf("gen-%04d", i),
			},
		}
	}
	return items
}

func toAnySlice(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func isFakeTxDefaultLatestGenerationQuery(query string) bool {
	if strings.Contains(query, "fact_records AS fact") &&
		strings.Contains(query, "JOIN LATERAL (") &&
		strings.Contains(query, "latest_gen.generation_id") &&
		!strings.Contains(query, "fact_kind = 'repository'") {
		return true
	}
	switch query {
	case backfill.ActiveScopeGenerationPartitionsQuery,
		backfill.ActiveRepositoryGenerationsQuery:
		return true
	default:
		return false
	}
}

type recordedExecCall struct {
	query string
	args  []any
}

type recordingExecQueryer struct {
	beginCalls int
	execs      []recordedExecCall
	queries    []recordedExecCall
	result     sql.Result
	results    []sql.Result
	queryRows  []db.Rows
}

func (r *recordingExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.execs = append(r.execs, recordedExecCall{query: query, args: append([]any(nil), args...)})
	if r.result != nil {
		return r.result, nil
	}
	if len(r.results) > 0 {
		result := r.results[0]
		r.results = r.results[1:]
		return result, nil
	}
	return fakeResult{}, nil
}

func (r *recordingExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	r.queries = append(r.queries, recordedExecCall{query: query, args: append([]any(nil), args...)})
	if len(r.queryRows) > 0 {
		rows := r.queryRows[0]
		r.queryRows = r.queryRows[1:]
		return rows, nil
	}
	return &queueFakeRows{}, nil
}

func (r *recordingExecQueryer) Begin(context.Context) (db.Transaction, error) {
	r.beginCalls++
	return nil, errors.New("unexpected begin in recordingExecQueryer")
}

func newDeltaUnionTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func counterByOutcome(rm metricdata.ResourceMetrics, metricName, outcome string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if val, exists := dp.Attributes.Value("outcome"); exists && val.AsString() == outcome {
					total += dp.Value
				}
			}
		}
	}
	return total
}

var (
	_ = (*scope.IngestionScope)(nil)
	_ = os.Getenv
	_ = slices.Sort[[]string]
	_ = strconv.Itoa
	_ = sync.Mutex{}
	_ = (*testing.T)(nil)
	_ = time.Time{}
)
