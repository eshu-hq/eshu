// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12027 disposable PostgreSQL 18 proof that service-sliced collector-aws-cloud scopes (aws:<account>:<region>:<slice>) and 3-part regional scopes commit independent active generations concurrently and sequentially without superseding sibling generations, preserving aws_resource_materialization, aws_image_reference identity facts, cloud_inventory readback, and iamcan/iamcantargets cross-slice resolution
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/iamcantargets"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/wait"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openAWSServiceSliceLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN (with ESHU_POSTGRES_DISPOSABLE=1) to run the multi-generation AWS service-slice proof")
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run the multi-generation AWS service-slice proof on a disposable database")
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive admin DSN: %v", err)
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
	})
	database.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return database, ctx
}

type recordingSliceNodeWriter struct {
	mu   sync.Mutex
	uids []string
}

func (w *recordingSliceNodeWriter) WriteCloudResourceNodes(_ context.Context, rows []map[string]any, _ string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, row := range rows {
		if uid, _ := row["uid"].(string); uid != "" {
			w.uids = append(w.uids, uid)
		}
	}
	return nil
}

type recordingSliceEdgeWriter struct {
	mu   sync.Mutex
	rows []map[string]any
}

func (w *recordingSliceEdgeWriter) WriteIAMCanPerformEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rows = append(w.rows[:0], rows...)
	return nil
}

func (w *recordingSliceEdgeWriter) RetractIAMCanPerformEdges(context.Context, []string, string, string) error {
	return nil
}

func sliceFactChan(envs []facts.Envelope) <-chan facts.Envelope {
	ch := make(chan facts.Envelope, len(envs))
	for _, env := range envs {
		ch <- env
	}
	close(ch)
	return ch
}

func awsSliceScope(scopeID string) scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:       scopeID,
		SourceSystem:  "aws",
		ScopeKind:     scope.KindRegion,
		CollectorKind: scope.CollectorAWS,
		PartitionKey:  scopeID,
	}
}

func awsSliceEnvelope(id, scopeID, genID, factKind, stableKey string, ts time.Time, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: id, ScopeID: scopeID, GenerationID: genID, FactKind: factKind,
		StableFactKey: stableKey, SchemaVersion: "1.0.0", CollectorKind: "aws",
		SourceConfidence: "observed", ObservedAt: ts, Payload: payload,
		SourceRef: facts.Ref{SourceSystem: "aws", ScopeID: scopeID, GenerationID: genID, FactKey: id},
	}
}

func awsSliceResourceFact(scopeID, genID, accountID, region, resourceType, arn string, ts time.Time) facts.Envelope {
	id := fmt.Sprintf("fact:%s:%s:%s", scopeID, genID, arn)
	return awsSliceEnvelope(id, scopeID, genID, cloud.AWSResourceFactKind, "aws_resource:"+arn, ts, map[string]any{
		"account_id": accountID, "region": region, "resource_type": resourceType,
		"resource_id": arn, "arn": arn, "correlation_anchors": []any{},
	})
}

func awsSlicePermissionFact(scopeID, genID, accountID, region, roleARN, action, resourceARN string, ts time.Time) facts.Envelope {
	id := fmt.Sprintf("perm:%s:%s:%s:%s", scopeID, genID, action, resourceARN)
	return awsSliceEnvelope(id, scopeID, genID, cloud.AWSIAMPermissionFactKind, "aws_iam_permission:"+roleARN+":"+action+":"+resourceARN, ts, map[string]any{
		"account_id": accountID, "region": region, "principal_arn": roleARN, "principal_type": "role",
		"policy_source": "inline", "effect": "Allow", "actions": []any{action}, "not_actions": []any{},
		"resources": []any{resourceARN}, "not_resources": []any{}, "condition_keys": []any{},
		"assume_principals": []any{}, "has_conditions": false, "is_wildcard_action": false, "is_wildcard_resource": false,
	})
}

