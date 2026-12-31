// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func TestRelationshipStoreUpsertAndListAssertions(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	assertions := []relationships.Assertion{
		{
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-api",
			RelationshipType: relationships.RelProvisionsDependencyFor,
			Decision:         "assert",
			Reason:           "known provisioning link",
			Actor:            "admin",
		},
	}

	if err := store.UpsertAssertions(ctx, assertions); err != nil {
		t.Fatalf("UpsertAssertions: %v", err)
	}

	result, err := store.ListAssertions(ctx, nil)
	if err != nil {
		t.Fatalf("ListAssertions: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("len = %d, want 1", len(result))
	}
	if result[0].Decision != "assert" {
		t.Errorf("decision = %q", result[0].Decision)
	}
	if result[0].RelationshipType != relationships.RelProvisionsDependencyFor {
		t.Errorf("type = %q", result[0].RelationshipType)
	}
}

func TestRelationshipStoreUpsertAssertionsEmpty(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	if err := store.UpsertAssertions(ctx, nil); err != nil {
		t.Fatalf("UpsertAssertions(nil): %v", err)
	}
}

func TestRelationshipStoreListAssertionsByType(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	assertions := []relationships.Assertion{
		{
			SourceRepoID:     "repo-a",
			TargetRepoID:     "repo-b",
			RelationshipType: relationships.RelDeploysFrom,
			Decision:         "assert",
			Reason:           "deploy link",
			Actor:            "admin",
		},
		{
			SourceRepoID:     "repo-c",
			TargetRepoID:     "repo-d",
			RelationshipType: relationships.RelProvisionsDependencyFor,
			Decision:         "assert",
			Reason:           "infra link",
			Actor:            "admin",
		},
	}

	if err := store.UpsertAssertions(ctx, assertions); err != nil {
		t.Fatalf("UpsertAssertions: %v", err)
	}

	relType := relationships.RelDeploysFrom
	result, err := store.ListAssertions(ctx, &relType)
	if err != nil {
		t.Fatalf("ListAssertions: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("len = %d, want 1", len(result))
	}
	if result[0].RelationshipType != relationships.RelDeploysFrom {
		t.Errorf("type = %q", result[0].RelationshipType)
	}
}

func TestRelationshipStoreGenerationLifecycle(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	genID, err := store.CreateGeneration(ctx, "repo_deps", "run-001")
	if err != nil {
		t.Fatalf("CreateGeneration: %v", err)
	}
	if genID == "" {
		t.Fatal("genID is empty")
	}
	if !strings.HasPrefix(genID, "generation_") {
		t.Errorf("genID = %q, want generation_ prefix", genID)
	}

	if err := store.CommitGeneration(ctx, genID, "repo_deps"); err != nil {
		t.Fatalf("CommitGeneration: %v", err)
	}

	gen, ok := database.generations[genID]
	if !ok {
		t.Fatal("generation not found in db")
	}
	if gen.status != "active" {
		t.Errorf("status = %q, want active", gen.status)
	}
}

func TestRelationshipStoreUpsertAndGetResolved(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	genID, err := store.CreateGeneration(ctx, "repo_deps", "run-002")
	if err != nil {
		t.Fatalf("CreateGeneration: %v", err)
	}
	if err := store.CommitGeneration(ctx, genID, "repo_deps"); err != nil {
		t.Fatalf("CommitGeneration: %v", err)
	}

	resolved := []relationships.ResolvedRelationship{
		{
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-api",
			SourceEntityID:   "repo-infra",
			TargetEntityID:   "repo-api",
			RelationshipType: relationships.RelProvisionsDependencyFor,
			Confidence:       0.99,
			EvidenceCount:    3,
			Rationale:        "strong evidence",
			ResolutionSource: relationships.ResolutionSourceInferred,
			Details:          map[string]any{"evidence_kinds": []any{"TERRAFORM_APP_REPO"}},
		},
	}

	if _, err := store.UpsertResolved(ctx, genID, resolved); err != nil {
		t.Fatalf("UpsertResolved: %v", err)
	}

	result, err := store.GetResolvedRelationships(ctx, "repo_deps")
	if err != nil {
		t.Fatalf("GetResolvedRelationships: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("len = %d, want 1", len(result))
	}
	if result[0].Confidence != 0.99 {
		t.Errorf("confidence = %f", result[0].Confidence)
	}
	if result[0].ResolutionSource != relationships.ResolutionSourceInferred {
		t.Errorf("resolution_source = %q", result[0].ResolutionSource)
	}
}

func TestRelationshipStoreResolvedUpsertIgnoresIdentityConflict(t *testing.T) {
	t.Parallel()

	required := []string{
		"ON CONFLICT (",
		"generation_id",
		"COALESCE(source_entity_id, source_repo_id)",
		"COALESCE(target_entity_id, target_repo_id)",
		"relationship_type",
		") DO NOTHING",
	}
	for _, fragment := range required {
		if !strings.Contains(insertResolvedSQL, fragment) {
			t.Fatalf("insertResolvedSQL missing %q for identity conflict handling: %s", fragment, insertResolvedSQL)
		}
	}
	if strings.Contains(insertResolvedSQL, "ON CONFLICT (resolved_id) DO NOTHING") {
		t.Fatalf("insertResolvedSQL only handles primary-key conflicts, not resolved_relationships_identity_idx: %s", insertResolvedSQL)
	}
}

func TestRelationshipStoreActivateResolutionGenerationSupersedesOlderActiveGeneration(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	if err := store.ActivateResolutionGeneration(ctx, "gen-old", "repo_deps"); err != nil {
		t.Fatalf("ActivateResolutionGeneration(old): %v", err)
	}
	if err := store.ActivateResolutionGeneration(ctx, "gen-new", "repo_deps"); err != nil {
		t.Fatalf("ActivateResolutionGeneration(new): %v", err)
	}

	if got, want := database.generations["gen-old"].status, "superseded"; got != want {
		t.Fatalf("old generation status = %q, want %q", got, want)
	}
	if got, want := database.generations["gen-new"].status, "active"; got != want {
		t.Fatalf("new generation status = %q, want %q", got, want)
	}
}

func TestRelationshipStoreClaimFencedActivationRejectsLostClaim(t *testing.T) {
	t.Parallel()

	beginner := &fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		// The first exec is the #11256 rendezvous lock, the second the fenced activation.
		execResults: []sql.Result{fakeResult{}, zeroRowsResult{}},
	}}
	database := &beginner.fakeExecQueryer
	store := NewRelationshipStore(beginner)
	claimedAt := time.Date(2026, time.September, 14, 12, 0, 0, 0, time.UTC)
	err := store.ActivateResolutionGenerationForClaim(
		context.Background(), "gen-stale", "scope-stale", "intent-stale", claimedAt,
	)
	if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("ActivateResolutionGenerationForClaim() error = %v, want claim rejected", err)
	}
	if got, want := len(database.execs), 2; got != want {
		t.Fatalf("exec calls = %d, want %d (rendezvous lock, then the fenced activation)", got, want)
	}
	if !strings.Contains(database.execs[0].query, "pg_advisory_xact_lock") {
		t.Fatalf("first exec = %q, want the activation rendezvous lock before any row lock", database.execs[0].query)
	}
	query := database.execs[1].query
	for _, fragment := range []string{
		"FROM fact_work_items",
		"work_item_id = $5",
		"last_attempt_at = $6",
		"claim_until > clock_timestamp()",
		"FOR UPDATE",
		"FROM claimant",
	} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("claim-fenced activation query missing %q:\n%s", fragment, query)
		}
	}
}

