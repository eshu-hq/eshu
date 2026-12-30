// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait_test

import (
	"context"
	"database/sql"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"

	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func auditWakeCensus(files map[string]*ast.File, registry map[string]wakeCensusEntry) []string {
	var violations []string
	seen := map[string]bool{}
	for _, site := range collectWakeCensusSites(files) {
		seen[site.key] = true
		entry, ok := registry[site.key]
		switch {
		case !ok:
			violations = append(violations, site.key+": unregistered "+site.callee+" wake site (db "+site.dbArg+
				"): register it with a post-commit re-wake or a written reason (#11228/#11250)")
		case entry.class == wakeCensusForwarder:
			if !wakeCensusParams(site.function)[site.dbArg] || !waitingWakeHelpers[site.function.Name.Name] {
				violations = append(violations, site.key+": registered forwarder but "+site.dbArg+" is not its own database parameter of a wake helper")
			}
		case entry.class == wakeCensusPostCommitHelper:
			if strings.TrimSpace(entry.reason) == "" {
				violations = append(violations, site.key+": post_commit_helper site without a written reason")
			}
			callers, bad := postCommitHelperCallersSafe(files, site.function.Name.Name)
			if callers == 0 {
				violations = append(violations, site.key+": post_commit_helper has no callers in package")
			}
			for _, caller := range bad {
				violations = append(violations, site.key+": post_commit_helper called before Commit by "+caller)
			}
		case entry.class == wakeCensusCallerOwnedTx:
			if strings.TrimSpace(entry.reason) == "" {
				violations = append(violations, site.key+": caller_owned_tx site without a written reason")
			}
		case site.inTx && entry.class != wakeCensusInTxRewoken:
			violations = append(violations, site.key+": "+site.callee+" wakes on open transaction "+site.dbArg+
				" but is registered "+string(entry.class)+": it needs a post-commit re-wake (#11228/#11250)")
		case entry.class == wakeCensusInTxRewoken && !site.inTx:
			violations = append(violations, site.key+": registered in_tx_rewoken but "+site.dbArg+
				" is not an open transaction: reclassify the site")
		case entry.class == wakeCensusInTxRewoken && !callsAfterCommit(site.function, entry.rewake):
			violations = append(violations, site.key+": in-tx wake without a call to "+entry.rewake+" after Commit")
		case entry.class == wakeCensusPostCommit && !wakeFollowsAnyCommit(site):
			violations = append(violations, site.key+": registered post_commit but the function opens a transaction "+
				"and does not commit it before this wake, or commits after it")
		case entry.class != wakeCensusInTxRewoken && strings.TrimSpace(entry.reason) == "":
			violations = append(violations, site.key+": "+string(entry.class)+" site without a written reason")
		}
	}
	for key := range registry {
		if !seen[key] {
			violations = append(violations, key+": stale census entry, no wake site found")
		}
	}
	sort.Strings(violations)
	return violations
}

func callsAfterCommit(fn *ast.FuncDecl, target string) bool {
	var commitPos token.Pos
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if pos, ok := isCommitRef(n); ok {
			if commitPos == token.NoPos {
				commitPos = pos
			}
			return true
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if wakeCensusCallee(call) == target && commitPos != token.NoPos && call.Pos() > commitPos {
			found = true
		}
		return true
	})
	return found
}

const fallbackResolvedMetric = "eshu_dp_reducer_waiting_fallback_resolved_total"

type graphProjectionBoolRows struct {
	data []bool
	idx  int
}

