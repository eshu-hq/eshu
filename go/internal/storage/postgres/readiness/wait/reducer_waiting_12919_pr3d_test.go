// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	secretsiam "github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
)

// ec2InstanceNodePhaseRow is the row DomainEC2InstanceNodeMaterialization
// publishes: acceptance unit ec2_instance_node_materialization:<scope>,
// cloud_resource_uid, canonical_nodes_committed (#12919 PR3d defect 1).
func ec2InstanceNodePhaseRow(scopeID, genID string) gpphase.PhaseState {
	now := time.Unix(0, 0).UTC()
	return gpphase.PhaseState{
		Key: gpphase.PhaseKey{
			ScopeID: scopeID, AcceptanceUnitID: "ec2_instance_node_materialization:" + scopeID,
			SourceRunID: genID, GenerationID: genID, Keyspace: gpphase.KeyspaceCloudResourceUID,
		},
		Phase: gpphase.PhaseCanonicalNodesCommitted, CommittedAt: now, UpdatedAt: now,
	}
}

func TestEC2InstanceNodesDeferralParksOnExactEC2Phase(t *testing.T) {
	t.Parallel()
	entry, ok := reducerqueue.WaitingDeferralByClass()[cloud.AWSRelationshipEC2InstanceNodesNotReadyFailureClass]
	if !ok {
		t.Fatal("ec2 instance nodes class has no deferral row")
	}
	if entry.WaitsForKind != reducerqueue.WaitingKindPhaseCommitted || entry.WakeSite != reducerqueue.WaitingWakeSiteInTx {
		t.Fatalf("kind/site=%s/%s want phase_committed/in_tx", entry.WaitsForKind, entry.WakeSite)
	}
	if entry.Keyspace != gpphase.KeyspaceCloudResourceUID || entry.Phase != gpphase.PhaseCanonicalNodesCommitted {
		t.Fatalf("keyspace/phase=%q/%q want cloud_resource_uid/canonical_nodes_committed", entry.Keyspace, entry.Phase)
	}
	key, ok := reducerqueue.WaitingKeyFor(reducercontract.Intent{ScopeID: "aws:1:us-east-1:ec2", GenerationID: "gen-1"}, entry)
	if !ok {
		t.Fatal("reducerqueue.WaitingKeyFor ok=false")
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(key), &decoded); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"scope_id": "aws:1:us-east-1:ec2", "generation_id": "gen-1",
		"keyspace": "cloud_resource_uid", "phase": "canonical_nodes_committed",
		"acceptance_unit_id": "ec2_instance_node_materialization:aws:1:us-east-1:ec2",
	}
	if fmt.Sprint(decoded) != fmt.Sprint(want) {
		t.Fatalf("park key=%v want %v", decoded, want)
	}
	if key == reducerqueue.WaitingScopeGenerationKey("aws:1:us-east-1:ec2", "gen-1") {
		t.Fatal("exact key equals coarse key")
	}
	keys := reducerqueue.ExactPhaseWakeKeys([]gpphase.PhaseState{ec2InstanceNodePhaseRow("aws:1:us-east-1:ec2", "gen-1")}, reducerqueue.ExactPhaseEnrollment())
	if len(keys) != 1 || keys[0].KeyJSON != key {
		t.Fatalf("ec2 publish wake keys=%v want [%s]", keys, key)
	}
	awsRow := ec2InstanceNodePhaseRow("aws:1:us-east-1:ec2", "gen-1")
	awsRow.Key.AcceptanceUnitID = "aws_resource_materialization:aws:1:us-east-1:ec2"
	if keys := reducerqueue.ExactPhaseWakeKeys([]gpphase.PhaseState{awsRow}, reducerqueue.ExactPhaseEnrollment()); len(keys) != 0 {
		t.Fatalf("aws_resource publish wake keys=%v want none", keys)
	}
	ownRow := ec2InstanceNodePhaseRow("aws:1:us-east-1:ec2", "gen-1")
	ownRow.Key.AcceptanceUnitID = "aws:1:us-east-1:ec2"
	if keys := reducerqueue.ExactPhaseWakeKeys([]gpphase.PhaseState{ownRow}, reducerqueue.ExactPhaseEnrollment()); len(keys) != 0 {
		t.Fatalf("own-unit canonical publish wake keys=%v want none for ec2 wait", keys)
	}
}

func TestEC2ExactPhaseSatisfactionChecksEC2AcceptanceUnit(t *testing.T) {
	t.Parallel()
	capture := &statementCaptureDB{}
	entry, _ := reducerqueue.WaitingDeferralByClass()[cloud.AWSRelationshipEC2InstanceNodesNotReadyFailureClass]
	key, ok := reducerqueue.WaitingKeyFor(reducercontract.Intent{ScopeID: "scope-e", GenerationID: "gen-e"}, entry)
	if !ok {
		t.Fatal("no key")
	}
	sat, err := reducerqueue.WaitingSatisfiedForIntent(context.Background(), capture,
		reducercontract.Intent{IntentID: "w1", ScopeID: "scope-e", GenerationID: "gen-e"}, entry, key, time.Now())
	if err != nil || sat {
		t.Fatalf("satisfied=%v err=%v", sat, err)
	}
	if len(capture.statements) != 1 || capture.statements[0].query != reducerqueue.ExactPhaseWaitSatisfiedQuery {
		t.Fatalf("statements=%v want exact query only", capture.statements)
	}
	wantArgs := "[scope-e gen-e cloud_resource_uid canonical_nodes_committed ec2_instance_node_materialization:scope-e]"
	if got := fmt.Sprint(capture.statements[0].args); got != wantArgs {
		t.Fatalf("args=%s want %s", got, wantArgs)
	}
}