func TestRelationshipStoreGetResolvedRelationshipsForGeneration(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	if err := store.ActivateResolutionGeneration(ctx, "gen-old", "repo_deps"); err != nil {
		t.Fatalf("ActivateResolutionGeneration(old): %v", err)
	}
	if _, err := store.UpsertResolved(ctx, "gen-old", []relationships.ResolvedRelationship{
		{
			SourceRepoID:     "repo-old",
			TargetRepoID:     "repo-api",
			SourceEntityID:   "repo-old",
			TargetEntityID:   "repo-api",
			RelationshipType: relationships.RelDeploysFrom,
			Confidence:       0.91,
			EvidenceCount:    1,
			Rationale:        "old",
			ResolutionSource: relationships.ResolutionSourceInferred,
		},
	}); err != nil {
		t.Fatalf("UpsertResolved(old): %v", err)
	}
	if err := store.ActivateResolutionGeneration(ctx, "gen-new", "repo_deps"); err != nil {
		t.Fatalf("ActivateResolutionGeneration(new): %v", err)
	}
	if _, err := store.UpsertResolved(ctx, "gen-new", []relationships.ResolvedRelationship{
		{
			SourceRepoID:     "repo-new",
			TargetRepoID:     "repo-api",
			SourceEntityID:   "repo-new",
			TargetEntityID:   "repo-api",
			RelationshipType: relationships.RelDeploysFrom,
			Confidence:       0.97,
			EvidenceCount:    2,
			Rationale:        "new",
			ResolutionSource: relationships.ResolutionSourceInferred,
		},
	}); err != nil {
		t.Fatalf("UpsertResolved(new): %v", err)
	}

	result, err := store.GetResolvedRelationshipsForGeneration(ctx, "repo_deps", "gen-new")
	if err != nil {
		t.Fatalf("GetResolvedRelationshipsForGeneration: %v", err)
	}
	if got, want := len(result), 1; got != want {
		t.Fatalf("len = %d, want %d", got, want)
	}
	if got, want := result[0].SourceRepoID, "repo-new"; got != want {
		t.Fatalf("source_repo_id = %q, want %q", got, want)
	}
}