func awsSliceImageRefFact(scopeID, genID, accountID, region, imageURI string, ts time.Time) facts.Envelope {
	id := fmt.Sprintf("img:%s:%s:%s", scopeID, genID, imageURI)
	return awsSliceEnvelope(id, scopeID, genID, "aws_image_reference", "aws_image_reference:"+imageURI, ts, map[string]any{
		"account_id": accountID, "region": region, "image_uri": imageURI, "source_kind": "ecr_repository",
	})
}

// TestAWSServiceSlicesMultiGenerationIsolationLive proves #12027 end to end
// against real PostgreSQL:
//  1. Two service-sliced activations on one account/region
//     (aws:123456789012:us-east-1:core and aws:123456789012:us-east-1:ecr)
//     commit and activate across sequential and concurrent generations without
//     superseding each other's active generations or facts.
//  2. A 3-part single-activation regional scope (aws:123456789012:us-west-2)
//     coexists cleanly beside the 4-part slices.
//  3. aws_resource_materialization, aws_image_reference active identity reads,
//     cloud_inventory readback, and iamcan + iamcantargets (local target without
//     self-deferral + cross-slice + 3-part target resolution) all preserve truth
//     across generations and isolate unrelated accounts.
func TestAWSServiceSlicesMultiGenerationIsolationLive(t *testing.T) {
	sqlDB, ctx := openAWSServiceSliceLiveDB(t)
	dbHandle := postgres.SQLDB{DB: sqlDB}
	ingestion := postgres.NewIngestionStore(dbHandle)
	queue := postgres.NewProjectorQueue(dbHandle, "slice-isolation-worker", time.Minute)
	factStore := postgres.NewFactStore(dbHandle)
	phaseStore := postgres.NewGraphProjectionPhaseStateStore(dbHandle)

	const (
		accountID      = "123456789012"
		otherAccountID = "999999999999"
		coreScope      = "aws:123456789012:us-east-1:core"
		ecrScope       = "aws:123456789012:us-east-1:ecr"
		westRegional   = "aws:123456789012:us-west-2"
		otherScope     = "aws:999999999999:us-east-1:ecr"

		roleARN       = "arn:aws:iam::123456789012:role/app-role"
		localBucket   = "arn:aws:s3:::core-local-bucket"
		ecrRepoARN    = "arn:aws:ecr:us-east-1:123456789012:repository/payments"
		ecrKMSKeyARN  = "arn:aws:kms:us-east-1:123456789012:key/ecr-cmk-1"
		westBucketARN = "arn:aws:s3:::west-regional-bucket"
		otherKeyARN   = "arn:aws:kms:us-east-1:999999999999:key/other-acct"
	)

	commitAndActivate := func(scopeID, genID string, ts time.Time, envs []facts.Envelope) error {
		gen := scope.ScopeGeneration{
			GenerationID: genID,
			ScopeID:      scopeID,
			ObservedAt:   ts,
			IngestedAt:   ts,
			Status:       scope.GenerationStatusPending,
			TriggerKind:  scope.TriggerKindSnapshot,
		}
		if err := ingestion.CommitScopeGeneration(ctx, awsSliceScope(scopeID), gen, sliceFactChan(envs)); err != nil {
			return fmt.Errorf("commit %s/%s: %w", scopeID, genID, err)
		}
		return nil
	}

	drainAllProjectorWork := func(t *testing.T, expected int) {
		t.Helper()
		acked := 0
		for acked < expected {
			work, ok, err := queue.Claim(ctx)
			if err != nil {
				t.Fatalf("ProjectorQueue.Claim(): %v", err)
			}
			if !ok {
				t.Fatalf("ProjectorQueue.Claim() returned ok=false after %d/%d acks", acked, expected)
			}
			if err := queue.Ack(ctx, work, runtime.Result{}); err != nil {
				t.Fatalf("ProjectorQueue.Ack(%s/%s): %v", work.Scope.ScopeID, work.Generation.GenerationID, err)
			}
			acked++
		}
	}

	coreFacts := func(genID string, ts time.Time) []facts.Envelope {
		return []facts.Envelope{
			awsSliceResourceFact(coreScope, genID, accountID, "us-east-1", "aws_iam_role", roleARN, ts),
			awsSliceResourceFact(coreScope, genID, accountID, "us-east-1", "aws_s3_bucket", localBucket, ts),
			awsSlicePermissionFact(coreScope, genID, accountID, "us-east-1", roleARN, "s3:putobject", localBucket, ts),
			awsSlicePermissionFact(coreScope, genID, accountID, "us-east-1", roleARN, "kms:decrypt", ecrKMSKeyARN, ts),
			awsSlicePermissionFact(coreScope, genID, accountID, "us-east-1", roleARN, "s3:getobject", westBucketARN, ts),
		}
	}
	ecrFacts := func(genID, tag string, ts time.Time) []facts.Envelope {
		return []facts.Envelope{
			awsSliceResourceFact(ecrScope, genID, accountID, "us-east-1", "aws_ecr_repository", ecrRepoARN, ts),
			awsSliceResourceFact(ecrScope, genID, accountID, "us-east-1", "aws_kms_key", ecrKMSKeyARN, ts),
			awsSliceImageRefFact(ecrScope, genID, accountID, "us-east-1", "123456789012.dkr.ecr.us-east-1.amazonaws.com/payments:"+tag, ts),
		}
	}
	westFacts := func(genID string, ts time.Time) []facts.Envelope {
		return []facts.Envelope{
			awsSliceResourceFact(westRegional, genID, accountID, "us-west-2", "aws_s3_bucket", westBucketARN, ts),
		}
	}

	baseTime := time.Date(2026, time.October, 1, 10, 0, 0, 0, time.UTC)

	// Wave 1 (sequential): gen-1 across :core, :ecr, 3-part us-west-2, and unrelated account.
	for _, seed := range []struct {
		scopeID, genID string
		envs           []facts.Envelope
	}{
		{coreScope, "core-gen-1", coreFacts("core-gen-1", baseTime)},
		{ecrScope, "ecr-gen-1", ecrFacts("ecr-gen-1", "gen1", baseTime)},
		{westRegional, "west-gen-1", westFacts("west-gen-1", baseTime)},
		{otherScope, "other-gen-1", []facts.Envelope{
			awsSliceResourceFact(otherScope, "other-gen-1", otherAccountID, "us-east-1", "aws_kms_key", otherKeyARN, baseTime),
		}},
	} {
		if err := commitAndActivate(seed.scopeID, seed.genID, baseTime, seed.envs); err != nil {
			t.Fatal(err)
		}
	}
	drainAllProjectorWork(t, 4)

	// Wave 2 (concurrent): commit :core gen-2 and :ecr gen-2 simultaneously.
	wave2Time := baseTime.Add(5 * time.Minute)
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errCh <- commitAndActivate(coreScope, "core-gen-2", wave2Time, coreFacts("core-gen-2", wave2Time))
	}()
	go func() {
		defer wg.Done()
		errCh <- commitAndActivate(ecrScope, "ecr-gen-2", wave2Time, ecrFacts("ecr-gen-2", "gen2", wave2Time))
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent wave 2 commit: %v", err)
		}
	}
	drainAllProjectorWork(t, 2)

	// Wave 3 (asymmetric): advance :ecr -> gen-3, then :core -> gen-3, then 3-part us-west-2 -> gen-2.
	wave3Time := baseTime.Add(10 * time.Minute)
	if err := commitAndActivate(ecrScope, "ecr-gen-3", wave3Time, ecrFacts("ecr-gen-3", "gen3", wave3Time)); err != nil {
		t.Fatal(err)
	}
	drainAllProjectorWork(t, 1)

	wave4Time := baseTime.Add(15 * time.Minute)
	if err := commitAndActivate(coreScope, "core-gen-3", wave4Time, coreFacts("core-gen-3", wave4Time)); err != nil {
		t.Fatal(err)
	}
	if err := commitAndActivate(westRegional, "west-gen-2", wave4Time, westFacts("west-gen-2", wave4Time)); err != nil {
		t.Fatal(err)
	}
	drainAllProjectorWork(t, 2)

	// Invariant 1: active generations remain independent (zero cross-slice superseding).
	for scopeID, wantGen := range map[string]string{
		coreScope:    "core-gen-3",
		ecrScope:     "ecr-gen-3",
		westRegional: "west-gen-2",
		otherScope:   "other-gen-1",
	} {
		var activeGen string
		if err := sqlDB.QueryRowContext(ctx, `SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1`, scopeID).Scan(&activeGen); err != nil {
			t.Fatalf("query active_generation_id for %s: %v", scopeID, err)
		}
		if activeGen != wantGen {
			t.Fatalf("scope %s active_generation_id = %q, want %q", scopeID, activeGen, wantGen)
		}
	}

	// Invariant 2: aws_resource_materialization materializes each slice independently
	// and publishes canonical_nodes_committed per slice.
	nodeWriter := &recordingSliceNodeWriter{}
	awsMatHandler := reducer.AWSResourceMaterializationHandler{
		FactLoader:     factStore,
		NodeWriter:     nodeWriter,
		PhasePublisher: phaseStore,
	}
	for _, target := range []struct {
		scopeID, genID string
		wantNodes      int
	}{
		{coreScope, "core-gen-3", 2},
		{ecrScope, "ecr-gen-3", 2},
		{westRegional, "west-gen-2", 1},
	} {
		res, err := awsMatHandler.Handle(ctx, reducercontract.Intent{
			IntentID:     "aws-res-" + target.scopeID,
			ScopeID:      target.scopeID,
			GenerationID: target.genID,
			Domain:       reducer.DomainAWSResourceMaterialization,
			EntityKeys:   []string{"aws_resource_materialization:" + target.scopeID},
		})
		if err != nil {
			t.Fatalf("AWSResourceMaterializationHandler(%s/%s): %v", target.scopeID, target.genID, err)
		}
		if res.CanonicalWrites != target.wantNodes {
			t.Fatalf("AWSResourceMaterializationHandler(%s) writes = %d, want %d", target.scopeID, res.CanonicalWrites, target.wantNodes)
		}
	}
	wantMatUIDs := []string{
		cloudjoin.CloudResourceUID(accountID, "us-east-1", "aws_iam_role", roleARN),
		cloudjoin.CloudResourceUID(accountID, "us-east-1", "aws_s3_bucket", localBucket),
		cloudjoin.CloudResourceUID(accountID, "us-east-1", "aws_ecr_repository", ecrRepoARN),
		cloudjoin.CloudResourceUID(accountID, "us-east-1", "aws_kms_key", ecrKMSKeyARN),
		cloudjoin.CloudResourceUID(accountID, "us-west-2", "aws_s3_bucket", westBucketARN),
	}
	slices.Sort(wantMatUIDs)
	gotMatUIDs := slices.Clone(nodeWriter.uids)
	slices.Sort(gotMatUIDs)
	if !slices.Equal(gotMatUIDs, wantMatUIDs) {
		t.Fatalf("materialized CloudResource UIDs = %v, want %v", gotMatUIDs, wantMatUIDs)
	}

	// Invariant 3: active aws_image_reference facts from :ecr gen-3 survive :core advancing to gen-3.
	imageFacts, err := factStore.ListActiveContainerImageIdentityFacts(ctx)
	if err != nil {
		t.Fatalf("ListActiveContainerImageIdentityFacts(): %v", err)
	}
	if len(imageFacts) != 1 || imageFacts[0].GenerationID != "ecr-gen-3" || imageFacts[0].ScopeID != ecrScope {
		t.Fatalf("active image facts = %+v, want exactly 1 fact from %s/ecr-gen-3", imageFacts, ecrScope)
	}

	// Invariant 4: cloud_inventory admission + readback retains all resources across slices + 3-part scope.
	invHandler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: postgres.PostgresCloudInventoryEvidenceLoader{DB: dbHandle},
		Writer:         reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: dbHandle},
	}
	for _, target := range []struct{ scopeID, genID string }{
		{coreScope, "core-gen-3"},
		{ecrScope, "ecr-gen-3"},
		{westRegional, "west-gen-2"},
		{otherScope, "other-gen-1"},
	} {
		if _, err := invHandler.Handle(ctx, reducercontract.Intent{
			IntentID:     "inv-" + target.scopeID,
			ScopeID:      target.scopeID,
			GenerationID: target.genID,
			Domain:       reducer.DomainCloudInventoryAdmission,
		}); err != nil {
			t.Fatalf("CloudInventoryAdmissionHandler(%s/%s): %v", target.scopeID, target.genID, err)
		}
	}
	reader := NewContentReader(sqlDB)
	readback, err := reader.CloudInventoryIdentities(ctx, cloudInventoryFilter{
		AllScopes:         true,
		Provider:          "aws",
		AccountAliasKey:   "account_id",
		AccountAliasValue: accountID,
		Limit:             20,
	})
	if err != nil {
		t.Fatalf("CloudInventoryIdentities(): %v", err)
	}
	gotScopedARNs := make([]string, 0, len(readback.Resources))
	for _, env := range readback.Resources {
		payload, _ := env["payload"].(map[string]any)
		scopeID, _ := env["scope_id"].(string)
		rawID, _ := payload["raw_identity"].(string)
		gotScopedARNs = append(gotScopedARNs, scopeID+"|"+rawID)
	}
	slices.Sort(gotScopedARNs)
	wantScopedARNs := []string{
		coreScope + "|" + roleARN,
		coreScope + "|" + localBucket,
		ecrScope + "|" + ecrRepoARN,
		ecrScope + "|" + ecrKMSKeyARN,
		westRegional + "|" + westBucketARN,
	}
	slices.Sort(wantScopedARNs)
	if !slices.Equal(gotScopedARNs, wantScopedARNs) {
		t.Fatalf("cloud_inventory readback (scope|arn) = %v, want %v", gotScopedARNs, wantScopedARNs)
	}

	// Invariant 5: iamcan + real iamcantargets.Store resolves local (:core S3),
	// sibling slice (:ecr KMS), and 3-part regional (us-west-2 S3) in one pass
	// without self-deferral and without matching unrelated account 999999999999.
	targetStore := iamcantargets.Store{DB: dbHandle}
	snapshot, err := targetStore.LoadCrossScopeTargets(ctx, iamcan.CrossScopeTargetRequest{
		AccountID:      accountID,
		ExcludeScopeID: coreScope,
		Targets: []iamcan.CrossScopeTarget{
			{ServiceKind: "kms", Region: "us-east-1", ARN: ecrKMSKeyARN},
			{ServiceKind: "s3", Region: "", ARN: westBucketARN},
		},
	})
	if err != nil {
		t.Fatalf("iamcantargets.Store.LoadCrossScopeTargets(): %v", err)
	}
	for _, sc := range snapshot.Scopes {
		if sc.ScopeID == otherScope || sc.ScopeID == coreScope {
			t.Fatalf("unexpected candidate scope %q returned for account %s excluding %s", sc.ScopeID, accountID, coreScope)
		}
	}

	edgeWriter := &recordingSliceEdgeWriter{}
	iamHandler := iamcan.IAMCanPerformMaterializationHandler{
		FactLoader:        factStore,
		Writer:            edgeWriter,
		CrossScopeTargets: targetStore,
		ReadinessWaits:    wait.Store{DB: dbHandle},
		Now:               func() time.Time { return wave4Time },
	}
	iamRes, err := iamHandler.Handle(ctx, reducercontract.Intent{
		IntentID:       "iam-can-perform-core-gen-3",
		ScopeID:        coreScope,
		GenerationID:   "core-gen-3",
		Domain:         reducercontract.DomainIAMCanPerformMaterialization,
		EntityKeys:     []string{"aws_resource_materialization:" + coreScope},
		EnqueuedAt:     wave4Time,
		AvailableAt:    wave4Time,
		CycleStartedAt: wave4Time,
	})
	if err != nil {
		t.Fatalf("IAMCanPerformMaterializationHandler.Handle() error = %v, want nil (all 3 targets ready)", err)
	}
	if iamRes.CanonicalWrites != 3 || len(edgeWriter.rows) != 3 {
		t.Fatalf("CAN_PERFORM edges = %d (writes=%d), want 3 (local S3 + :ecr KMS + 3-part us-west-2 S3)", len(edgeWriter.rows), iamRes.CanonicalWrites)
	}
}