func insertReducerFairnessWorkItem(t *testing.T, ctx context.Context, db *sql.DB, item reducerFairnessWorkItem) {
	t.Helper()
	sourceSystem := strings.TrimSpace(item.sourceSystem)
	if sourceSystem == "" {
		sourceSystem = "aws"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1::text, $2, $3, 'reducer', $4, $5, $6, 'pending', 0,
    jsonb_build_object('entity_key', $1::text, 'reason', 'fairness', 'fact_id', $1::text, 'source_system', $7::text),
    $8, $8)`,
		item.workItemID, item.scopeID, item.generationID, item.domain,
		item.conflictDomain, item.conflictKey, sourceSystem, item.updatedAt); err != nil {
		t.Fatalf("insert fairness work item %q: %v", item.workItemID, err)
	}
}

func keyBoundedCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "eshu_dp_reducer_waiting_key_bounded_total" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("key bounded metric data is %T, want Sum[int64]", metric.Data)
			}
			for _, point := range sum.DataPoints {
				reason, _ := point.Attributes.Value("reason")
				out[reason.AsString()] += point.Value
			}
		}
	}
	return out
}

func listReducerConflictBlockages(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
) ([]queue.Blockage, error) {
	rows, err := queryer.QueryContext(ctx, reducerConflictBlockageQuery, asOf)
	if err != nil {
		return nil, fmt.Errorf("list reducer conflict blockages: %w", err)
	}
	defer func() { _ = rows.Close() }()

	blockages := []queue.Blockage{}
	for rows.Next() {
		var stage string
		var domain string
		var conflictDomain string
		var conflictKey string
		var holderDomain string
		var blockedCount int64
		var oldestBlockedAgeSeconds float64
		if scanErr := rows.Scan(
			&stage,
			&domain,
			&conflictDomain,
			&conflictKey,
			&holderDomain,
			&blockedCount,
			&oldestBlockedAgeSeconds,
		); scanErr != nil {
			return nil, fmt.Errorf("list reducer conflict blockages: %w", scanErr)
		}
		blockages = append(blockages, queue.Blockage{
			Stage:          stage,
			Domain:         domain,
			ConflictDomain: conflictDomain,
			ConflictKey:    conflictKey,
			HolderDomain:   holderDomain,
			Blocked:        int(blockedCount),
			OldestAge:      scalars.DurationFromSeconds(oldestBlockedAgeSeconds),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list reducer conflict blockages: %w", err)
	}

	return blockages, nil
}

type narrowCapCause struct {
	repos    []string
	blocking []string
}

func newEnqueueInstruments(t *testing.T) (*telemetry.Instruments, sdkmetric.Reader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func openNarrowFenceDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #10877 narrowed fence proofs")
	}
	return openReducerFairnessDBWithSchema(t, ctx, dsn)
}

func openReducerFairnessClaimerDB(t *testing.T, ctx context.Context, targetDSN string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func openReducerFairnessDBWithSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget fairness proof DSN: %v", err)
	}
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database})
		})
	_, database := postgresproof.OpenBootstrapTemplateClone(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute, template)
	target, err := postgresproof.WithDatabase(admin, currentProofDatabase(ctx, t, database))
	if err != nil {
		t.Fatalf("target fairness proof database: %v", err)
	}
	return database, target
}

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

type reducerFairnessWorkItem struct {
	workItemID     string
	scopeID        string
	generationID   string
	domain         string
	conflictDomain string
	conflictKey    string
	sourceSystem   string
	updatedAt      time.Time
}

type sharedIntentResult = fake.Result

type waitingWakeCountRows struct {
	reopened, cleared int64
	done              bool
}

const (
	// wakeCensusForwarder passes its own database or transaction parameter to
	// another wake helper; because the forwarder itself is in
	// waitingWakeHelpers, every caller of it is censused instead.
	wakeCensusForwarder wakeCensusClass = "forwarder"
	// wakeCensusInTxRewoken wakes on an open transaction and re-runs the
	// same wake after the commit through the named re-wake function.
	wakeCensusInTxRewoken wakeCensusClass = "in_tx_rewoken"
	// wakeCensusPostCommit wakes on the pool after the provider's own
	// statement committed (autocommit) or inside a post-commit re-wake helper,
	// so the provider write is visible to every park re-check that starts
	// after it.
	wakeCensusPostCommit wakeCensusClass = "post_commit"
	// wakeCensusPostCommitHelper opens its own short transaction solely to
	// run a waiting wake (for example to pin SET LOCAL lock_timeout) AFTER its
	// caller's provider transaction already committed. Every caller in the
	// package must invoke it after Commit.
	wakeCensusPostCommitHelper wakeCensusClass = "post_commit_helper"
	// wakeCensusCallerOwnedTx wakes on a store handle that may be either a
	// pool (autocommit) or a caller-owned transaction (audited by
	// TestWaitingWakeCallerOwnedTxPhaseStoreAudit).
	wakeCensusCallerOwnedTx wakeCensusClass = "caller_owned_tx"
	// wakeCensusParker is a parker waking its own key after its re-check
	// saw the provider: not a provider site.
	wakeCensusParker wakeCensusClass = "parker"
	// wakeCensusAudit is the slow audit, a fallback that reads committed
	// state on the pool.
	wakeCensusAudit wakeCensusClass = "audit"
)

type wakeCensusEntry struct {
	class wakeCensusClass
	// rewake names the post-commit re-wake an in_tx_rewoken site must call
	// after its Commit.
	rewake string
	// reason is the written reason the window cannot occur.
	reason string
}

func wakeCensusParseSources(t *testing.T, dirs ...string) map[string]*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, dir := range dirs {
		paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			file, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			files[filepath.ToSlash(filepath.Clean(path))] = file
		}
	}
	return files
}

func applyQueueTestBootstrap(ctx context.Context, exec db.Executor) error {
	schema, ok := queueTestBootstrapCurrentSchema(ctx, exec)
	skipPublicOnly := ok && schema != "" && schema != "public"
	for _, def := range migrations.BootstrapDefinitions() {
		if skipPublicOnly && def.PublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func collectWakeCensusSites(files map[string]*ast.File) []wakeCensusSite {
	var sites []wakeCensusSite
	for name, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			txNames := wakeCensusTxIdents(fn)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				callee := wakeCensusCallee(call)
				if !waitingWakeHelpers[callee] || len(call.Args) < 2 {
					return true
				}
				dbArg := wakeCensusExprText(call.Args[1])
				sites = append(sites, wakeCensusSite{
					key: name + ":" + fn.Name.Name, callee: callee, dbArg: dbArg,
					inTx: txNames[dbArg], callPos: call.Pos(), function: fn,
				})
				return true
			})
		}
	}
	return sites
}

func currentProofDatabase(ctx context.Context, t *testing.T, db *sql.DB) string {
	t.Helper()
	var database string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	return database
}

func isCommitRef(n ast.Node) (token.Pos, bool) {
	switch v := n.(type) {
	case *ast.CallExpr:
		if wakeCensusCallee(v) == "Commit" {
			return v.Pos(), true
		}
	case *ast.SelectorExpr:
		if v.Sel.Name == "Commit" {
			return v.Pos(), true
		}
	}
	return token.NoPos, false
}

func postCommitHelperCallersSafe(files map[string]*ast.File, helperName string) (int, []string) {
	callers := 0
	var bad []string
	for fileName, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name.Name == helperName {
				continue
			}
			called := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok && wakeCensusCallee(call) == helperName {
					called = true
				}
				return true
			})
			if !called {
				continue
			}
			callers++
			if !callsAfterCommit(fn, helperName) {
				bad = append(bad, fileName+":"+fn.Name.Name)
			}
		}
	}
	sort.Strings(bad)
	return callers, bad
}

var reducerConflictBlockageQuery = `
WITH ` + activeFactWorkItemsCTE + `,
` + statusstore.ReducerConflictBlockageCTEs + `
` + reducerConflictBlockageSelect + `
ORDER BY ` + reducerConflictBlockageOrder + `
LIMIT 10
`

func reducerFairnessProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

var waitingWakeHelpers = map[string]bool{
	"WakeWaitingByKey":                            true,
	"WakeGenerationActiveWaits":                   true,
	"WakeGenerationActiveWaitsBestEffort":         true,
	"WakeTerminalGenerationActiveWaits":           true,
	"WakeTerminalGenerationActiveWaitsBestEffort": true,
	"WakeAckActivationWaits":                      true,
	"WakeProducerTerminalAfterAck":                true,
	"wakeProducerTerminalAfterAckWithPlan":        true,
	"wakeProducerTerminalCrossScope":              true,
	"WakeNarrowedCorpusWaitsForScope":             true,
	"WakeWinnersWatermark":                        true,
	"wakeWinnersWaits":                            true,
	"WakeExactPhaseWaits":                         true,
	"lockAndWake":                                 true,
}

func wakeCensusCallee(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}

type wakeCensusClass string

// wakeCensusParams returns fn's parameter names.
func wakeCensusParams(fn *ast.FuncDecl) map[string]bool {
	names := map[string]bool{}
	for _, field := range fn.Type.Params.List {
		for _, n := range field.Names {
			names[n.Name] = true
		}
	}
	return names
}

func wakeFollowsAnyCommit(site wakeCensusSite) bool {
	begins := false
	var firstCommit, lastCommit token.Pos
	ast.Inspect(site.function.Body, func(n ast.Node) bool {
		if pos, ok := isCommitRef(n); ok {
			if firstCommit == token.NoPos {
				firstCommit = pos
			}
			if pos > lastCommit {
				lastCommit = pos
			}
			return true
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if strings.Contains(wakeCensusCallee(call), "Begin") {
			begins = true
		}
		return true
	})
	if lastCommit > site.callPos {
		return false
	}
	return !begins || (firstCommit != token.NoPos && firstCommit < site.callPos)
}

const (
	activeFactWorkItemsScopeStateCTE  = pgshared.ActiveFactWorkItemsScopeStateCTE
	activeFactWorkItemsScopeJoinWhere = pgshared.ActiveFactWorkItemsScopeJoinWhere
	activeFactWorkItemsFromWhere      = pgshared.ActiveFactWorkItemsFromWhere
	activeFactWorkItemsCTE            = pgshared.ActiveFactWorkItemsCTE
	activeFactWorkItemsPerRowCTE      = pgshared.ActiveFactWorkItemsPerRowCTE
)

func queueTestBootstrapCurrentSchema(ctx context.Context, exec db.Executor) (string, bool) {
	if sqldb, ok := exec.(postgres.SQLDB); ok {
		if sqldb.DB == nil {
			return "", false
		}
		var schema string
		if err := sqldb.DB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if sqldb, ok := exec.(pgshared.SQLDB); ok {
		if sqldb.DB == nil {
			return "", false
		}
		var schema string
		if err := sqldb.DB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		var schema string
		if err := queryer.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(db.Queryer); ok {
		rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
		if err != nil {
			return "", false
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return "", false
		}
		var schema string
		if err := rows.Scan(&schema); err != nil || rows.Err() != nil {
			return "", false
		}
		return schema, true
	}
	return "", false
}

const (
	activeWorkDetailStatuses                       = statusstore.ActiveWorkDetailStatuses
	activeWorkGroupedThreshold                     = statusstore.ActiveWorkGroupedThreshold
	activeWorkLiveFractionEstimate                 = statusstore.ActiveWorkLiveFractionEstimate
	activeWorkModeDetail                           = statusstore.ActiveWorkModeDetail
	activeWorkModeGrouped                          = statusstore.ActiveWorkModeGrouped
	activeWorkSectionBacklog                       = statusstore.ActiveWorkSectionBacklog
	activeWorkSectionBlockage                      = statusstore.ActiveWorkSectionBlockage
	activeWorkSectionMode                          = statusstore.ActiveWorkSectionMode
	activeWorkSectionQueue                         = statusstore.ActiveWorkSectionQueue
	activeWorkSectionStage                         = statusstore.ActiveWorkSectionStage
	activeWorkSummaryHistoryCTEs                   = statusstore.ActiveWorkSummaryHistoryCTEs
	activeWorkSummaryModeCTE                       = statusstore.ActiveWorkSummaryModeCTE
	activeWorkSummaryModeSection                   = statusstore.ActiveWorkSummaryModeSection
	activeWorkSummaryQueueSelect                   = statusstore.ActiveWorkSummaryQueueSelect
	activeWorkSummaryScopeStateCTEs                = statusstore.ActiveWorkSummaryScopeStateCTEs
	activeWorkSummaryStageCountsSelect             = statusstore.ActiveWorkSummaryStageCountsSelect
	activeWorkSummaryWorkInput                     = statusstore.ActiveWorkSummaryWorkInput
	awsCloudScanStatusQuery                        = statusstore.AWSCloudScanStatusQuery
	awsWarningPerRowLimit                          = statusstore.AWSWarningPerRowLimit
	changedSinceClassificationCTEs                 = statusstore.ChangedSinceClassificationCTEs
	changedSinceDeltaActiveQuery                   = statusstore.ChangedSinceDeltaActiveQuery
	changedSinceDeltaQuery                         = statusstore.ChangedSinceDeltaQuery
	changedSinceExcludeReducerDerivedKinds         = statusstore.ChangedSinceExcludeReducerDerivedKinds
	changedSincePayloadDigestInput                 = statusstore.ChangedSincePayloadDigestInput
	collectorFactEvidenceQuery                     = statusstore.CollectorFactEvidenceQuery
	collectorGenerationDeadLetterStatusQuery       = statusstore.CollectorGenerationDeadLetterStatusQuery
	domainBacklogCTEs                              = statusstore.DomainBacklogCTEs
	domainBacklogOrder                             = statusstore.DomainBacklogOrder
	domainBacklogSelect                            = statusstore.DomainBacklogSelect
	generationTransitionsQuery                     = statusstore.GenerationTransitionsQuery
	latestQueueFailureOrder                        = statusstore.LatestQueueFailureOrder
	latestQueueFailureSelect                       = statusstore.LatestQueueFailureSelect
	producerActivityQuery                          = statusstore.ProducerActivityQuery
	queueSnapshotSelect                            = statusstore.QueueSnapshotSelect
	reducerConflictBlockageLimit                   = statusstore.ReducerConflictBlockageLimit
	reducerConflictBlockageOrder                   = statusstore.ReducerConflictBlockageOrder
	reducerConflictBlockageSelect                  = statusstore.ReducerConflictBlockageSelect
	reducerConflictBlockedCTE                      = statusstore.ReducerConflictBlockedCTE
	reducerConflictInflightLeasesCTE               = statusstore.ReducerConflictInflightLeasesCTE
	registryMetadataTargetStatusQuery              = statusstore.RegistryMetadataTargetStatusQuery
	registryWarningSkippedCountsQuery              = statusstore.RegistryWarningSkippedCountsQuery
	stageCountsOrder                               = statusstore.StageCountsOrder
	stageCountsSelect                              = statusstore.StageCountsSelect
	supplyChainImpactStuckPartialStatusQuery       = statusstore.SupplyChainImpactStuckPartialStatusQuery
	workflowCollectorBackpressureFailureClassQuery = statusstore.WorkflowCollectorBackpressureFailureClassQuery
	workflowCollectorBackpressureQuery             = statusstore.WorkflowCollectorBackpressureQuery
	workflowCollectorTerminalFailuresQuery         = statusstore.WorkflowCollectorTerminalFailuresQuery
	workflowCoordinatorCollectorInstancesQuery     = statusstore.WorkflowCoordinatorCollectorInstancesQuery
)

func wakeCensusExprText(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return wakeCensusExprText(v.X) + "." + v.Sel.Name
	case *ast.StarExpr:
		return "*" + wakeCensusExprText(v.X)
	}
	return ""
}

type wakeCensusSite struct {
	key      string // file:function
	callee   string
	dbArg    string
	inTx     bool
	callPos  token.Pos
	function *ast.FuncDecl
}

func wakeCensusTxIdents(fn *ast.FuncDecl) map[string]bool {
	names := map[string]bool{}
	for _, field := range fn.Type.Params.List {
		if t := wakeCensusExprText(field.Type); strings.Contains(t, "Transaction") || strings.HasSuffix(t, "sql.Tx") {
			for _, n := range field.Names {
				names[n.Name] = true
			}
		}
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Rhs) != 1 {
			return true
		}
		call, ok := assign.Rhs[0].(*ast.CallExpr)
		if !ok || !strings.Contains(wakeCensusCallee(call), "Begin") {
			return true
		}
		if id, ok := assign.Lhs[0].(*ast.Ident); ok {
			names[id.Name] = true
		}
		return true
	})
	return names
}

func (e narrowCapCause) Error() string { return "narrow cap cause" }

func (e narrowCapCause) Retryable() bool { return true }

func (e narrowCapCause) FailureClass() string {
	return "workload_materialization_resolution_not_ready"
}

func (e narrowCapCause) CorpusWaitRepoIDs() []string { return e.repos }

func (e narrowCapCause) CorpusWaitBlockingScopeIDs() []string { return e.blocking }

func (r *waitingWakeCountRows) Next() bool   { ok := !r.done; r.done = true; return ok }
func (r *waitingWakeCountRows) Err() error   { return nil }
func (r *waitingWakeCountRows) Close() error { return nil }
func (r *waitingWakeCountRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.reopened
	*dest[1].(*int64) = r.cleared
	return nil
}

func (r *graphProjectionBoolRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}

func (r *graphProjectionBoolRows) Scan(dest ...any) error {
	if r.idx < 0 || r.idx >= len(r.data) {
		return fmt.Errorf("scan out of range")
	}
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1", len(dest))
	}
	typed, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	*typed = r.data[r.idx]
	return nil
}

func (r *graphProjectionBoolRows) Err() error { return nil }

func (r *graphProjectionBoolRows) Close() error { return nil }

func addOwnGateGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time, status string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
VALUES ($1, $2, 'snapshot', 'x', $3, $3, $4, $3, NULL, '{}'::jsonb)`, genID, scopeID, at, status); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
}