func TestRelationshipStoreGetResolvedRelationshipsForRepos(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	if err := store.ActivateResolutionGeneration(ctx, "gen-infra", "scope-infra"); err != nil {
		t.Fatalf("ActivateResolutionGeneration(infra): %v", err)
	}
	if _, err := store.UpsertResolved(ctx, "gen-infra", []relationships.ResolvedRelationship{
		{
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-api",
			RelationshipType: relationships.RelProvisionsDependencyFor,
			Confidence:       0.94,
			EvidenceCount:    1,
			Rationale:        "infra provisions api",
			ResolutionSource: relationships.ResolutionSourceInferred,
			Details:          map[string]any{"evidence_kinds": []any{"TERRAFORM_ECS_SERVICE"}},
		},
		{
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-other",
			RelationshipType: relationships.RelProvisionsDependencyFor,
			Confidence:       0.90,
			EvidenceCount:    1,
			Rationale:        "unrelated",
			ResolutionSource: relationships.ResolutionSourceInferred,
		},
	}); err != nil {
		t.Fatalf("UpsertResolved(infra): %v", err)
	}

	if err := store.ActivateResolutionGeneration(ctx, "gen-delivery", "scope-delivery"); err != nil {
		t.Fatalf("ActivateResolutionGeneration(delivery): %v", err)
	}
	if _, err := store.UpsertResolved(ctx, "gen-delivery", []relationships.ResolvedRelationship{
		{
			SourceRepoID:     "repo-api",
			TargetRepoID:     "repo-payments",
			RelationshipType: relationships.RelDeploysFrom,
			Confidence:       0.96,
			EvidenceCount:    1,
			Rationale:        "api uses delivery workflow",
			ResolutionSource: relationships.ResolutionSourceInferred,
		},
	}); err != nil {
		t.Fatalf("UpsertResolved(delivery): %v", err)
	}

	result, err := store.GetResolvedRelationshipsForRepos(ctx, []string{"repo-api"})
	if err != nil {
		t.Fatalf("GetResolvedRelationshipsForRepos: %v", err)
	}
	if got, want := len(result), 2; got != want {
		t.Fatalf("len = %d, want %d", got, want)
	}
	if !hasResolvedRelationship(result, "repo-infra", "repo-api", relationships.RelProvisionsDependencyFor) {
		t.Fatalf("missing incoming provisioning relationship: %#v", result)
	}
	if !hasResolvedRelationship(result, "repo-api", "repo-payments", relationships.RelDeploysFrom) {
		t.Fatalf("missing outgoing deploys-from relationship: %#v", result)
	}
}

func TestRelationshipStoreUpsertEvidenceFacts(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	genID, err := store.CreateGeneration(ctx, "repo_deps", "run-003")
	if err != nil {
		t.Fatalf("CreateGeneration: %v", err)
	}

	evidence := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
			RelationshipType: relationships.RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-api",
			Confidence:       0.99,
			Rationale:        "app_repo match",
			Details:          map[string]any{"path": "main.tf"},
		},
	}

	if err := store.UpsertEvidenceFacts(ctx, genID, evidence); err != nil {
		t.Fatalf("UpsertEvidenceFacts: %v", err)
	}
	if len(database.evidenceFacts) != 1 {
		t.Errorf("evidence count = %d, want 1", len(database.evidenceFacts))
	}
}

func TestRelationshipStoreUpsertEvidenceFactsUsesStableContentIdentity(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	genID, err := store.CreateGeneration(ctx, "repo_deps", "run-003b")
	if err != nil {
		t.Fatalf("CreateGeneration: %v", err)
	}

	evidenceA := relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
		RelationshipType: relationships.RelProvisionsDependencyFor,
		SourceRepoID:     "repo-infra",
		TargetRepoID:     "repo-api",
		Confidence:       0.99,
		Rationale:        "app_repo match",
		Details:          map[string]any{"path": "main.tf"},
	}
	evidenceB := relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformModuleSource,
		RelationshipType: relationships.RelUsesModule,
		SourceRepoID:     "repo-app",
		TargetRepoID:     "repo-module",
		Confidence:       0.97,
		Rationale:        "module source match",
		Details:          map[string]any{"source": "github.com/acme/repo-module"},
	}

	if err := store.UpsertEvidenceFacts(ctx, genID, []relationships.EvidenceFact{evidenceA, evidenceB}); err != nil {
		t.Fatalf("UpsertEvidenceFacts(first): %v", err)
	}
	if err := store.UpsertEvidenceFacts(ctx, genID, []relationships.EvidenceFact{evidenceB, evidenceA}); err != nil {
		t.Fatalf("UpsertEvidenceFacts(second): %v", err)
	}

	if got, want := len(database.evidenceFacts), 2; got != want {
		t.Fatalf("evidence count after reordered replay = %d, want %d", got, want)
	}
}

