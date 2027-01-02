// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"sort"
	"strings"
	"testing"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
)

// nonCountingClasses returns the reducer queue's non-counting retry set and
// fails the test when it is empty, so no guard below can pass vacuously.
func nonCountingClasses(t *testing.T) []string {
	t.Helper()
	classes := reducerqueue.NonCountingReducerRetryFailureClasses()
	if len(classes) == 0 {
		t.Fatal("reducerqueue.NonCountingReducerRetryFailureClasses returned no classes; " +
			"every guard over the set would pass vacuously")
	}
	return classes
}

// TestEveryNonCountingFailureClassIsLabeledReadinessDeferred runs the
// production classifier over every class the reducer queue exempts from its
// retry budget (#7308): a retrying row in any of them is readiness-deferred,
// never live. A counting class and a row with no class stay live.
func TestEveryNonCountingFailureClassIsLabeledReadinessDeferred(t *testing.T) {
	t.Parallel()

	var mislabeled []string
	for _, class := range nonCountingClasses(t) {
		got := classifyResidualRows([]residualRow{{Domain: "d", Status: "retrying", FailureClass: class, Count: 1}})
		if got.readinessDeferred != 1 || got.live != 0 {
			mislabeled = append(mislabeled, class)
		}
	}
	sort.Strings(mislabeled)
	if len(mislabeled) > 0 {
		t.Errorf("non-counting classes not labeled readiness-deferred: %v", mislabeled)
	}

	for _, class := range []string{"", "graph_write_timeout", "projection_bug"} {
		got := classifyResidualRows([]residualRow{{Domain: "d", Status: "retrying", FailureClass: class, Count: 1}})
		if got.live != 1 || got.readinessDeferred != 0 || got.preMaintenanceBlocking != 0 {
			t.Errorf("counting class %q = %+v, want live 1", class, got)
		}
	}
}

// TestPreMaintenanceToleratedClassesAreNonCounting keeps the tolerated set a
// subset of the label set: a class renamed or dropped on the reducer side
// must not leave a stale entry that reads as a decision.
func TestPreMaintenanceToleratedClassesAreNonCounting(t *testing.T) {
	t.Parallel()

	if len(preMaintenanceToleratedFailureClasses) == 0 {
		t.Fatal("preMaintenanceToleratedFailureClasses is empty; the subset guard would pass vacuously")
	}
	var counting, blankReason []string
	for class, reason := range preMaintenanceToleratedFailureClasses {
		if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
			counting = append(counting, class)
		}
		if strings.TrimSpace(reason) == "" {
			blankReason = append(blankReason, class)
		}
	}
	sort.Strings(counting)
	sort.Strings(blankReason)
	if len(counting) > 0 {
		t.Errorf("preMaintenanceToleratedFailureClasses lists classes the reducer queue counts toward the retry budget: %v; "+
			"rename or remove them in lockstep with nonCountingReducerRetryFailureClasses", counting)
	}
	if len(blankReason) > 0 {
		t.Errorf("preMaintenanceToleratedFailureClasses entries with a blank reason: %v", blankReason)
	}
}