func TestSecretsIAMDeferralIsTargetCommittedAudit(t *testing.T) {
	t.Parallel()
	entry, ok := reducerqueue.WaitingDeferralByClass()[secretsiam.SecretsIAMEndpointNotReadyFailureClass]
	if !ok {
		t.Fatal("secrets_iam class has no deferral row")
	}
	if entry.WaitsForKind != reducerqueue.WaitingKindTargetCommitted || entry.WakeSite != reducerqueue.WaitingWakeSiteAudit {
		t.Fatalf("kind/site=%s/%s want target_committed/audit", entry.WaitsForKind, entry.WakeSite)
	}
	if entry.Keyspace != "" || entry.Phase != "" {
		t.Fatalf("secrets_iam must not be phase-exact: %q/%q", entry.Keyspace, entry.Phase)
	}
	for _, e := range reducerqueue.WaitingPhaseDeferrals() {
		if e.FailureClass == secretsiam.SecretsIAMEndpointNotReadyFailureClass {
			t.Fatal("secrets_iam still in reducerqueue.WaitingPhaseDeferrals")
		}
		if e.FailureClass == cloud.AWSRelationshipEC2InstanceNodesNotReadyFailureClass {
			t.Fatal("ec2 class still coarse in reducerqueue.WaitingPhaseDeferrals")
		}
	}
	delay, next := reducerqueue.AuditWaitBackoff(reducercontract.Intent{}, secretsiam.SecretsIAMEndpointNotReadyFailureClass, 0, nil)
	if delay != reducerqueue.WaitingAuditInitialBackoff || next != 1 {
		t.Fatalf("audit backoff=%v/%d want 2s/1", delay, next)
	}
	key, ok := reducerqueue.WaitingKeyFor(reducercontract.Intent{ScopeID: "s", GenerationID: "g"}, entry)
	if !ok || key != reducerqueue.WaitingScopeGenerationKey("s", "g") {
		t.Fatalf("secrets key=%q ok=%v want coarse scope/gen key", key, ok)
	}
}

func TestStatusBlockageSharesObservabilityExemption(t *testing.T) {
	t.Parallel()
	exemption := pgshared.ReducerClaimReadinessObservabilityExemptionSQL("eligible")
	want := "(\n" +
		"                eligible.domain <> 'observability_coverage_materialization'\n" +
		"                OR (\n" +
		"                    COALESCE(eligible.payload->>'reason', '') <> 'observability source facts observed'\n" +
		"                    AND COALESCE(NULLIF(eligible.payload->>'entity_key', ''), eligible.scope_id) NOT LIKE 'observability_topology:%'\n" +
		"                )\n" +
		"            )"
	if exemption != want {
		t.Fatalf("exemption=%q want %q", exemption, want)
	}
	if !strings.Contains(statusstore.ReducerConflictBlockageCTEs, exemption) {
		t.Fatal("status_blockage does not compose shared exemption")
	}
	gate := pgshared.ReducerClaimReadinessGateForGenerationSQL("work", "work.generation_id", "readiness_req", "readiness_phase")
	if !strings.Contains(gate, pgshared.ReducerClaimReadinessObservabilityExemptionSQL("work")) {
		t.Fatal("claim gate does not compose shared exemption")
	}
}

func TestSourceBackpressureUsesDomainsNotRequirements(t *testing.T) {
	t.Parallel()
	if !strings.Contains(pgshared.ClaimableReadySQL, "work.domain NOT IN (SELECT domain FROM reducer_claim_readiness_domains)") {
		t.Fatalf("claimableReadySQL=%s", pgshared.ClaimableReadySQL)
	}
	if strings.Contains(pgshared.ClaimableReadySQL, "reducer_claim_readiness_requirements") {
		t.Fatal("claimableReadySQL still references requirements")
	}
	for _, q := range []string{pgshared.SourceClaimableSignalQuery, pgshared.BoundedSourceSignalQuery()} {
		if strings.Contains(q, "reducer_claim_readiness_requirements(") {
			t.Fatal("source signal query still composes requirements CTE")
		}
		if !strings.Contains(q, "reducer_claim_readiness_domains(") {
			t.Fatal("source signal query missing domains CTE")
		}
	}
	if got, want := distinctReadinessDomains(t, pgshared.ReducerClaimReadinessDomainsSQL()), distinctReadinessDomains(t, pgshared.ReducerClaimReadinessRequirementsSQL()); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("domain sets differ: domains=%v requirements=%v", got, want)
	}
}

func distinctReadinessDomains(t *testing.T, sql string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, line := range strings.Split(sql, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "('") {
			continue
		}
		end := strings.Index(line[2:], "'")
		if end < 0 {
			t.Fatalf("bad values line %q", line)
		}
		out[line[2:2+end]] = true
	}
	if len(out) != 23 {
		t.Fatalf("distinct domains=%d want 23 (%v)", len(out), out)
	}
	return out
}