func TestRelationshipStoreUpsertEvidenceFactsDedupesRepeatedInput(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	genID, err := store.CreateGeneration(ctx, "repo_deps", "run-003c")
	if err != nil {
		t.Fatalf("CreateGeneration: %v", err)
	}

	evidence := relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindKustomizeResource,
		RelationshipType: relationships.RelDeploysFrom,
		SourceRepoID:     "repo-kustomize",
		TargetRepoID:     "repo-api",
		Confidence:       0.90,
		Rationale:        "Kustomize resources source deployment config from the target repository",
		Details: map[string]any{
			"path":          "overlays/prod/kustomization.yaml",
			"matched_alias": "api",
			"matched_value": "../../base/api",
			"extractor":     "kustomize",
		},
	}

	if err := store.UpsertEvidenceFacts(ctx, genID, []relationships.EvidenceFact{evidence, evidence}); err != nil {
		t.Fatalf("UpsertEvidenceFacts: %v", err)
	}

	if got, want := len(database.evidenceFacts), 1; got != want {
		t.Fatalf("evidence count = %d, want %d", got, want)
	}
	if got, want := database.insertCounts["relationship_evidence_facts"], 1; got != want {
		t.Fatalf("relationship evidence insert count = %d, want %d", got, want)
	}
}

func TestRelationshipStoreUpsertCandidates(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	genID, err := store.CreateGeneration(ctx, "repo_deps", "run-004")
	if err != nil {
		t.Fatalf("CreateGeneration: %v", err)
	}

	candidates := []relationships.Candidate{
		{
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-api",
			SourceEntityID:   "repo-infra",
			TargetEntityID:   "repo-api",
			RelationshipType: relationships.RelProvisionsDependencyFor,
			Confidence:       0.99,
			EvidenceCount:    2,
			Rationale:        "aggregate",
			Details:          map[string]any{"evidence_kinds": []any{"TERRAFORM_APP_REPO"}},
		},
	}

	if err := store.UpsertCandidates(ctx, genID, candidates); err != nil {
		t.Fatalf("UpsertCandidates: %v", err)
	}
	if len(database.candidates) != 1 {
		t.Errorf("candidate count = %d, want 1", len(database.candidates))
	}
}

func TestRelationshipStoreEmptyUpserts(t *testing.T) {
	t.Parallel()

	database := newRelationshipTestDB()
	store := NewRelationshipStore(database)
	ctx := context.Background()

	if err := store.UpsertEvidenceFacts(ctx, "gen-1", nil); err != nil {
		t.Errorf("UpsertEvidenceFacts(nil): %v", err)
	}
	if err := store.UpsertCandidates(ctx, "gen-1", nil); err != nil {
		t.Errorf("UpsertCandidates(nil): %v", err)
	}
	if _, err := store.UpsertResolved(ctx, "gen-1", nil); err != nil {
		t.Errorf("UpsertResolved(nil): %v", err)
	}
}

func TestRelationshipSchemaSQL(t *testing.T) {
	t.Parallel()

	schema := RelationshipSchemaSQL()
	for _, table := range []string{
		"relationship_assertions",
		"relationship_generations",
		"relationship_evidence_facts",
		"relationship_candidates",
		"resolved_relationships",
	} {
		if !strings.Contains(schema, table) {
			t.Errorf("missing table %q in schema", table)
		}
	}
}

// -- test helpers --

type generationRecord struct {
	scope       string
	runID       string
	status      string
	activatedAt *time.Time
}

type evidenceRecord struct {
	generationID   string
	evidenceKind   string
	relType        string
	sourceRepoID   string
	targetRepoID   string
	sourceEntityID string
	targetEntityID string
	confidence     float64
	rationale      string
	details        map[string]any
}

type candidateRecord struct {
	generationID   string
	sourceRepoID   string
	targetRepoID   string
	sourceEntityID string
	targetEntityID string
	relType        string
	confidence     float64
	evidenceCount  int
	rationale      string
	details        map[string]any
}

type resolvedRecord struct {
	generationID     string
	sourceRepoID     string
	targetRepoID     string
	sourceEntityID   string
	targetEntityID   string
	relType          string
	confidence       float64
	evidenceCount    int
	rationale        string
	resolutionSource string
	details          map[string]any
}

type assertionRecord struct {
	sourceRepoID   string
	targetRepoID   string
	sourceEntityID string
	targetEntityID string
	relType        string
	decision       string
	reason         string
	actor          string
	updatedAt      time.Time
}

// relationshipTestDB is an in-memory mock of ExecQueryer for relationship
// store unit testing.
type relationshipTestDB struct {
	assertions    map[string]assertionRecord
	generations   map[string]generationRecord
	evidenceFacts map[string]evidenceRecord
	candidates    map[string]candidateRecord
	resolved      map[string]resolvedRecord
	insertCounts  map[string]int
	scopes        map[string]scopeRecord
	workItems     []workItemRecord
}

// workItemRecord models the fact_work_items columns the completeness gate
// reads to tell "resolution forthcoming" from "never resolves": only a live
// reducer deployment_mapping item can still create the scope's generation
// row, so only it keeps a row-less scope holding the gate.
type workItemRecord struct {
	scopeID string
	stage   string
	domain  string
	status  string
}

// liveWorkItemStatus reports whether a fact_work_items status is non-terminal
// queue work: the same pending/claimed/running/retrying set the claim paths
// treat as live. Terminal rows (succeeded, superseded, dead_letter) can no
// longer create a generation row.
func liveWorkItemStatus(status string) bool {
	switch status {
	case "pending", "claimed", "running", "retrying":
		return true
	default:
		return false
	}
}

