// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// securityAlertConfigMarker names the collector-configuration read
// (security_alert_collection_state_postgres.go,
// SecurityAlertCollectorConfigurations); securityAlertTargetStatesMarker
// names the per-target state read behind it (SecurityAlertTargetStates,
// securityAlertTargetStatesQuery); securityAlertQueueMarker names the
// reconciliation-queue read behind a healthy verdict
// (SecurityAlertReconciliationQueueStates,
// securityAlertReconciliationQueueStatesQuery).
const (
	securityAlertConfigMarker       = "SELECT configuration::text\nFROM collector_instances"
	securityAlertTargetStatesMarker = "FROM security_alert_unread_repositories u"
	securityAlertQueueMarker        = "FROM fact_work_items\nWHERE domain = 'security_alert_reconciliation'"
)

// securityAlertSeededRecorder answers the configuration read with one
// repository target, so an unanchored empty answer walks past
// decodeSecurityAlertTargets into the target-state read. Every other
// statement answers as an empty database does, so the state read finds no
// target state and the verdict stops before the reconciliation queue read.
// The registered security-alert probes cannot reach the state read: with no
// configuration row the verdict is collector_not_configured, and their
// repository-anchored shapes resolve no provider slug, so no target covers
// them (securityAlertTargetScopeIDs returns no scope id).
func securityAlertSeededRecorder() *audit.Recorder {
	recorder := &audit.Recorder{}
	recorder.Rows = canned(cannedRead{securityAlertConfigMarker, row(
		`{"targets":[{"scope":"repository","scope_id":"sa-target-1","repository":"acme/a"}]}`,
	)})
	return recorder
}

// securityAlertHealthySeededRecorder answers, beside the same configuration
// row, with one healthy target-state row for sa-target-1 and one
// reconciliation-queue row for it. The target-state row is the
// SecurityAlertTargetStates scan shape (scope, latest status, failure class,
// terminal flag, committed, uncollected, retired, unread total, unread
// reasons, unread repositories, unread repository reasons): committed,
// no terminal failure, not retired, and no unread, so
// classifySecurityAlertTarget ranks it healthy and
// readSecurityAlertCollectionVerdict consults the reconciliation queue.
// The queue row is the SecurityAlertReconciliationQueueStates scan shape
// (scope, outstanding, dead letter) with outstanding work, so the queue
// verdict downgrades the shipped answer. Every other statement answers as
// an empty database does.
func securityAlertHealthySeededRecorder() *audit.Recorder {
	recorder := &audit.Recorder{}
	recorder.Rows = canned(
		cannedRead{securityAlertConfigMarker, row(
			`{"targets":[{"scope":"repository","scope_id":"sa-target-1","repository":"acme/a"}]}`,
		)},
		cannedRead{securityAlertTargetStatesMarker, row(
			"sa-target-1", "", "", false, true, array.StringArray{}, false, 0,
			array.StringArray{}, array.StringArray{}, array.StringArray{},
		)},
		cannedRead{securityAlertQueueMarker, row("sa-target-1", 1, 0)},
	)
	return recorder
}

// securityAlertSeededRoutes is one empty-answer request per security-alert
// reconciliation route, anchored by CVE only: the repository-empty shape is
// the unanchored verdict path, which evaluates every configured target.
var securityAlertSeededRoutes = []struct{ capability, variant, target string }{
	{"supply_chain.security_alert_reconciliations.list", "cve", supplyRoot + "security-alerts/reconciliations?limit=10&cve_id=CVE-1"},
	{"supply_chain.security_alert_reconciliations.aggregate", "count", supplyRoot + "security-alerts/reconciliations/count?cve_id=CVE-1"},
	{"supply_chain.security_alert_reconciliations.aggregate", "inventory", supplyRoot + "security-alerts/reconciliations/inventory?group_by=provider&limit=10&cve_id=CVE-1"},
}

// TestSecurityAlertSeededProbeReachesTheCollectionStateReads pins the seeded
// probes: each route's empty answer runs SecurityAlertTargetStates. The
// declaration test's remaining-undeclared check (UndeclaredFor) is
// subset-based — it only reports used stores outside the declared set —
// so on its own it would pass if a probe stopped before the state read and
// used nothing undeclared; this pin and that test's token-presence loop
// are what keep the subset check from passing vacuously.
func TestSecurityAlertSeededProbeReachesTheCollectionStateReads(t *testing.T) {
	for _, drive := range securityAlertSeededRoutes {
		recorder := securityAlertSeededRecorder()
		serve(context.Background(), wiredSupplyChainHandler(recorder, &audit.GraphRecorder{}, false), drive.target, "")
		var configs, states bool
		for _, statement := range recorder.Statements() {
			switch {
			case strings.Contains(statement.SQL, securityAlertConfigMarker):
				configs = true
			case strings.Contains(statement.SQL, securityAlertTargetStatesMarker):
				states = true
			}
		}
		if !configs {
			t.Errorf("%s (%s): the seeded probe never ran the collector configuration read", drive.capability, drive.variant)
		}
		if !states {
			t.Errorf("%s (%s): the seeded probe never ran the target-state read (SecurityAlertTargetStates)", drive.capability, drive.variant)
		}
	}
}

