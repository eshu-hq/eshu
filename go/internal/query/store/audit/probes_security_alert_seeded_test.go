// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// securityAlertConfigMarker names the collector-configuration read
// (security_alert_collection_state_postgres.go,
// SecurityAlertCollectorConfigurations); securityAlertTargetStatesMarker
// names the per-target state read behind it (SecurityAlertTargetStates,
// securityAlertTargetStatesQuery).
const (
	securityAlertConfigMarker       = "SELECT configuration::text\nFROM collector_instances"
	securityAlertTargetStatesMarker = "FROM security_alert_unread_repositories u"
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

// securityAlertSeededRoutes is one empty-answer request per security-alert
// reconciliation route, anchored by CVE only: the repository-empty shape is
// the unanchored verdict path, which evaluates every configured target.
var securityAlertSeededRoutes = []struct{ capability, variant, target string }{
	{"supply_chain.security_alert_reconciliations.list", "cve", supplyRoot + "security-alerts/reconciliations?limit=10&cve_id=CVE-1"},
	{"supply_chain.security_alert_reconciliations.aggregate", "count", supplyRoot + "security-alerts/reconciliations/count?cve_id=CVE-1"},
	{"supply_chain.security_alert_reconciliations.aggregate", "inventory", supplyRoot + "security-alerts/reconciliations/inventory?group_by=provider&limit=10&cve_id=CVE-1"},
}

// TestSecurityAlertSeededProbeReachesTheCollectionStateReads pins the seeded
// probes: each route's empty answer runs SecurityAlertTargetStates. If this
// pin fails, the declaration test below would pass vacuously.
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