// scopeRecord models the ingestion_scopes columns the completeness gate reads:
// only status and the current generation participate.
type scopeRecord struct {
	status             string
	activeGenerationID string
}

func newRelationshipTestDB() *relationshipTestDB {
	return &relationshipTestDB{
		assertions:    make(map[string]assertionRecord),
		generations:   make(map[string]generationRecord),
		evidenceFacts: make(map[string]evidenceRecord),
		candidates:    make(map[string]candidateRecord),
		resolved:      make(map[string]resolvedRecord),
		insertCounts:  make(map[string]int),
		scopes:        make(map[string]scopeRecord),
	}
}

func (database *relationshipTestDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	switch {
	case strings.Contains(query, "INSERT INTO relationship_assertions"):
		database.insertCounts["relationship_assertions"]++
		now := args[9].(time.Time)
		srcEntity := nullableToString(args[3])
		tgtEntity := nullableToString(args[4])
		database.assertions[args[0].(string)] = assertionRecord{
			sourceRepoID:   args[1].(string),
			targetRepoID:   args[2].(string),
			sourceEntityID: srcEntity,
			targetEntityID: tgtEntity,
			relType:        args[5].(string),
			decision:       args[6].(string),
			reason:         args[7].(string),
			actor:          args[8].(string),
			updatedAt:      now,
		}
		return proofResult{}, nil

	case strings.Contains(query, "pg_advisory_xact_lock"):
		// The #11256 activation rendezvous lock; the fake has no lock table.
		return proofResult{}, nil

	case strings.Contains(query, "INSERT INTO relationship_generations"):
		database.insertCounts["relationship_generations"]++
		if strings.Contains(query, "run_id") {
			runID := ""
			if args[2] != nil {
				runID = args[2].(string)
			}
			database.generations[args[0].(string)] = generationRecord{
				scope:  args[1].(string),
				runID:  runID,
				status: "pending",
			}
			return proofResult{}, nil
		}
		scope := args[1].(string)
		for id, gen := range database.generations {
			if gen.scope != scope || id == args[0].(string) || gen.status != "active" {
				continue
			}
			gen.status = "superseded"
			database.generations[id] = gen
		}
		database.generations[args[0].(string)] = generationRecord{
			scope:  scope,
			status: "active",
		}
		return proofResult{}, nil

	case strings.Contains(query, "UPDATE relationship_generations"):
		genID := args[1].(string)
		scope := args[2].(string)
		for id, gen := range database.generations {
			if gen.scope != scope || id == genID || gen.status != "active" {
				continue
			}
			gen.status = "superseded"
			database.generations[id] = gen
		}
		if gen, ok := database.generations[genID]; ok {
			now := args[0].(time.Time)
			gen.status = "active"
			gen.activatedAt = &now
			database.generations[genID] = gen
		}
		return proofResult{}, nil

	case strings.Contains(query, "INSERT INTO relationship_evidence_facts"):
		database.insertCounts["relationship_evidence_facts"]++
		details := parseJSONBytes(args[10])
		database.evidenceFacts[args[0].(string)] = evidenceRecord{
			generationID:   args[1].(string),
			evidenceKind:   args[2].(string),
			relType:        args[3].(string),
			sourceRepoID:   nullableToString(args[4]),
			targetRepoID:   nullableToString(args[5]),
			sourceEntityID: nullableToString(args[6]),
			targetEntityID: nullableToString(args[7]),
			confidence:     args[8].(float64),
			rationale:      args[9].(string),
			details:        details,
		}
		return proofResult{}, nil

	case strings.Contains(query, "INSERT INTO relationship_candidates"):
		database.insertCounts["relationship_candidates"]++
		details := parseJSONBytes(args[10])
		database.candidates[args[0].(string)] = candidateRecord{
			generationID:   args[1].(string),
			sourceRepoID:   nullableToString(args[2]),
			targetRepoID:   nullableToString(args[3]),
			sourceEntityID: nullableToString(args[4]),
			targetEntityID: nullableToString(args[5]),
			relType:        args[6].(string),
			confidence:     args[7].(float64),
			evidenceCount:  args[8].(int),
			rationale:      args[9].(string),
			details:        details,
		}
		return proofResult{}, nil

	case strings.Contains(query, "INSERT INTO resolved_relationships"):
		details := parseJSONBytes(args[11])
		database.resolved[args[0].(string)] = resolvedRecord{
			generationID:     args[1].(string),
			sourceRepoID:     nullableToString(args[2]),
			targetRepoID:     nullableToString(args[3]),
			sourceEntityID:   nullableToString(args[4]),
			targetEntityID:   nullableToString(args[5]),
			relType:          args[6].(string),
			confidence:       args[7].(float64),
			evidenceCount:    args[8].(int),
			rationale:        args[9].(string),
			resolutionSource: args[10].(string),
			details:          details,
		}
		return proofResult{}, nil

	default:
		return nil, fmt.Errorf("unexpected exec query: %s", query)
	}
}