func addOwnGateItem(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID string, domain reducercontract.Domain, at time.Time) {
	t.Helper()
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: id, scopeID: scopeID, generationID: genID, domain: string(domain),
		conflictDomain: "scope", conflictKey: id, sourceSystem: "git", updatedAt: at,
	})
}

const (
	// ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQLForTest exposes the
	// full enrichment-carry statement to package postgres_test live proofs.
	ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQLForTest = winners.ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQL
	claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL       = winners.ClaimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL
	clearWinnersKeyedActiveFactsSQL                            = winners.ClearWinnersKeyedActiveFactsSQL
	clearWinnersKeyedIdentsSQL                                 = winners.ClearWinnersKeyedIdentsSQL
	clearWinnersKeyedNarrowSQL                                 = winners.ClearWinnersKeyedNarrowSQL
	collapseWinnersStagingFactSelectSQL                        = winners.CollapseWinnersStagingFactSelectSQL
	collapseWinnersStagingScopeSelectSQL                       = winners.CollapseWinnersStagingScopeSelectSQL
	countWinnersFirstIdentCopiesSQL                            = winners.CountWinnersFirstIdentCopiesSQL
	countWinnersKeyedIdentsSQL                                 = winners.CountWinnersKeyedIdentsSQL
	countWinnersKeyedRemainingSQL                              = winners.CountWinnersKeyedRemainingSQL
	countWinnersKeyedScannedCopiesSQL                          = winners.CountWinnersKeyedScannedCopiesSQL
	createWinnersKeyedActiveFactsNarrowSQL                     = winners.CreateWinnersKeyedActiveFactsNarrowSQL
	createWinnersKeyedBatchIdentsSQL                           = winners.CreateWinnersKeyedBatchIdentsSQL
	createWinnersKeyedChunkIdentsSQL                           = winners.CreateWinnersKeyedChunkIdentsSQL
	createWinnersKeyedConsumedSQL                              = winners.CreateWinnersKeyedConsumedSQL
	createWinnersKeyedIdentsSQL                                = winners.CreateWinnersKeyedIdentsSQL
	createWinnersKeyedNarrowSQL                                = winners.CreateWinnersKeyedNarrowSQL
	createWinnersKeyedTop1NarrowSQL                            = winners.CreateWinnersKeyedTop1NarrowSQL
	deleteWinnersKeyedDeferredScopeRowsSQL                     = winners.DeleteWinnersKeyedDeferredScopeRowsSQL
	dropWinnersFullChunkTempSQL                                = winners.DropWinnersFullChunkTempSQL
	indexWinnersKeyedConsumedSeqSQL                            = winners.IndexWinnersKeyedConsumedSeqSQL
	indexWinnersKeyedTop1ActiveSQL                             = winners.IndexWinnersKeyedTop1ActiveSQL
	indexWinnersKeyedTop1OpSQL                                 = winners.IndexWinnersKeyedTop1OpSQL
	insertWinnersKeyedIdentsPrefix                             = winners.InsertWinnersKeyedIdentsPrefix
	insertWinnersKeyedScopePairIdentsShardSQL                  = winners.InsertWinnersKeyedScopePairIdentsShardSQL
	pinWinnersFullReadCommittedSQL                             = winners.PinWinnersFullReadCommittedSQL
	publishImpactPublicationQuery                              = winners.PublishImpactPublicationQuery
	readWinnersStagingWorkMemSQL                               = winners.ReadWinnersStagingWorkMemSQL
	selectSupplyChainImpactWinnersContractSQL                  = winners.SelectSupplyChainImpactWinnersContractSQL
	selectSupplyChainImpactWinnersFullSweepStateSQL            = winners.SelectSupplyChainImpactWinnersFullSweepStateSQL
	selectWinnersFullChunkPageSQL                              = winners.SelectWinnersFullChunkPageSQL
	selectWinnersKeyedScopePairsSQL                            = winners.SelectWinnersKeyedScopePairsSQL
	selectWinnersKeyedTickClockSQL                             = winners.SelectWinnersKeyedTickClockSQL
	selectWinnersStagingCollapseBoundSQL                       = winners.SelectWinnersStagingCollapseBoundSQL
	selectWinnersStagingResidualSQL                            = winners.SelectWinnersStagingResidualSQL
	selectWinnersStagingShardFactBoundSQL                      = winners.SelectWinnersStagingShardFactBoundSQL
	selectWinnersWatermarkSQL                                  = winners.SelectWinnersWatermarkSQL
	stampSupplyChainImpactWinnersContractSQL                   = winners.StampSupplyChainImpactWinnersContractSQL
	stampWinnersFullWatermarkSQL                               = winners.StampWinnersFullWatermarkSQL
	stampWinnersShardWatermarkSQL                              = winners.StampWinnersShardWatermarkSQL
	supplyChainImpactPolicyPinsQuery                           = winners.SupplyChainImpactPolicyPinsQuery
	supplyChainImpactWinnerActiveFactsInnerSQL                 = winners.SupplyChainImpactWinnerActiveFactsInnerSQL
	supplyChainImpactWinnerActiveFactsSQL                      = winners.SupplyChainImpactWinnerActiveFactsSQL
	tryClaimSupplyChainImpactWinnersResweepSQL                 = winners.TryClaimSupplyChainImpactWinnersResweepSQL
	winnersKeyedActiveFactsTable                               = winners.WinnersKeyedActiveFactsTable
	winnersKeyedBatchIdentsTable                               = winners.WinnersKeyedBatchIdentsTable
	winnersKeyedIdentsTable                                    = winners.WinnersKeyedIdentsTable
	winnersKeyedNarrowTable                                    = winners.WinnersKeyedNarrowTable
	winnersKeyedScopePairIdentsSelectSQL                       = winners.WinnersKeyedScopePairIdentsSelectSQL
	winnersKeyedTop1NarrowTable                                = winners.WinnersKeyedTop1NarrowTable
	winnersStagingTable                                        = winners.WinnersStagingTable
	winnersSupportsTable                                       = winners.WinnersSupportsTable
)