// TestSecurityAlertCollectionStateStoresAreDeclared is the RED/GREEN pair for
// read_table:security_alert_unread_repositories,
// read_table:security_alert_target_read_states and
// read_table:workflow_work_items on both security-alert reconciliation
// capabilities. securityAlertTargetStatesQuery projects the unread
// repository/reason arrays (UnreadRequested), the read-state totals and
// reasons (UnreadTotal, UnreadReasons), and the latest work item's status,
// failure class and terminal flag; classifySecurityAlertTarget turns each of
// them into the empty answer's coverage verdict, so all three tables answer
// both capabilities and the matrix must name them: the audit fails while a
// declaration omits a token and passes once it names all three.
func TestSecurityAlertCollectionStateStoresAreDeclared(t *testing.T) {
	declared := declaredStores(t)
	usedByCapability := map[string]audit.Used{}
	for _, drive := range securityAlertSeededRoutes {
		recorder := securityAlertSeededRecorder()
		graph := &audit.GraphRecorder{}
		serve(context.Background(), wiredSupplyChainHandler(recorder, graph, false), drive.target, "")
		usedByCapability[drive.capability] = audit.Union(
			usedByCapability[drive.capability],
			audit.Classify(recorder.Statements()...),
			audit.ClassifyGraph(graph.Reads()...),
		)
	}
	for _, capability := range []string{
		"supply_chain.security_alert_reconciliations.list",
		"supply_chain.security_alert_reconciliations.aggregate",
	} {
		used := usedByCapability[capability]
		for _, token := range []string{
			audit.ReadTablePrefix + "security_alert_unread_repositories",
			audit.ReadTablePrefix + "security_alert_target_read_states",
			audit.ReadTablePrefix + "workflow_work_items",
		} {
			if _, ok := used.Stores[token]; !ok {
				t.Errorf("%s: the seeded probe does not read %s; reached stores: %v", capability, token, used.Stores)
			}
		}
		for _, violation := range audit.UndeclaredFor(capability, declared[capability], used) {
			t.Errorf("%s reads %s but declares %v", capability, violation, declared[capability])
		}
	}
}

// TestSecurityAlertHealthySeededProbeReachesTheReconciliationQueueRead pins
// the healthy seeded probes per drive: each route's empty answer runs the
// configuration read, the target-state read, and — because the seeded
// target state is healthy — the reconciliation-queue read. As above, the
// declaration test's UndeclaredFor check is subset-based, so this per-drive
// pin and that test's per-drive token-presence check are what keep it from
// passing vacuously if a drive stops before the queue read.
func TestSecurityAlertHealthySeededProbeReachesTheReconciliationQueueRead(t *testing.T) {
	for _, drive := range securityAlertSeededRoutes {
		recorder := securityAlertHealthySeededRecorder()
		serve(context.Background(), wiredSupplyChainHandler(recorder, &audit.GraphRecorder{}, false), drive.target, "")
		var configs, states, queue bool
		for _, statement := range recorder.Statements() {
			switch {
			case strings.Contains(statement.SQL, securityAlertConfigMarker):
				configs = true
			case strings.Contains(statement.SQL, securityAlertTargetStatesMarker):
				states = true
			case strings.Contains(statement.SQL, securityAlertQueueMarker):
				queue = true
			}
		}
		if !configs {
			t.Errorf("%s (%s): the healthy seeded probe never ran the collector configuration read", drive.capability, drive.variant)
		}
		if !states {
			t.Errorf("%s (%s): the healthy seeded probe never ran the target-state read (SecurityAlertTargetStates)", drive.capability, drive.variant)
		}
		if !queue {
			t.Errorf("%s (%s): the healthy seeded probe never ran the reconciliation-queue read (SecurityAlertReconciliationQueueStates)", drive.capability, drive.variant)
		}
	}
}

// TestSecurityAlertReconciliationQueueStoreIsDeclared is the RED/GREEN pair
// for read_table:fact_work_items on both security-alert reconciliation
// capabilities. securityAlertReconciliationQueueStatesQuery projects the
// outstanding and dead-letter counts of the security_alert_reconciliation
// domain; classifySecurityAlertReconciliationQueue turns them into the
// shipped coverage reasons (reducer_backlog, dead_lettered_domain), truth
// level, freshness, and freshness cause of a collection-healthy empty
// answer on both routes, so fact_work_items answers both capabilities and
// the matrix must name it: the audit fails while a declaration omits the
// token and passes once it names it. Each drive runs on a fresh recorder
// and is checked separately, so neither capability — and neither aggregate
// route — can borrow reach from another.
func TestSecurityAlertReconciliationQueueStoreIsDeclared(t *testing.T) {
	declared := declaredStores(t)
	token := audit.ReadTablePrefix + "fact_work_items"
	usedByCapability := map[string]audit.Used{}
	for _, drive := range securityAlertSeededRoutes {
		recorder := securityAlertHealthySeededRecorder()
		graph := &audit.GraphRecorder{}
		serve(context.Background(), wiredSupplyChainHandler(recorder, graph, false), drive.target, "")
		used := audit.Union(
			audit.Classify(recorder.Statements()...),
			audit.ClassifyGraph(graph.Reads()...),
		)
		if _, ok := used.Stores[token]; !ok {
			t.Errorf("%s (%s): the healthy seeded probe does not read %s; reached stores: %v", drive.capability, drive.variant, token, used.Stores)
		}
		usedByCapability[drive.capability] = audit.Union(usedByCapability[drive.capability], used)
	}
	for _, capability := range []string{
		"supply_chain.security_alert_reconciliations.list",
		"supply_chain.security_alert_reconciliations.aggregate",
	} {
		used := usedByCapability[capability]
		if _, ok := used.Stores[token]; !ok {
			t.Errorf("%s: the healthy seeded probe does not read %s; reached stores: %v", capability, token, used.Stores)
		}
		for _, violation := range audit.UndeclaredFor(capability, declared[capability], used) {
			t.Errorf("%s reads %s but declares %v", capability, violation, declared[capability])
		}
	}
}