func (database *relationshipTestDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch {
	case strings.Contains(query, "FROM relationship_assertions") && strings.Contains(query, "WHERE relationship_type"):
		relType := args[0].(string)
		return database.queryAssertions(func(a assertionRecord) bool {
			return a.relType == relType
		}), nil

	case strings.Contains(query, "FROM relationship_assertions"):
		return database.queryAssertions(func(_ assertionRecord) bool { return true }), nil

	case strings.Contains(query, "WITH fence AS MATERIALIZED"):
		return database.queryResolvedForReposWithCorpusFence(args), nil

	case strings.Contains(query, "SELECT s.scope_id"):
		return newRelationshipRows(database.incompleteActiveScopeRows()), nil

	case strings.Contains(query, "FROM ingestion_scopes"):
		return newRelationshipRows([][]any{{database.activeScopeGenerationsComplete()}}), nil

	case strings.Contains(query, "FROM relationship_generations") && strings.Contains(query, "status = 'active'"):
		generationID := args[0].(string)
		if gen, ok := database.generations[generationID]; ok && gen.status == "active" {
			return newRelationshipRows([][]any{{int64(1)}}), nil
		}
		return newRelationshipRows(nil), nil

	case strings.Contains(query, "FROM resolved_relationships") && strings.Contains(query, "r.source_repo_id IN"):
		repoIDs := make(map[string]struct{}, len(args))
		for _, arg := range args {
			if repoID, ok := arg.(string); ok {
				repoIDs[repoID] = struct{}{}
			}
		}
		return database.queryResolvedForRepos(repoIDs), nil

	case strings.Contains(query, "FROM resolved_relationships") && strings.Contains(query, "g.generation_id = $2"):
		scopeID := args[0].(string)
		generationID := args[1].(string)
		return database.queryResolved(scopeID, generationID), nil

	case strings.Contains(query, "FROM resolved_relationships"):
		scopeID := args[0].(string)
		return database.queryResolved(scopeID, ""), nil

	case strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened"):
		// #10876: the activation/commit wakes parked waits in the same
		// transaction. No waits are parked in these fixtures, so the wake
		// is a no-op (0, 0). Matched by the waiting-table name plus the
		// reopen CTE so a genuinely unknown statement still falls through
		// to the error below.
		return &waitingWakeCountRows{}, nil

	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

// activeScopeGenerationsComplete evaluates the completeness-gate predicate over
// fake state with the same semantics as the shipped SQL: an active scope
// holds the gate while its current generation has a non-active row, or while
// it has no row but live reducer deployment_mapping work is still
// outstanding. A row-less scope with no live resolution work never holds the
// gate: no row can appear for it, and the by-repos read cannot see it.
// Retired scopes and superseded generations never hold the gate.
func (database *relationshipTestDB) activeScopeGenerationsComplete() bool {
	for scopeID, scope := range database.scopes {
		if scope.status != "active" {
			continue
		}
		hasRow := false
		rowActive := false
		for generationID, gen := range database.generations {
			if gen.scope == scopeID && generationID == scope.activeGenerationID {
				hasRow = true
				rowActive = gen.status == "active"
				break
			}
		}
		if hasRow {
			if !rowActive {
				return false
			}
			continue
		}
		for _, item := range database.workItems {
			if item.scopeID == scopeID && item.stage == "reducer" &&
				item.domain == "deployment_mapping" && liveWorkItemStatus(item.status) {
				return false
			}
		}
	}
	return true
}

// incompleteActiveScopeRows lists the fake scopes holding the completeness
// gate with the same per-scope predicate as activeScopeGenerationsComplete,
// sorted for stable assertions (mirrors the listing query's ORDER BY).
func (database *relationshipTestDB) incompleteActiveScopeRows() [][]any {
	var ids []string
	for scopeID, scope := range database.scopes {
		if scope.status != "active" {
			continue
		}
		hasRow := false
		rowActive := false
		for generationID, gen := range database.generations {
			if gen.scope == scopeID && generationID == scope.activeGenerationID {
				hasRow = true
				rowActive = gen.status == "active"
				break
			}
		}
		if hasRow {
			if !rowActive {
				ids = append(ids, scopeID)
			}
			continue
		}
		for _, item := range database.workItems {
			if item.scopeID == scopeID && item.stage == "reducer" &&
				item.domain == "deployment_mapping" && liveWorkItemStatus(item.status) {
				ids = append(ids, scopeID)
				break
			}
		}
	}
	sort.Strings(ids)
	rows := make([][]any, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, []any{id})
	}
	return rows
}

func (database *relationshipTestDB) queryAssertions(filter func(assertionRecord) bool) *relationshipRows {
	var rows [][]any
	// Sort by updatedAt for deterministic ordering.
	type kv struct {
		key string
		val assertionRecord
	}
	sorted := make([]kv, 0, len(database.assertions))
	for k, v := range database.assertions {
		sorted = append(sorted, kv{k, v})
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].val.updatedAt.Before(sorted[j].val.updatedAt)
	})
	for _, item := range sorted {
		a := item.val
		if !filter(a) {
			continue
		}
		srcEntity := a.sourceEntityID
		if srcEntity == "" {
			srcEntity = a.sourceRepoID
		}
		tgtEntity := a.targetEntityID
		if tgtEntity == "" {
			tgtEntity = a.targetRepoID
		}
		rows = append(rows, []any{
			a.sourceRepoID, a.targetRepoID,
			srcEntity, tgtEntity,
			a.relType, a.decision, a.reason, a.actor,
		})
	}
	return newRelationshipRows(rows)
}