func assertBackwardEvidenceParked(t *testing.T, ctx context.Context, db *sql.DB, id string) {
	t.Helper()
	state := readWaitingRow(t, ctx, db, id)
	if state.status != "retrying" || state.waitRows != 1 {
		t.Fatalf("waiter status=%s waitRows=%d, want retrying with its wait row", state.status, state.waitRows)
	}
	if !state.visibleAt.Valid || state.visibleAt.Time.Before(time.Now().Add(5*time.Minute)) {
		t.Fatalf("waiter visible_at = %v, want the 10-minute backstop (not woken)", state.visibleAt)
	}
}

func awaitBlockedBackends(t *testing.T, ctx context.Context, database *sql.DB, want int, parked <-chan error) bool {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if parked != nil {
			select {
			case err := <-parked:
				if err != nil {
					t.Fatalf("park wait: %v", err)
				}
				return true
			default:
			}
		}
		var blocked int
		if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database()
  AND pid <> pg_backend_pid()
  AND wait_event_type = 'Lock'`).Scan(&blocked); err != nil {
			t.Fatalf("read blocked backends: %v", err)
		}
		if blocked >= want {
			return false
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("fewer than %d backends blocked on a lock within 30s", want)
	return false
}

func newOwnGateQueue(db *sql.DB, clock *time.Time, domains ...reducercontract.Domain) reducerqueue.ReducerQueue {
	return func() reducerqueue.ReducerQueue {
		queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "own-gate-7597", 5*time.Minute)
		queue.RetryDelay = 30 * time.Second
		queue.MaxRetryDelay = time.Hour
		queue.JitterFraction = 0.1
		queue.MaxAttempts = 3
		queue.ClaimDomains = domains
		queue.Now = func() time.Time { return *clock }
		return queue
	}()
}

func seedOwnGateScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, at, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	addOwnGateGeneration(t, ctx, db, scopeID, genID, at, "active")
}

type contentionErrors struct {
	mu        sync.Mutex
	errs      []string
	deadlocks int
}

func databaseDeadlocks(t *testing.T, ctx context.Context, base *sql.DB) int64 {
	t.Helper()
	time.Sleep(1500 * time.Millisecond)
	if _, err := base.ExecContext(ctx, `SELECT pg_stat_clear_snapshot()`); err != nil {
		t.Fatalf("clear stats snapshot: %v", err)
	}
	var deadlocks int64
	if err := base.QueryRowContext(ctx, `
SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`).Scan(&deadlocks); err != nil {
		t.Fatalf("read deadlock counter: %v", err)
	}
	return deadlocks
}

func (c *contentionErrors) add(actor string, err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if strings.Contains(err.Error(), "40P01") || strings.Contains(err.Error(), "deadlock detected") {
		c.deadlocks++
	}
	c.errs = append(c.errs, actor+": "+err.Error())
}
