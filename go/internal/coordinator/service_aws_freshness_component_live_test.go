// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12470 real coordinator Service and PostgreSQL proof that a burst of AWS freshness triggers routed to one component activation admits one work item per min-interval bucket and defers later triggers with not_before instead of losing them, and that a trigger arriving while the activation is open in another run is re-admitted after that run closes
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	awsfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/aws"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type awsComponentFreshnessProof struct {
	db       *sql.DB
	service  Service
	triggers *awsfreshnessstore.AWSFreshnessStore
	instance workflow.CollectorInstance
	now      *time.Time
}

// openAWSComponentFreshnessProof bootstraps a disposable database (which
// applies migration 485), registers one collector-aws-cloud activation, and
// wires the real WorkflowControlStore and AWSFreshnessStore into a Service.
func openAWSComponentFreshnessProof(t *testing.T) awsComponentFreshnessProof {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set")
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 5*time.Minute, func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	store := postgres.NewWorkflowControlStore(postgres.SQLDB{DB: database})
	desired := workflow.DesiredCollectorInstance{
		InstanceID:    instance.InstanceID,
		CollectorKind: instance.CollectorKind,
		Mode:          instance.Mode,
		Enabled:       true,
		ClaimsEnabled: true,
		Configuration: instance.Configuration,
	}
	if err := store.ReconcileCollectorInstances(t.Context(), now, []workflow.DesiredCollectorInstance{desired}); err != nil {
		t.Fatalf("ReconcileCollectorInstances() error = %v", err)
	}
	triggers := awsfreshnessstore.NewAWSFreshnessStore(postgres.SQLDB{DB: database})
	proof := awsComponentFreshnessProof{db: database, triggers: triggers, instance: instance, now: &now}
	proof.service = Service{
		Config: Config{
			DeploymentMode:          deploymentModeActive,
			ClaimsEnabled:           true,
			ReconcileInterval:       30 * time.Minute,
			AWSFreshnessMinInterval: time.Hour,
			ExtensionEgressPolicy:   broadExtensionEgressPolicy(),
		},
		Store:                     store,
		AWSFreshnessTriggers:      triggers,
		AWSFreshnessPlanner:       freshness.WorkPlanner{},
		ComponentExtensionPlanner: extension.WorkPlanner{},
		Clock:                     func() time.Time { return *proof.now },
	}
	return proof
}

func (p awsComponentFreshnessProof) store(t *testing.T, eventID, region, service string) {
	t.Helper()
	_, err := p.triggers.StoreTrigger(t.Context(), awsfreshness.Trigger{
		EventID:     eventID,
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      region,
		ServiceKind: service,
		ObservedAt:  *p.now,
	}, *p.now)
	if err != nil {
		t.Fatalf("StoreTrigger(%s) error = %v", eventID, err)
	}
}

func (p awsComponentFreshnessProof) handoff(t *testing.T) {
	t.Helper()
	if err := p.service.runAWSFreshnessHandoff(t.Context()); err != nil {
		t.Fatalf("runAWSFreshnessHandoff() error = %v", err)
	}
}

func (p awsComponentFreshnessProof) assertCounts(t *testing.T, workItems, handedOff, queued int) {
	t.Helper()
	var gotWork, gotHanded, gotQueued, gotOther int
	if err := p.db.QueryRowContext(t.Context(), `SELECT count(*) FROM workflow_work_items`).Scan(&gotWork); err != nil {
		t.Fatal(err)
	}
	if err := p.db.QueryRowContext(t.Context(), `
SELECT count(*) FILTER (WHERE status = 'handed_off'),
       count(*) FILTER (WHERE status = 'queued'),
       count(*) FILTER (WHERE status NOT IN ('handed_off', 'queued'))
FROM aws_freshness_triggers`).Scan(&gotHanded, &gotQueued, &gotOther); err != nil {
		t.Fatal(err)
	}
	if gotWork != workItems || gotHanded != handedOff || gotQueued != queued || gotOther != 0 {
		t.Fatalf("work_items=%d handed_off=%d queued=%d other=%d; want %d/%d/%d/0",
			gotWork, gotHanded, gotQueued, gotOther, workItems, handedOff, queued)
	}
}