func (database *relationshipTestDB) queryResolved(scopeID string, generationID string) *relationshipRows {
	// Find active generation for scope.
	var activeGenID string
	if generationID != "" {
		activeGenID = generationID
	} else {
		for genID, gen := range database.generations {
			if gen.scope == scopeID && gen.status == "active" {
				activeGenID = genID
				break
			}
		}
	}
	if activeGenID == "" {
		return newRelationshipRows(nil)
	}

	var rows [][]any
	type kv struct {
		key string
		val resolvedRecord
	}
	sorted := make([]kv, 0, len(database.resolved))
	for k, v := range database.resolved {
		sorted = append(sorted, kv{k, v})
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].key < sorted[j].key
	})
	for _, item := range sorted {
		r := item.val
		if r.generationID != activeGenID {
			continue
		}
		rows = append(rows, resolvedRecordRow(r))
	}
	return newRelationshipRows(rows)
}

func (database *relationshipTestDB) queryResolvedForRepos(repoIDs map[string]struct{}) *relationshipRows {
	var rows [][]any
	type kv struct {
		key string
		val resolvedRecord
	}
	sorted := make([]kv, 0, len(database.resolved))
	for k, v := range database.resolved {
		sorted = append(sorted, kv{k, v})
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].key < sorted[j].key
	})
	for _, item := range sorted {
		r := item.val
		gen, ok := database.generations[r.generationID]
		if !ok || gen.status != "active" {
			continue
		}
		if _, sourceMatch := repoIDs[r.sourceRepoID]; !sourceMatch {
			if _, targetMatch := repoIDs[r.targetRepoID]; !targetMatch {
				continue
			}
		}
		rows = append(rows, resolvedRecordRow(r))
	}
	return newRelationshipRows(rows)
}

// queryResolvedForReposWithCorpusFence mirrors the fused fence-and-read
// statement's result shape: every row leads with the fence verdict, and an
// incomplete corpus or an empty match yields one filler row with NULL
// relationship columns (confidence and evidence_count COALESCEd to zero).
func (database *relationshipTestDB) queryResolvedForReposWithCorpusFence(args []any) *relationshipRows {
	complete := database.activeScopeGenerationsComplete()
	filler := [][]any{{complete, nil, nil, nil, nil, nil, 0.0, 0, "", "", nil}}
	if !complete {
		return newRelationshipRows(filler)
	}
	repoIDs := make(map[string]struct{}, len(args))
	for _, arg := range args {
		if repoID, ok := arg.(string); ok {
			repoIDs[repoID] = struct{}{}
		}
	}
	matched := database.queryResolvedForRepos(repoIDs).data
	if len(matched) == 0 {
		return newRelationshipRows(filler)
	}
	rows := make([][]any, 0, len(matched))
	for _, row := range matched {
		rows = append(rows, append([]any{true}, row...))
	}
	return newRelationshipRows(rows)
}

func resolvedRecordRow(r resolvedRecord) []any {
	srcEntity := r.sourceEntityID
	if srcEntity == "" {
		srcEntity = r.sourceRepoID
	}
	tgtEntity := r.targetEntityID
	if tgtEntity == "" {
		tgtEntity = r.targetRepoID
	}
	detailsBytes, _ := json.Marshal(r.details)
	return []any{
		r.sourceRepoID, r.targetRepoID,
		srcEntity, tgtEntity,
		r.relType, r.confidence, r.evidenceCount,
		r.rationale, r.resolutionSource, detailsBytes,
	}
}