// preMaintenanceBlockingFailureClasses are the non-counting classes that
// pre-maintenance quiescence deliberately does not tolerate. A retrying row in
// one of them is labeled readiness-deferred and still holds quiescence open.
// Each entry carries the reason.
var preMaintenanceBlockingFailureClasses = map[string]string{
	// #6686 / #7284: the generation-freshness check runs in front of every
	// reducer handler, so this class can sit on the families pre-maintenance
	// cells assert absent.
	"generation_activation_not_ready": "attaches to any reducer domain and resolves without the maintenance pass; " +
		"tolerating it would let pre-maintenance quiescence pass before a gated family's intent has evaluated its gate",
	// #10880 PR-C0: the finding-fact reject trigger refused a write because the
	// pod's image is older than the schema. It is a rollout defect, not a wait on
	// a precondition the maintenance pass resolves, so quiescence must not treat
	// it as settled; the class is inert until PR-C2 arms the trigger.
	"supply_chain_impact_fact_write_stopped": "a refused finding-fact write means a reducer image older than the schema " +
		"is still running; only a rollout clears it, so pre-maintenance quiescence must keep blocking on it",
	// #11109: a shutdown abandonment on a bound-guarded domain attaches to any
	// reducer domain and resolves through the retry timer without the
	// maintenance pass; tolerating it would let pre-maintenance quiescence
	// pass before the abandoned intent has completed its pass, so a retrying
	// row in it keeps the drain waiting instead.
	"reducer_handler_abandoned_at_shutdown_bounded": "a shutdown-abandoned intent on any domain whose retry resolves without " +
		"the maintenance pass; tolerating it would pass quiescence before the abandoned pass completes",
}

// TestEveryNonCountingFailureClassHasPreMaintenanceDecision forces a control
// decision for every class the reducer queue exempts from the retry budget
// (#7284, #7308): tolerated in preMaintenanceToleratedFailureClasses or
// blocking in preMaintenanceBlockingFailureClasses, never both and never
// neither. An undecided class already blocks quiescence at run time; this
// guard makes that a recorded decision instead of an accident.
func TestEveryNonCountingFailureClassHasPreMaintenanceDecision(t *testing.T) {
	t.Parallel()

	var undecided, both []string
	for _, class := range nonCountingClasses(t) {
		_, tolerated := preMaintenanceToleratedFailureClasses[class]
		_, blocking := preMaintenanceBlockingFailureClasses[class]
		switch {
		case tolerated && blocking:
			both = append(both, class)
		case !tolerated && !blocking:
			undecided = append(undecided, class)
		}
	}

	var blankReason, staleBlocking []string
	for class, reason := range preMaintenanceBlockingFailureClasses {
		if strings.TrimSpace(reason) == "" {
			blankReason = append(blankReason, class)
		}
		if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
			staleBlocking = append(staleBlocking, class)
		}
	}

	sort.Strings(undecided)
	sort.Strings(both)
	sort.Strings(blankReason)
	sort.Strings(staleBlocking)
	if len(undecided) > 0 {
		t.Errorf("non-counting reducer retry classes with no pre-maintenance decision: %v; tolerate each in "+
			"preMaintenanceToleratedFailureClasses or block it in preMaintenanceBlockingFailureClasses with a reason",
			undecided)
	}
	if len(both) > 0 {
		t.Errorf("classes both tolerated and blocking: %v; pick one", both)
	}
	if len(blankReason) > 0 {
		t.Errorf("preMaintenanceBlockingFailureClasses entries with a blank reason: %v", blankReason)
	}
	if len(staleBlocking) > 0 {
		t.Errorf("preMaintenanceBlockingFailureClasses lists classes the reducer queue no longer exempts: %v; "+
			"remove them in lockstep with nonCountingReducerRetryFailureClasses", staleBlocking)
	}
}

// TestPreMaintenanceQuiescenceFollowsTheDecision runs the production predicate
// for every non-counting class: a lone retrying row is quiescent when the class
// is recorded as tolerated and not quiescent when it is recorded as blocking.
// It ties the test-only blocking map to what the gate does.
func TestPreMaintenanceQuiescenceFollowsTheDecision(t *testing.T) {
	t.Parallel()

	for _, class := range nonCountingClasses(t) {
		_, blocking := preMaintenanceBlockingFailureClasses[class]
		row := residualRow{Domain: "d", Status: "retrying", FailureClass: class, Count: 1}
		_, quiescent := preMaintenanceQuiescence(DrainCounts{FactWorkItemsResidual: 1}, []residualRow{row})
		if quiescent == blocking {
			t.Errorf("class %q: quiescent=%t, recorded blocking=%t", class, quiescent, blocking)
		}
	}
}