func (p awsComponentFreshnessProof) assertQueuedNotBefore(t *testing.T, want time.Time) {
	t.Helper()
	rows, err := p.db.QueryContext(t.Context(), `SELECT freshness_key, not_before FROM aws_freshness_triggers WHERE status = 'queued'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		var notBefore sql.NullTime
		if err := rows.Scan(&key, &notBefore); err != nil {
			t.Fatal(err)
		}
		if !notBefore.Valid || !notBefore.Time.Equal(want) {
			t.Fatalf("trigger %s not_before = %v, want %s", key, notBefore, want)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// queuedClaimState is the claim bookkeeping of one queued trigger. A claim
// bumps claim_fencing_token and a deferral rewrites updated_at, so an
// unchanged state proves no handoff touched the row.
type queuedClaimState struct {
	fencingToken int64
	claimedAt    sql.NullTime
	updatedAt    time.Time
}

func (p awsComponentFreshnessProof) queuedClaimStates(t *testing.T) map[string]queuedClaimState {
	t.Helper()
	rows, err := p.db.QueryContext(t.Context(), `
SELECT trigger_id, claim_fencing_token, claimed_at, updated_at
FROM aws_freshness_triggers
WHERE status = 'queued'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	states := map[string]queuedClaimState{}
	for rows.Next() {
		var id string
		var state queuedClaimState
		if err := rows.Scan(&id, &state.fencingToken, &state.claimedAt, &state.updatedAt); err != nil {
			t.Fatal(err)
		}
		states[id] = state
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return states
}

func (p awsComponentFreshnessProof) closeRuns(t *testing.T) {
	t.Helper()
	// The collector's completion path is out of scope here; closing the run
	// row is what the open-target guard reads.
	if _, err := p.db.ExecContext(t.Context(), `UPDATE workflow_runs SET status = 'complete'`); err != nil {
		t.Fatal(err)
	}
}

// TestAWSFreshnessComponentBurstDefersToNextBucketLive is proof (e) against
// PostgreSQL: six triggers for one activation make one work item; triggers in
// the same bucket after that are deferred to the next bucket start and stay
// unclaimable until then, and are admitted as one new run when it arrives.
func TestAWSFreshnessComponentBurstDefersToNextBucketLive(t *testing.T) {
	proof := openAWSComponentFreshnessProof(t)
	for _, region := range []string{"us-east-1", "us-west-2"} {
		for _, service := range []string{"guardduty", "securityhub", "inspector2"} {
			proof.store(t, region+"-"+service, region, service)
		}
	}
	securityScopes := awsComponentTargetScopes("123456789012", []string{"us-east-1", "us-west-2"}, []string{"guardduty", "securityhub", "inspector2"})
	proof.instance = awsComponentActivationInstance(t, "aws-security", "aws:123456789012:us-east-1:security", securityScopes, *proof.now)
	desired := workflow.DesiredCollectorInstance{
		InstanceID: proof.instance.InstanceID, CollectorKind: proof.instance.CollectorKind, Mode: proof.instance.Mode,
		Enabled: true, ClaimsEnabled: true, Configuration: proof.instance.Configuration,
	}
	if err := proof.service.Store.ReconcileCollectorInstances(t.Context(), *proof.now, []workflow.DesiredCollectorInstance{desired}); err != nil {
		t.Fatal(err)
	}

	proof.handoff(t)
	proof.assertCounts(t, 1, 6, 0)

	*proof.now = proof.now.Add(10 * time.Minute)
	proof.store(t, "late-guardduty", "us-east-1", "guardduty")
	proof.store(t, "late-securityhub", "us-west-2", "securityhub")
	proof.handoff(t)
	proof.assertCounts(t, 1, 4, 2)
	phase := proof.service.instanceSchedulePhase(proof.instance, time.Hour)
	nextBucket := time.Unix(schedule.DerivedTargetWindowStartUnixWithPhase(*proof.now, time.Hour, phase), 0).UTC().Add(time.Hour)
	proof.assertQueuedNotBefore(t, nextBucket)

	// Inside the bucket the deferred rows are not claimed again: counts alone
	// cannot show that, because a re-claimed row is re-deferred to the same
	// bucket. An untouched fencing token, claimed_at, and updated_at can.
	deferred := proof.queuedClaimStates(t)
	if len(deferred) != 2 {
		t.Fatalf("deferred rows = %d, want 2", len(deferred))
	}
	*proof.now = nextBucket.Add(-time.Minute)
	proof.handoff(t)
	proof.assertCounts(t, 1, 4, 2)
	for id, before := range deferred {
		after, ok := proof.queuedClaimStates(t)[id]
		if !ok || after.fencingToken != before.fencingToken || after.claimedAt != before.claimedAt || !after.updatedAt.Equal(before.updatedAt) {
			t.Fatalf("deferred trigger %s claim state %+v -> %+v (present=%t); want untouched before not_before", id, before, after, ok)
		}
	}

	// The first run finishes; at the next bucket start both deferred triggers
	// share one new work item.
	proof.closeRuns(t)
	*proof.now = nextBucket
	proof.handoff(t)
	proof.assertCounts(t, 2, 6, 0)
}

// TestAWSFreshnessComponentOpenClaimReadmitsAfterCloseLive is proof (f)
// against PostgreSQL: a trigger that arrives while the activation's scheduled
// run is open is deferred for the short open-target delay, and is admitted
// once that run closes.
func TestAWSFreshnessComponentOpenClaimReadmitsAfterCloseLive(t *testing.T) {
	proof := openAWSComponentFreshnessProof(t)
	instances, err := proof.service.Store.ListCollectorInstances(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := proof.service.scheduleComponentExtensionWork(t.Context(), *proof.now, instances); err != nil {
		t.Fatalf("scheduleComponentExtensionWork() error = %v", err)
	}
	proof.assertCounts(t, 1, 0, 0)

	proof.store(t, "gd-open", "us-east-1", "guardduty")
	proof.handoff(t)
	proof.assertCounts(t, 1, 0, 1)
	proof.assertQueuedNotBefore(t, proof.now.Add(awsFreshnessOpenTargetRetryDelay))

	proof.closeRuns(t)
	*proof.now = proof.now.Add(awsFreshnessOpenTargetRetryDelay)
	proof.handoff(t)
	proof.assertCounts(t, 2, 1, 0)
}
