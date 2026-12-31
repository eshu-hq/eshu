// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/testutil/recorded"
)

// activationFluxSourceYAML is one Flux GitRepository whose remote names the
// target repository; the real parser turns it into a single file fact.
const activationFluxSourceYAML = `apiVersion: source.toolkit.fluxcd.io/v1
kind: GitRepository
metadata:
  name: app-source
  namespace: flux-system
spec:
  interval: 1m
  url: https://github.com/acme/payments-deploy.git
  ref:
    branch: main
`

// openActivationObligationProofDB opens a disposable database with the full
// production bootstrap applied. Every activation obligation proof drives real
// queue Claims, so it must never share a database (#7479).
func openActivationObligationProofDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	if os.Getenv("ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE") != "1" {
		t.Skip("set ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE=1 for disposable PostgreSQL proof")
	}
	dsn := testfixtures.DSNForDeferredPartitionMemoProof(t)
	database := openIsolatedBootstrapSchema(t, dsn, os.Getenv("ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE"), prefix)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

const activationFluxSourceRelativePath = "clusters/prod/git-repository.yaml"

func loadActivationFluxSourceEnvelopes(
	t *testing.T, ctx context.Context, scopeID, repoID, generationID string, observedAt time.Time,
) []facts.Envelope {
	t.Helper()
	root := t.TempDir()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		t.Fatalf("resolve tree path: %v", err)
	}

	// When ESHU_COLLECTOR_GIT_SATELLITE_BINARY is explicitly configured, invoke
	// the live satellite binary directly so parity can be re-verified on demand.
	// Otherwise load the sha256- and content-policy-digest-verified recorded
	// satellite fixture so live Postgres proofs do not require an uninstalled
	// /usr/local/bin/eshu-collector-git-satellite binary on the runner.
	if explicitBin := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY")); explicitBin != "" {
		return recordActivationFluxSourceLive(t, ctx, explicitBin, absRoot, scopeID, repoID, generationID, observedAt)
	}

	fixture := recorded.LoadTree(
		t,
		filepath.Join("testdata", "flux_source.recorded.json"),
		map[string]string{activationFluxSourceRelativePath: activationFluxSourceYAML},
		absRoot,
	)
	replacer := strings.NewReplacer("{{REPO_ID}}", repoID, "{{SCOPE_ID}}", scopeID)
	sc := fixture.Scope
	envelopes := make([]facts.Envelope, 0, len(sc.Facts))
	for _, fct := range sc.Facts {
		stableKey := replacer.Replace(fct.StableFactKey)
		collectorKind := strings.TrimSpace(fct.CollectorKind)
		if collectorKind == "" {
			collectorKind = sc.CollectorKind
		}
		confidence := strings.TrimSpace(fct.SourceConfidence)
		if confidence == "" {
			confidence = "observed"
		}
		payload, _ := replaceFixturePlaceholders(fct.Payload, replacer).(map[string]any)
		if payload == nil {
			payload = map[string]any{}
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID: facts.StableID("GoGitCollectorFact", map[string]any{
				"fact_key":      stableKey,
				"fact_kind":     fct.FactKind,
				"generation_id": generationID,
				"scope_id":      scopeID,
			}),
			ScopeID:          scopeID,
			GenerationID:     generationID,
			FactKind:         fct.FactKind,
			StableFactKey:    stableKey,
			CollectorKind:    collectorKind,
			SourceConfidence: confidence,
			ObservedAt:       observedAt,
			Payload:          payload,
			SourceRef: facts.Ref{
				SourceSystem:   sc.SourceSystem,
				ScopeID:        scopeID,
				GenerationID:   generationID,
				FactKey:        stableKey,
				SourceURI:      strings.TrimSpace(replacer.Replace(fct.SourceURI)),
				SourceRecordID: stableKey,
			},
		})
	}
	return envelopes
}

func replaceFixturePlaceholders(v any, replacer *strings.Replacer) any {
	switch typed := v.(type) {
	case string:
		return replacer.Replace(typed)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			out[k] = replaceFixturePlaceholders(val, replacer)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, val := range typed {
			out[i] = replaceFixturePlaceholders(val, replacer)
		}
		return out
	default:
		return v
	}
}