func TestStage2B1CatalogIndexNotReadyIsToleratedPreMaintenance(t *testing.T) {
	t.Parallel()

	const class = "supply_chain_impact_catalog_asset_index_not_ready"
	if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
		t.Fatalf("%q must be registered as non-counting", class)
	}
	if _, ok := preMaintenanceToleratedFailureClasses[class]; !ok {
		t.Fatalf("%q must be tolerated pre-maintenance", class)
	}
}

func TestRulePackNodesNotReadyIsToleratedPreMaintenance(t *testing.T) {
	t.Parallel()

	const class = "rule_pack_nodes_not_ready"
	if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
		t.Fatalf("%q must be registered as non-counting", class)
	}
	if _, ok := preMaintenanceToleratedFailureClasses[class]; !ok {
		t.Fatalf("%q must be tolerated pre-maintenance", class)
	}
}

func TestTerraformStateCloudNodesNotReadyIsToleratedPreMaintenance(t *testing.T) {
	t.Parallel()

	const class = "terraform_state_cloud_nodes_not_ready"
	if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
		t.Fatalf("%q must be registered as non-counting", class)
	}
	if _, ok := preMaintenanceToleratedFailureClasses[class]; !ok {
		t.Fatalf("%q must be tolerated pre-maintenance", class)
	}
}

func TestAWSRelationshipTargetNotReadyIsToleratedPreMaintenance(t *testing.T) {
	t.Parallel()

	const class = "aws_relationship_target_not_ready"
	if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
		t.Fatalf("%q must be registered as non-counting", class)
	}
	if _, ok := preMaintenanceToleratedFailureClasses[class]; !ok {
		t.Fatalf("%q must be tolerated pre-maintenance", class)
	}
}

func TestDNSRecordNodesNotReadyIsToleratedPreMaintenance(t *testing.T) {
	t.Parallel()

	const class = "dns_record_nodes_not_ready"
	if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
		t.Fatalf("%q must be registered as non-counting", class)
	}
	if _, ok := preMaintenanceToleratedFailureClasses[class]; !ok {
		t.Fatalf("%q must be tolerated pre-maintenance", class)
	}
}

// TestKubernetesTopologyNodesNotReadyIsToleratedPreMaintenance pins #12231:
// a topology intent that waits on the KubernetesWorkload canonical-nodes
// phase is readiness-deferred, not a failure, before maintenance runs.
func TestKubernetesTopologyNodesNotReadyIsToleratedPreMaintenance(t *testing.T) {
	t.Parallel()

	class := kubernetestopology.NodesNotReadyFailureClass
	if !reducerqueue.IsNonCountingReducerRetryFailureClass(class) {
		t.Fatalf("%q must be registered as non-counting", class)
	}
	if _, ok := preMaintenanceToleratedFailureClasses[class]; !ok {
		t.Fatalf("%q must be tolerated pre-maintenance", class)
	}
}

func TestRetiredAWSPilotReadinessClassesRemoved(t *testing.T) {
	t.Parallel()

	for _, retired := range []string{
		"ec2_block_device_kms_posture_nodes_not_ready",
		"ec2_instance_identity_nodes_not_ready",
		"ec2_uses_profile_nodes_not_ready",
		"iam_instance_profile_role_nodes_not_ready",
		"s3_internet_exposure_nodes_not_ready",
		"rds_posture_nodes_not_ready",
		"s3_external_principal_grant_nodes_not_ready",
		"s3_logs_to_nodes_not_ready",
		"iam_can_assume_nodes_not_ready",
	} {
		if _, ok := preMaintenanceToleratedFailureClasses[retired]; ok {
			t.Errorf("retired readiness class %q still in preMaintenanceToleratedFailureClasses", retired)
		}
		if reducerqueue.IsNonCountingReducerRetryFailureClass(retired) {
			t.Errorf("retired readiness class %q still registered as non-counting", retired)
		}
	}
}
