// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// countingExecQueryer records every statement the source-state recorder runs.
type countingExecQueryer struct {
	mu      sync.Mutex
	execs   []string
	queries []string
}

func (c *countingExecQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queries = append(c.queries, query)
	return emptyRows{}, nil
}

type emptyRows struct{}

func (emptyRows) Next() bool        { return false }
func (emptyRows) Scan(...any) error { return nil }
func (emptyRows) Err() error        { return nil }
func (emptyRows) Close() error      { return nil }

func (c *countingExecQueryer) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.execs = append(c.execs, query)
	return oneRow{}, nil
}

type oneRow struct{}

func (oneRow) LastInsertId() (int64, error) { return 0, nil }
func (oneRow) RowsAffected() (int64, error) { return 1, nil }

// TestSourceStateRecorderIsWiredOnlyForVulnerabilityIntelligence proves the
// #9420 wiring: the host owns vulnerability_source_states only for the
// vulnerability_intelligence kind, through the vulnerability store, and every
// other host gets no recorder at all.
func TestSourceStateRecorderIsWiredOnlyForVulnerabilityIntelligence(t *testing.T) {
	t.Parallel()

	if got, err := sourceStateRecorder(scope.CollectorKind("scorecard"), &countingExecQueryer{}, "scorecard-local", time.Second, nil, nil); err != nil || got != nil {
		t.Fatalf("sourceStateRecorder(scorecard) = (%v, %v), want (nil, nil)", got, err)
	}

	database := &countingExecQueryer{}
	recorder, err := sourceStateRecorder(scope.CollectorVulnerabilityIntelligence, database, "vuln-intel-cx", time.Second, nil, nil)
	if err != nil || recorder == nil {
		t.Fatalf("sourceStateRecorder(vulnerability_intelligence) = (%v, %v), want a recorder", recorder, err)
	}
	outcome := extensionhost.ClaimOutcome{
		Item: workflow.WorkItem{
			WorkItemID: "work-1", GenerationID: "generation-1", CollectorKind: scope.CollectorVulnerabilityIntelligence,
			CollectorInstanceID: "vuln-intel-cx", ScopeID: "vuln-intel://cisa/kev", AttemptCount: 1,
		},
		State:       sdkcollector.ResultComplete,
		AttemptedAt: time.Now(),
		ObservedAt:  time.Now(),
	}
	if err := recorder.RecordClaimOutcome(context.Background(), outcome); err != nil {
		t.Fatalf("RecordClaimOutcome() error = %v", err)
	}
	if err := recorder.RecordClaimCommitted(context.Background(), outcome); err != nil {
		t.Fatalf("RecordClaimCommitted() error = %v", err)
	}
	// Performance contract (ruling 1.7): at most two single-row statements
	// per claim, the same as the retired in-tree path.
	if len(database.execs) != 2 {
		t.Fatalf("statements = %d, want 2 for one completed claim", len(database.execs))
	}
	for _, query := range database.execs {
		if !strings.Contains(query, "INSERT INTO vulnerability_source_states") {
			t.Fatalf("statement is not the source-state upsert:\n%s", query)
		}
	}
}

// TestAWSCarryForwardIsWiredOnlyForAWS proves the #12471 wiring: the host
// builds the carry-forward decision only for the aws collector kind, and
// every other host keeps the exact pre-carry claim path.
func TestAWSCarryForwardIsWiredOnlyForAWS(t *testing.T) {
	t.Parallel()

	for _, kind := range []scope.CollectorKind{scope.CollectorVulnerabilityIntelligence, scope.CollectorKind("scorecard")} {
		if got, err := awsCarryForward(kind, noEnv, &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil); err != nil || got != nil {
			t.Fatalf("awsCarryForward(%s) = (%v, %v), want (nil, nil)", kind, got, err)
		}
	}
	carrier, err := awsCarryForward(scope.CollectorAWS, noEnv, &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil)
	if err != nil || carrier == nil {
		t.Fatalf("awsCarryForward(aws) = (%v, %v), want a carrier", carrier, err)
	}
	if _, err := awsCarryForward(scope.CollectorAWS, noEnv, &countingExecQueryer{}, " ", nil, nil, nil); err == nil {
		t.Fatal("awsCarryForward(aws, blank component id) error = nil, want a startup refusal")
	}
}

// TestScannerImageHostSeamsWiredOnlyForScannerWorker proves #13319 wiring:
// split claim-plane derived image target lookup and scan-result receipt
// recording are wired only for scanner_worker, fail closed on malformed
// registry_domains, ignore non-image scopes with zero DB queries, and invoke
// authorize_scanner_attempt_v2 / record_scanner_scan_result_v1 on image scopes.
func TestScannerImageHostSeamsWiredOnlyForScannerWorker(t *testing.T) {
	t.Parallel()

	for _, kind := range []scope.CollectorKind{scope.CollectorVulnerabilityIntelligence, scope.CollectorAWS, scope.CollectorKind("scorecard")} {
		resolver, recorder, err := scannerImageHostSeams(kind, &countingExecQueryer{}, nil, nil)
		if err != nil || resolver != nil || recorder != nil {
			t.Fatalf("scannerImageHostSeams(%s) = (%v, %v, %v), want (nil, nil, nil)", kind, resolver, recorder, err)
		}
	}

	if _, _, err := scannerImageHostSeams(scope.CollectorScannerWorker, &countingExecQueryer{}, map[string]any{
		"registry_domains": "not-an-array",
	}, nil); err == nil {
		t.Fatal("scannerImageHostSeams(malformed registry_domains) succeeded, want error")
	}

	database := &countingExecQueryer{}
	extCfg := map[string]any{
		"registry_domains": []any{map[string]any{"authorization_domain": "prod-acr", "registry": "registry.example.invalid"}},
	}
	resolver, recorder, err := scannerImageHostSeams(scope.CollectorScannerWorker, database, extCfg, nil)
	if err != nil || resolver == nil || recorder == nil {
		t.Fatalf("scannerImageHostSeams(scanner_worker) = (%v, %v, %v), want both seams", resolver, recorder, err)
	}

	goItem := workflow.WorkItem{
		WorkItemID: "wi-go-1", ScopeID: "go-reachability://repository:r_1", GenerationID: "gen-1",
		CollectorKind: scope.CollectorScannerWorker, CollectorInstanceID: "scanner-1",
		CurrentClaimID: "claim-1", CurrentFencingToken: 1, CurrentOwnerID: "owner-1",
	}
	if target, err := resolver(context.Background(), goItem); err != nil || target != nil || len(database.queries) != 0 {
		t.Fatalf("non-image lookup = (%v, %v, queries=%d), want (nil, nil, 0)", target, err, len(database.queries))
	}

	imgItem := goItem
	imgItem.WorkItemID = "wi-img-1"
	imgItem.ScopeID = "image://derived/deadbeef"
	_, _ = resolver(context.Background(), imgItem)
	_ = recorder.RecordClaimCommitted(context.Background(), extensionhost.ClaimOutcome{
		Item: imgItem, State: sdkcollector.ResultComplete,
	})
	if len(database.queries) != 2 {
		t.Fatalf("queries = %d, want 2 (lookup + receipt)", len(database.queries))
	}
	if !strings.Contains(database.queries[0], "authorize_scanner_attempt_v2") {
		t.Fatalf("query[0] = %q, want authorize_scanner_attempt_v2", database.queries[0])
	}
	if !strings.Contains(database.queries[1], "record_scanner_scan_result_v1") {
		t.Fatalf("query[1] = %q, want record_scanner_scan_result_v1", database.queries[1])
	}
}