func recordActivationFluxSourceLive(
	t *testing.T, ctx context.Context, satBin, absRoot, scopeID, repoID, generationID string, observedAt time.Time,
) []facts.Envelope {
	t.Helper()
	path := filepath.Join(absRoot, filepath.FromSlash(activationFluxSourceRelativePath))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(activationFluxSourceYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, satBin, "record", "-tree", absRoot, "-repo-id", repoID, "-scope-id", scopeID)
	cmd.Env = gitsatellite.AllowedChildEnv(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git satellite %q record failed: %v (stderr=%q)", satBin, err, stderr.String())
	}
	var recordedOut struct {
		Scope struct {
			ScopeID       string `json:"scope_id"`
			SourceSystem  string `json:"source_system"`
			ScopeKind     string `json:"scope_kind"`
			CollectorKind string `json:"collector_kind"`
			Facts         []struct {
				FactKind         string         `json:"fact_kind"`
				StableFactKey    string         `json:"stable_fact_key"`
				SchemaVersion    string         `json:"schema_version"`
				CollectorKind    string         `json:"collector_kind"`
				FencingToken     int64          `json:"fencing_token"`
				SourceConfidence string         `json:"source_confidence"`
				Payload          map[string]any `json:"payload"`
				SourceSystem     string         `json:"source_system"`
				SourceURI        string         `json:"source_uri"`
				SourceRecordID   string         `json:"source_record_id"`
			} `json:"facts"`
		} `json:"scope"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &recordedOut); err != nil {
		t.Fatalf("decode git satellite output: %v", err)
	}
	sc := recordedOut.Scope
	envelopes := make([]facts.Envelope, 0, len(sc.Facts))
	for _, fct := range sc.Facts {
		sourceSystem := strings.TrimSpace(fct.SourceSystem)
		if sourceSystem == "" {
			sourceSystem = sc.SourceSystem
		}
		collectorKind := strings.TrimSpace(fct.CollectorKind)
		if collectorKind == "" {
			collectorKind = sc.CollectorKind
		}
		confidence := strings.TrimSpace(fct.SourceConfidence)
		if confidence == "" {
			confidence = "observed"
		}
		recordID := strings.TrimSpace(fct.SourceRecordID)
		if recordID == "" {
			recordID = fct.StableFactKey
		}
		payload := fct.Payload
		if payload == nil {
			payload = map[string]any{}
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID: facts.StableID("GoGitCollectorFact", map[string]any{
				"fact_key":      fct.StableFactKey,
				"fact_kind":     fct.FactKind,
				"generation_id": generationID,
				"scope_id":      scopeID,
			}),
			ScopeID:          scopeID,
			GenerationID:     generationID,
			FactKind:         fct.FactKind,
			StableFactKey:    fct.StableFactKey,
			SchemaVersion:    fct.SchemaVersion,
			CollectorKind:    collectorKind,
			FencingToken:     fct.FencingToken,
			SourceConfidence: confidence,
			ObservedAt:       observedAt,
			Payload:          payload,
			SourceRef: facts.Ref{
				SourceSystem:   sourceSystem,
				ScopeID:        scopeID,
				GenerationID:   generationID,
				FactKey:        fct.StableFactKey,
				SourceURI:      strings.TrimSpace(fct.SourceURI),
				SourceRecordID: recordID,
			},
		})
	}
	return envelopes
}

// commitFluxSourceGeneration loads the Flux YAML parsed by the real git
// satellite (from its verified recorded fixture, or live when
// ESHU_COLLECTOR_GIT_SATELLITE_BINARY is set) and commits it as one source
// generation through the real ingestion store.
func commitFluxSourceGeneration(
	t *testing.T, ctx context.Context, store pgingestion.IngestionStore, scopeID, repoID, generationID string,
) {
	t.Helper()
	observedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	envelopes := loadActivationFluxSourceEnvelopes(t, ctx, scopeID, repoID, generationID, observedAt)
	if len(envelopes) != 1 || envelopes[0].FactKind != "file" ||
		envelopes[0].ScopeID != scopeID || envelopes[0].GenerationID != generationID {
		t.Fatalf("parser output = %+v, want one exact source file", envelopes)
	}
	scopeVal := scope.IngestionScope{
		ScopeID:       scopeID,
		SourceSystem:  "git",
		ScopeKind:     scope.ScopeKind("repository"),
		CollectorKind: scope.CollectorKind("git"),
		PartitionKey:  scopeID,
	}
	genVal := scope.ScopeGeneration{
		GenerationID: generationID,
		ScopeID:      scopeID,
		ObservedAt:   observedAt,
		IngestedAt:   observedAt,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKind("snapshot"),
	}
	if err := store.CommitScopeGeneration(ctx, scopeVal, genVal,
		testfixtures.FactChannel(envelopes)); err != nil {
		t.Fatalf("source CommitScopeGeneration: %v", err)
	}
}

func commitActivationRepository(t *testing.T, ctx context.Context, store pgingestion.IngestionStore,
	envelope facts.Envelope, repoID string,
) {
	t.Helper()
	now := envelope.ObservedAt.Add(time.Minute)
	if err := store.CommitScopeGeneration(ctx,
		testfixtures.CatalogScope(envelope.ScopeID, repoID),
		testfixtures.CatalogGeneration(envelope.ScopeID, envelope.GenerationID, now),
		testfixtures.FactChannel([]facts.Envelope{envelope})); err != nil {
		t.Fatalf("repository CommitScopeGeneration: %v", err)
	}
}

// claimActivationProjectorWork claims through the same queue (and therefore
// the same lease owner) the caller later Acks with; Ack fences on the owner.
func claimActivationProjectorWork(t *testing.T, ctx context.Context, queue projectorqueue.ProjectorQueue,
	wantScope, wantGeneration string,
) projector.ScopeGenerationWork {
	t.Helper()
	work, ok, err := queue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("Claim: ok=%v err=%v", ok, err)
	}
	if work.Scope.ScopeID != wantScope || work.Generation.GenerationID != wantGeneration {
		t.Fatalf("Claim = %s/%s, want %s/%s", work.Scope.ScopeID,
			work.Generation.GenerationID, wantScope, wantGeneration)
	}
	return work
}

func assertExactActivationObligation(t *testing.T, ctx context.Context, database *sql.DB,
	work projector.ScopeGenerationWork, absentMessage string,
) {
	t.Helper()
	var count int
	var workID, state string
	err := database.QueryRowContext(ctx, `SELECT count(*),
COALESCE(min(work_item_id), ''), COALESCE(min(state), '')
FROM activation_obligations
WHERE scope_id = $1 AND generation_id = $2`,
		work.Scope.ScopeID, work.Generation.GenerationID).Scan(&count, &workID, &state)
	if err != nil || count != 1 {
		t.Fatalf("%s: count=%d err=%v", absentMessage, count, err)
	}
	wantID := projectorqueue.ProjectorWorkItemID(work.Scope.ScopeID, work.Generation.GenerationID)
	if workID != wantID || state != "pending" {
		t.Fatalf("obligation work/state = %q/%q, want %q/pending", workID, state, wantID)
	}
}

func assertNoActivationObligation(t *testing.T, ctx context.Context, database *sql.DB,
	work projector.ScopeGenerationWork,
) {
	t.Helper()
	var count int
	if err := database.QueryRowContext(ctx, `SELECT count(*)
FROM activation_obligations
WHERE scope_id = $1 AND generation_id = $2`, work.Scope.ScopeID,
		work.Generation.GenerationID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected work obligation count=%d err=%v, want zero", count, err)
	}
}

func activationWorkStatus(t *testing.T, ctx context.Context, database *sql.DB,
	work projector.ScopeGenerationWork,
) string {
	t.Helper()
	var status string
	if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items
WHERE work_item_id = $1 AND scope_id = $2 AND generation_id = $3`,
		projectorqueue.ProjectorWorkItemID(work.Scope.ScopeID, work.Generation.GenerationID),
		work.Scope.ScopeID, work.Generation.GenerationID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func activationGenerationStatus(t *testing.T, ctx context.Context, database *sql.DB,
	generationID string,
) string {
	t.Helper()
	var status string
	if err := database.QueryRowContext(ctx, `SELECT status FROM scope_generations
WHERE generation_id = $1`, generationID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func assertActivationActivePointer(t *testing.T, ctx context.Context, database *sql.DB,
	scopeID, want string,
) {
	t.Helper()
	var active sql.NullString
	if err := database.QueryRowContext(ctx, `SELECT active_generation_id FROM ingestion_scopes
WHERE scope_id = $1`, scopeID).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active.String != want || active.Valid != (want != "") {
		t.Fatalf("active pointer for %s = %+v, want %q", scopeID, active, want)
	}
}

// setupActivationConsumer commits a Flux source and two generations of its
// target repository. The old target generation is Acked (active); the new
// target generation and the source are claimed but not yet Acked. Every
// Claim and Ack uses the one "7584-consumer-projector" lease owner.
func setupActivationConsumer(t *testing.T, prefix string) (
	context.Context, *sql.DB, pgingestion.IngestionStore,
	projector.ScopeGenerationWork, projector.ScopeGenerationWork,
) {
	t.Helper()
	ctx, database := openActivationObligationProofDB(t, prefix)
	store := pgingestion.NewIngestionStore(postgres.SQLDB{DB: database})
	store.SkipRelationshipBackfill = true
	commitFluxSourceGeneration(t, ctx, store, "git:consumer-source", "repo-consumer-source", "gen-consumer-source")
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "7584-consumer-projector", time.Minute)
	sourceWork := claimActivationProjectorWork(t, ctx, queue, "git:consumer-source", "gen-consumer-source")

	oldTarget := testfixtures.ActivationRepositoryFact("fact-consumer-target-old", "git:consumer-target",
		"gen-consumer-target-old", "repo-consumer-target", "https://github.com/acme/payments-deploy.git")
	commitActivationRepository(t, ctx, store, oldTarget, "repo-consumer-target")
	oldWork := claimActivationProjectorWork(t, ctx, queue, oldTarget.ScopeID, oldTarget.GenerationID)
	if err := queue.Ack(ctx, oldWork, projectorruntime.Result{}); err != nil {
		t.Fatal(err)
	}
	target := testfixtures.ActivationRepositoryFact("fact-consumer-target", "git:consumer-target",
		"gen-consumer-target", "repo-consumer-target", "https://github.com/acme/payments-deploy.git")
	target.ObservedAt = target.ObservedAt.Add(time.Hour)
	commitActivationRepository(t, ctx, store, target, "repo-consumer-target")
	targetWork := claimActivationProjectorWork(t, ctx, queue, target.ScopeID, target.GenerationID)
	return ctx, database, store, sourceWork, targetWork
}

// claimTargetReducerIntent claims reducer work until the exact target
// deployment_mapping row is returned, recording every other claim.
func claimTargetReducerIntent(t *testing.T, ctx context.Context, queue reducerqueue.ReducerQueue,
	scopeID, generationID string,
) reducercontract.Intent {
	t.Helper()
	claimed := make([]string, 0, 8)
	for attempt := 0; attempt < 8; attempt++ {
		intent, ok, err := queue.Claim(ctx)
		if err != nil {
			t.Fatalf("native reducer Claim: %v; prior=%v", err, claimed)
		}
		if !ok {
			break
		}
		claimed = append(claimed, intent.IntentID)
		if intent.ScopeID == scopeID && intent.GenerationID == generationID &&
			intent.Domain == reducer.DomainDeploymentMapping {
			return intent
		}
	}
	t.Fatalf("target reducer work not claimed; prior=%v", claimed)
	return reducercontract.Intent{}
}

func assertActivationTargetRetry(t *testing.T, ctx context.Context, database *sql.DB,
	scopeID, generationID, wantStatus, wantClass string,
) {
	t.Helper()
	var count int
	err := database.QueryRowContext(ctx, `SELECT count(*)
FROM fact_work_items
WHERE scope_id = $1 AND generation_id = $2
  AND stage = 'reducer' AND domain = 'deployment_mapping'
  AND status = $3 AND failure_class = $4`,
		scopeID, generationID, wantStatus, wantClass).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("target retry count=%d err=%v, want one", count, err)
	}
}

func assertActivationBackwardPhase(t *testing.T, ctx context.Context,
	database *sql.DB, work projector.ScopeGenerationWork, want bool,
) {
	t.Helper()
	var exists bool
	err := database.QueryRowContext(ctx, `SELECT EXISTS (
SELECT 1 FROM graph_projection_phase_state
WHERE scope_id = $1 AND acceptance_unit_id = $1
  AND source_run_id = $2 AND generation_id = $2
  AND keyspace = 'cross_repo_evidence'
  AND phase = 'backward_evidence_committed')`,
		work.Scope.ScopeID, work.Generation.GenerationID).Scan(&exists)
	if err != nil || exists != want {
		t.Fatalf("native phase exists=%v want=%v err=%v", exists, want, err)
	}
}

// activationQueueRow is a read-only row snapshot for field-preservation oracles.
func activationQueueRow(ctx context.Context, database *sql.DB, id string) (string, error) {
	var row string
	err := database.QueryRowContext(ctx,
		"SELECT row_to_json(work)::text FROM fact_work_items AS work WHERE work_item_id=$1", id).Scan(&row)
	return row, err
}