func nullableToString(v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func parseJSONBytes(v any) map[string]any {
	b, ok := v.([]byte)
	if !ok {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}

func hasResolvedRelationship(
	values []relationships.ResolvedRelationship,
	sourceRepoID string,
	targetRepoID string,
	relationshipType relationships.RelationshipType,
) bool {
	for _, value := range values {
		if value.SourceRepoID == sourceRepoID &&
			value.TargetRepoID == targetRepoID &&
			value.RelationshipType == relationshipType {
			return true
		}
	}
	return false
}

// relationshipRows implements the Rows interface for relationship test queries.
type relationshipRows struct {
	data [][]any
	idx  int
}

func newRelationshipRows(data [][]any) *relationshipRows {
	return &relationshipRows{data: data, idx: -1}
}

func (r *relationshipRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}

func (r *relationshipRows) Scan(dest ...any) error {
	if r.idx < 0 || r.idx >= len(r.data) {
		return fmt.Errorf("scan out of range")
	}
	row := r.data[r.idx]
	if len(dest) != len(row) {
		return fmt.Errorf("scan: got %d dest, have %d cols", len(dest), len(row))
	}
	for i, val := range row {
		switch d := dest[i].(type) {
		case *string:
			if val == nil {
				*d = ""
			} else {
				*d = val.(string)
			}
		case *float64:
			*d = val.(float64)
		case *bool:
			*d = val.(bool)
		case *int:
			*d = val.(int)
		case *int64:
			*d = val.(int64)
		case *time.Time:
			*d = val.(time.Time)
		case *[]byte:
			if b, ok := val.([]byte); ok {
				*d = b
			}
		case *sql.NullString:
			if val == nil {
				d.Valid = false
			} else {
				d.String = val.(string)
				d.Valid = true
			}
		default:
			return fmt.Errorf("unsupported scan dest type %T", dest[i])
		}
	}
	return nil
}

func (r *relationshipRows) Err() error   { return nil }
func (r *relationshipRows) Close() error { return nil }

var relationshipTestSeamIdentifier = regexp.MustCompile(`\b(WithActivationLockTimeout|WithSkipPostCommitWake)\b`)

const relationshipTestSeamDefinition = "internal/storage/postgres/relationship/store.go"

func relationshipTestSeamCallers(sources map[string][]byte) []string {
	var callers []string
	for path, body := range sources {
		if strings.HasSuffix(path, "_test.go") || path == relationshipTestSeamDefinition {
			continue
		}
		if relationshipTestSeamIdentifier.Match(body) {
			callers = append(callers, path)
		}
	}
	sort.Strings(callers)
	return callers
}

func TestRelationshipStoreTestOnlyMutatorsGuardNonTestCalls(t *testing.T) {
	t.Parallel()

	store := NewRelationshipStore(newRelationshipTestDB())
	if got := store.WithActivationLockTimeout(3 * time.Second); got != store || store.activationLockTimeout != 3*time.Second {
		t.Fatalf("WithActivationLockTimeout = %v, timeout = %v, want store and 3s", got, store.activationLockTimeout)
	}
	if got := store.WithSkipPostCommitWake(); got != store || !store.skipPostCommitWake {
		t.Fatalf("WithSkipPostCommitWake = %v, skip = %v, want store and true", got, store.skipPostCommitWake)
	}

	requireTestOnly("WithSkipPostCommitWake", true)

	for _, name := range []string{"WithActivationLockTimeout", "WithSkipPostCommitWake"} {
		t.Run(name+"_panics_outside_tests", func(t *testing.T) {
			t.Parallel()
			defer func() {
				r := recover()
				want := fmt.Sprintf("relationship.%s is test-only", name)
				if r != want {
					t.Fatalf("panic = %v, want %q", r, want)
				}
			}()
			requireTestOnly(name, false)
		})
	}
}

func TestRelationshipTestSeamsHaveNoNonTestCallers(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..", "..", "..")
	sources := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "node_modules", ".git", "vendor", "testdata":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		sources[filepath.ToSlash(rel)] = body
		return nil
	})
	if err != nil {
		t.Fatalf("walk module: %v", err)
	}
	if _, ok := sources[relationshipTestSeamDefinition]; !ok {
		t.Fatalf("census did not find %s: walk root is wrong", relationshipTestSeamDefinition)
	}
	if callers := relationshipTestSeamCallers(sources); len(callers) != 0 {
		t.Fatalf("non-test files reference relationship test-only seams: %v", callers)
	}
}

func TestRelationshipTestSeamCensusFlagsSeededCaller(t *testing.T) {
	t.Parallel()

	clean := map[string][]byte{
		relationshipTestSeamDefinition:                         []byte("func (s *RelationshipStore) WithSkipPostCommitWake() *RelationshipStore { return s }"),
		"internal/storage/postgres/requeue_postcommit_test.go": []byte("store.WithSkipPostCommitWake()"),
		"internal/storage/postgres/interleave_live_test.go":    []byte("store.WithActivationLockTimeout(time.Second)"),
		"internal/storage/postgres/writer.go":                  []byte("store.WithInstruments(nil)"),
	}
	if got := relationshipTestSeamCallers(clean); len(got) != 0 {
		t.Fatalf("clean tree reported callers %v", got)
	}
	for name, body := range map[string]string{
		"skip_post_commit_wake":   "store.WithSkipPostCommitWake()",
		"activation_lock_timeout": "store.WithActivationLockTimeout(time.Second)",
	} {
		seeded := map[string][]byte{
			relationshipTestSeamDefinition:        clean[relationshipTestSeamDefinition],
			"internal/app/reducer/wiring_prod.go": []byte(body),
		}
		if got := relationshipTestSeamCallers(seeded); len(got) != 1 || got[0] != "internal/app/reducer/wiring_prod.go" {
			t.Errorf("%s: callers = %v, want seeded production file", name, got)
		}
	}
}
