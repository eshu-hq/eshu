// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package tfstate_test

import (
	"context"
	"log/slog"
	"testing"

	canonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type boltSchemaExecutor struct {
	runner *testkit.BoltRetractRunner
}

func (e boltSchemaExecutor) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return e.runner.RunCypherGroup(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func openTracksStateBoltRunner(ctx context.Context, t *testing.T) *testkit.BoltRetractRunner {
	t.Helper()
	runner := testkit.OpenBoltRunner(t)
	if err := graph.EnsureSchema(ctx, boltSchemaExecutor{runner: runner}, slog.New(slog.DiscardHandler)); err != nil {
		runner.Close(context.Background())
		t.Fatalf("ensure neo4j schema: %v", err)
	}
	return runner
}

type liveTracksStateOwnershipResolver struct {
	answers map[string]struct {
		repoID     string
		backendUID string
		outcome    canonical.TerraformStateOwnershipOutcome
	}
}

func (r liveTracksStateOwnershipResolver) ResolveOwningRepoID(
	_ context.Context, backendKind, locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	ans := r.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func (r liveTracksStateOwnershipResolver) ResolveOwningBackend(
	_ context.Context, backendKind, locatorHash string,
) (string, string, canonical.TerraformStateOwnershipOutcome) {
	ans := r.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.backendUID, ans.outcome
}

// TestCanonicalNodeWriterBroadensMatchesStateAndLinksTracksStateLive proves
// the #12220 end-to-end projection contract against Neo4j:
//   - root resources get MATCHES_STATE with resolution_method = "exact_address"
//   - local module count/for_each indexed resources get MATCHES_STATE with
//     resolution_method = "resolved_module_address"
//   - external registry module resources get 0 MATCHES_STATE edges and still
//     link (:TerraformBackend)-[:TRACKS_STATE]->(:TerraformStateResource)
//   - ambiguous multi-root monorepo collisions fail closed (0 MATCHES_STATE)
//   - TRACKS_STATE anchors solely on the owning TerraformBackend UID without
//     fanning out to sibling TerraformBackend nodes in the same monorepo.
func TestCanonicalNodeWriterBroadensMatchesStateAndLinksTracksStateLive(t *testing.T) {
	ctx := context.Background()
	runner := openTracksStateBoltRunner(ctx, t)
	t.Cleanup(func() { runner.Close(context.Background()) })

	const (
		monoRepoID        = "repo-12220-live-mono"
		backendProdUID    = "backend-12220-live-prod"
		backendStagingUID = "backend-12220-live-staging"
		locatorHash       = "scope-12220-live-prod"
		scopeID           = "state_snapshot:s3:scope-12220-live-prod"
		uidRoot           = "tf-state-12220-root"
		uidModIdx0        = "tf-state-12220-mod-0"
		uidModIdx1        = "tf-state-12220-mod-1"
		uidModNum0        = "tf-state-12220-mod-num0"
		uidModKey         = "tf-state-12220-mod-key"
		uidExtReg         = "tf-state-12220-ext"
		uidCollision      = "tf-state-12220-collision"
	)

	cleanup := func() {
		if err := testkit.BoltWriteStatement(
			context.Background(), runner,
			`MATCH (n) WHERE (n:TerraformBackend AND n.uid IN $backend_uids) OR (n:TerraformResource AND n.repo_id = $repo_id) OR (n:TerraformStateResource AND n.uid IN $state_uids) DETACH DELETE n`,
			map[string]any{
				"backend_uids": []string{backendProdUID, backendStagingUID},
				"repo_id":      monoRepoID,
				"state_uids":   []string{uidRoot, uidModIdx0, uidModIdx1, uidModNum0, uidModKey, uidExtReg, uidCollision},
			},
		); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := testkit.BoltWriteStatement(ctx, runner,
		`CREATE (:TerraformBackend {uid: $prod_uid, name: 's3', repo_id: $repo_id, backend_kind: 's3', path: 'envs/prod/backend.tf', line_number: 2}),
		        (:TerraformBackend {uid: $staging_uid, name: 's3', repo_id: $repo_id, backend_kind: 's3', path: 'envs/staging/backend.tf', line_number: 2}),
		        (:TerraformResource {repo_id: $repo_id, name: 'aws_vpc.main', path: 'envs/prod/main.tf', line_number: 1}),
		        (:TerraformResource {repo_id: $repo_id, name: 'aws_subnet.private', path: 'modules/vpc/subnets.tf', line_number: 1}),
		        (:TerraformResource {repo_id: $repo_id, name: 'aws_route53_record.api', path: 'modules/dns/records.tf', line_number: 1}),
		        (:TerraformResource {repo_id: $repo_id, name: 'aws_security_group.shared', path: 'envs/prod/sg.tf', line_number: 1}),
		        (:TerraformResource {repo_id: $repo_id, name: 'aws_security_group.shared', path: 'envs/staging/sg.tf', line_number: 1})`,
		map[string]any{
			"prod_uid":    backendProdUID,
			"staging_uid": backendStagingUID,
			"repo_id":     monoRepoID,
		},
	); err != nil {
		t.Fatalf("seed monorepo nodes: %v", err)
	}

	resolver := liveTracksStateOwnershipResolver{
		answers: map[string]struct {
			repoID     string
			backendUID string
			outcome    canonical.TerraformStateOwnershipOutcome
		}{
			"s3:" + locatorHash: {
				repoID:     monoRepoID,
				backendUID: backendProdUID,
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
		},
	}

	writer := canonicalwriter.NewCanonicalNodeWriter(&testkit.BoltExecutor{Runner: runner}, 500, nil).
		WithTerraformStateOwnershipResolver(resolver).
		WithTerraformStateConfigMatchResolver(boltConfigMatchResolver{runner: runner})

	baseRow := func(uid, addr, resType, name string) canonical.TerraformStateResourceRow {
		return canonical.TerraformStateResourceRow{
			UID:              uid,
			Address:          addr,
			Mode:             "managed",
			ResourceType:     resType,
			Name:             name,
			BackendKind:      "s3",
			ScopeLocatorHash: locatorHash,
			LocatorHash:      locatorHash,
			SourceConfidence: facts.SourceConfidenceObserved,
			CollectorKind:    "terraform_state",
		}
	}

	mat := canonical.CanonicalMaterialization{
		ScopeID:         scopeID,
		GenerationID:    "gen-12220-live-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{
			baseRow(uidRoot, "aws_vpc.main", "aws_vpc", "main"),
			baseRow(uidModIdx0, `module.vpc["primary"].aws_subnet.private[index:0]`, "aws_subnet", "private"),
			baseRow(uidModIdx1, `module.vpc["primary"].aws_subnet.private[index:1]`, "aws_subnet", "private"),
			baseRow(uidModNum0, "module.vpc.aws_subnet.private[0]", "aws_subnet", "private"),
			baseRow(uidModKey, `module.dns["prod.us"].aws_route53_record.api[key:a1b2c3d4]`, "aws_route53_record", "api"),
			baseRow(uidExtReg, "module.eks.aws_iam_role.this[0]", "aws_iam_role", "this"),
			baseRow(uidCollision, "module.shared.aws_security_group.shared", "aws_security_group", "shared"),
		},
	}

	if err := writer.Write(ctx, mat); err != nil {
		t.Fatalf("Write: %v", err)
	}

	assertMatch := func(stateUID string, wantCount int, wantMethod string) {
		t.Helper()
		rows, err := runner.RunCypher(
			ctx,
			`MATCH (:TerraformResource)-[e:MATCHES_STATE]->(s:TerraformStateResource {uid: $uid}) RETURN e.resolution_method AS method`,
			map[string]any{"uid": stateUID},
		)
		if err != nil {
			t.Fatalf("query MATCHES_STATE for %s: %v", stateUID, err)
		}
		if len(rows) != wantCount {
			t.Fatalf("%s MATCHES_STATE count = %d, want %d: %#v", stateUID, len(rows), wantCount, rows)
		}
		if wantCount == 1 && rows[0]["method"] != wantMethod {
			t.Fatalf("%s MATCHES_STATE resolution_method = %#v, want %q", stateUID, rows[0]["method"], wantMethod)
		}
	}
	assertMatch(uidRoot, 1, "exact_address")
	assertMatch(uidModIdx0, 1, "resolved_module_address")
	assertMatch(uidModIdx1, 1, "resolved_module_address")
	assertMatch(uidModNum0, 1, "resolved_module_address")
	assertMatch(uidModKey, 1, "resolved_module_address")
	assertMatch(uidExtReg, 0, "")
	assertMatch(uidCollision, 0, "")

	prodTracks, err := testkit.BoltCount(
		ctx, runner,
		`MATCH (b:TerraformBackend {uid: $backend_uid})-[e:TRACKS_STATE]->(s:TerraformStateResource) WHERE s.uid IN $uids RETURN count(e) AS count`,
		map[string]any{"backend_uid": backendProdUID, "uids": []string{uidRoot, uidModIdx0, uidModIdx1, uidModNum0, uidModKey, uidExtReg, uidCollision}},
	)
	if err != nil {
		t.Fatalf("count prod TRACKS_STATE: %v", err)
	}
	if prodTracks != 7 {
		t.Fatalf("prod backend TRACKS_STATE count = %d, want 7", prodTracks)
	}

	stagingTracks, err := testkit.BoltCount(
		ctx, runner,
		`MATCH (b:TerraformBackend {uid: $backend_uid})-[e:TRACKS_STATE]->(s:TerraformStateResource) RETURN count(e) AS count`,
		map[string]any{"backend_uid": backendStagingUID},
	)
	if err != nil {
		t.Fatalf("count staging TRACKS_STATE: %v", err)
	}
	if stagingTracks != 0 {
		t.Fatalf("staging backend TRACKS_STATE count = %d, want 0 (no monorepo fan-out)", stagingTracks)
	}
}

// TestCanonicalNodeWriterRetractsStaleTracksStateEdgeOnDeltaCycleLive proves
// delta-cycle supersession, retry idempotency, ownership-loss retraction,
// sibling-scope isolation, and transient-failure preservation for TRACKS_STATE.
func TestCanonicalNodeWriterRetractsStaleTracksStateEdgeOnDeltaCycleLive(t *testing.T) {
	ctx := context.Background()
	runner := openTracksStateBoltRunner(ctx, t)
	t.Cleanup(func() { runner.Close(context.Background()) })

	const (
		backendAUID     = "backend-12220-retract-a"
		backendBUID     = "backend-12220-retract-b"
		backendSibUID   = "backend-12220-retract-sib"
		stateUID        = "tf-state-12220-retract"
		siblingStateUID = "tf-state-12220-retract-sib"
		transientUID    = "tf-state-12220-transient"
		ambiguousUID    = "tf-state-12220-ambiguous"
		scopeID         = "state_snapshot:s3:12220-retract"
		siblingScopeID  = "state_snapshot:s3:12220-retract-sib"
		transientScope  = "state_snapshot:s3:12220-transient"
		ambiguousScope  = "state_snapshot:s3:12220-ambiguous"
	)

	cleanup := func() {
		if err := testkit.BoltWriteStatement(
			context.Background(), runner,
			`MATCH (n) WHERE (n:TerraformBackend AND n.uid IN $backend_uids) OR (n:TerraformStateResource AND n.uid IN $state_uids) DETACH DELETE n`,
			map[string]any{
				"backend_uids": []string{backendAUID, backendBUID, backendSibUID},
				"state_uids":   []string{stateUID, siblingStateUID, transientUID, ambiguousUID},
			},
		); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := testkit.BoltWriteStatement(ctx, runner,
		`CREATE (ba:TerraformBackend {uid: $ba, name: 's3', repo_id: 'repo-a', backend_kind: 's3', path: 'envs/a/main.tf', line_number: 1}),
		        (bb:TerraformBackend {uid: $bb, name: 's3', repo_id: 'repo-b', backend_kind: 's3', path: 'envs/b/main.tf', line_number: 1}),
		        (bs:TerraformBackend {uid: $bs, name: 's3', repo_id: 'repo-sib', backend_kind: 's3', path: 'envs/sib/main.tf', line_number: 1}),
		        (ss:TerraformStateResource {uid: $sib_uid, scope_id: $sib_scope, generation_id: 'gen-sib-1', address: 'aws_vpc.sib'}),
		        (bs)-[:TRACKS_STATE {evidence_source: 'projector/tfstate', scope_id: $sib_scope, generation_id: 'gen-sib-1'}]->(ss)`,
		map[string]any{
			"ba": backendAUID, "bb": backendBUID, "bs": backendSibUID,
			"sib_uid": siblingStateUID, "sib_scope": siblingScopeID,
		},
	); err != nil {
		t.Fatalf("seed retract backends and sibling: %v", err)
	}

	writer := canonicalwriter.NewCanonicalNodeWriter(&testkit.BoltExecutor{Runner: runner}, 500, nil)

	// Part 1: ownership supersession backendA -> backendB (+ retry), then ownership loss.
	gen1 := canonical.CanonicalMaterialization{
		ScopeID:         scopeID,
		GenerationID:    "gen-retract-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID: stateUID, Address: "aws_vpc.main", Mode: "managed", ResourceType: "aws_vpc", Name: "main",
			SourceConfidence: facts.SourceConfidenceObserved, CollectorKind: "terraform_state",
			OwningRepoID: "repo-a", OwningBackendUID: backendAUID, OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
		}},
	}
	if err := writer.Write(ctx, gen1); err != nil {
		t.Fatalf("gen1 Write: %v", err)
	}

	gen2 := canonical.CanonicalMaterialization{
		ScopeID:         scopeID,
		GenerationID:    "gen-retract-2",
		DeltaProjection: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID: stateUID, Address: "aws_vpc.main", Mode: "managed", ResourceType: "aws_vpc", Name: "main",
			SourceConfidence: facts.SourceConfidenceObserved, CollectorKind: "terraform_state",
			OwningRepoID: "repo-b", OwningBackendUID: backendBUID, OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
		}},
	}
	if err := writer.Write(ctx, gen2); err != nil {
		t.Fatalf("gen2 Write: %v", err)
	}
	if err := writer.Write(ctx, gen2); err != nil {
		t.Fatalf("gen2 retry Write: %v", err)
	}

	countTrack := func(bUID, sUID string) int64 {
		t.Helper()
		n, err := testkit.BoltCount(
			ctx, runner,
			`MATCH (b:TerraformBackend {uid: $b})-[e:TRACKS_STATE]->(s:TerraformStateResource {uid: $s}) RETURN count(e) AS count`,
			map[string]any{"b": bUID, "s": sUID},
		)
		if err != nil {
			t.Fatalf("count TRACKS_STATE (%s -> %s): %v", bUID, sUID, err)
		}
		return n
	}

	if got := countTrack(backendAUID, stateUID); got != 0 {
		t.Fatalf("after supersession to backendB: stale backendA TRACKS_STATE = %d, want 0", got)
	}
	if got := countTrack(backendBUID, stateUID); got != 1 {
		t.Fatalf("after supersession + retry: backendB TRACKS_STATE = %d, want 1", got)
	}
	if got := countTrack(backendSibUID, siblingStateUID); got != 1 {
		t.Fatalf("sibling scope TRACKS_STATE = %d, want 1", got)
	}

	// Ownership loss: NoOwner retracts backendB edge cleanly without touching sibling.
	gen3Loss := canonical.CanonicalMaterialization{
		ScopeID:         scopeID,
		GenerationID:    "gen-retract-3",
		DeltaProjection: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID: stateUID, Address: "aws_vpc.main", Mode: "managed", ResourceType: "aws_vpc", Name: "main",
			SourceConfidence: facts.SourceConfidenceObserved, CollectorKind: "terraform_state",
			OwnershipOutcome: canonical.TerraformStateOwnershipNoOwner,
		}},
	}
	if err := writer.Write(ctx, gen3Loss); err != nil {
		t.Fatalf("gen3 ownership loss Write: %v", err)
	}
	if got := countTrack(backendBUID, stateUID); got != 0 {
		t.Fatalf("after ownership loss: backendB TRACKS_STATE = %d, want 0", got)
	}
	if got := countTrack(backendSibUID, siblingStateUID); got != 1 {
		t.Fatalf("after ownership loss: sibling scope TRACKS_STATE = %d, want 1", got)
	}

	// Part 2: TransientFailure preserves existing TRACKS_STATE edge across delta cycle.
	trGen1 := canonical.CanonicalMaterialization{
		ScopeID:         transientScope,
		GenerationID:    "gen-transient-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID: transientUID, Address: "aws_vpc.tr", Mode: "managed", ResourceType: "aws_vpc", Name: "tr",
			SourceConfidence: facts.SourceConfidenceObserved, CollectorKind: "terraform_state",
			OwningRepoID: "repo-a", OwningBackendUID: backendAUID, OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
		}},
	}
	if err := writer.Write(ctx, trGen1); err != nil {
		t.Fatalf("transient gen1 Write: %v", err)
	}
	trGen2 := canonical.CanonicalMaterialization{
		ScopeID:         transientScope,
		GenerationID:    "gen-transient-2",
		DeltaProjection: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID: transientUID, Address: "aws_vpc.tr", Mode: "managed", ResourceType: "aws_vpc", Name: "tr",
			SourceConfidence: facts.SourceConfidenceObserved, CollectorKind: "terraform_state",
			OwnershipOutcome: canonical.TerraformStateOwnershipTransientFailure,
		}},
	}
	if err := writer.Write(ctx, trGen2); err != nil {
		t.Fatalf("transient gen2 Write: %v", err)
	}
	if got := countTrack(backendAUID, transientUID); got != 1 {
		t.Fatalf("after TransientFailure delta cycle: TRACKS_STATE = %d, want 1 (preserved)", got)
	}

	// Part 3: AmbiguousOwner retracts previously projected TRACKS_STATE edge
	// on delta supersession while keeping the state node and sibling scope intact.
	ambGen1 := canonical.CanonicalMaterialization{
		ScopeID:         ambiguousScope,
		GenerationID:    "gen-ambiguous-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID: ambiguousUID, Address: "aws_vpc.amb", Mode: "managed", ResourceType: "aws_vpc", Name: "amb",
			SourceConfidence: facts.SourceConfidenceObserved, CollectorKind: "terraform_state",
			OwningRepoID: "repo-a", OwningBackendUID: backendAUID, OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
		}},
	}
	if err := writer.Write(ctx, ambGen1); err != nil {
		t.Fatalf("ambiguous gen1 Write: %v", err)
	}
	ambGen2 := canonical.CanonicalMaterialization{
		ScopeID:         ambiguousScope,
		GenerationID:    "gen-ambiguous-2",
		DeltaProjection: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID: ambiguousUID, Address: "aws_vpc.amb", Mode: "managed", ResourceType: "aws_vpc", Name: "amb",
			SourceConfidence: facts.SourceConfidenceObserved, CollectorKind: "terraform_state",
			OwnershipOutcome: canonical.TerraformStateOwnershipAmbiguousOwner,
		}},
	}
	if err := writer.Write(ctx, ambGen2); err != nil {
		t.Fatalf("ambiguous gen2 Write: %v", err)
	}
	if got := countTrack(backendAUID, ambiguousUID); got != 0 {
		t.Fatalf("after AmbiguousOwner delta cycle: TRACKS_STATE = %d, want 0 (retracted)", got)
	}
	if got := countTrack(backendSibUID, siblingStateUID); got != 1 {
		t.Fatalf("after AmbiguousOwner delta cycle: sibling scope TRACKS_STATE = %d, want 1", got)
	}
	ambNodes, err := testkit.BoltCount(
		ctx, runner,
		`MATCH (s:TerraformStateResource {uid: $uid}) RETURN count(s) AS count`,
		map[string]any{"uid": ambiguousUID},
	)
	if err != nil {
		t.Fatalf("count ambiguous state node: %v", err)
	}
	if ambNodes != 1 {
		t.Fatalf("TerraformStateResource node count for %s = %d, want 1", ambiguousUID, ambNodes)
	}
}
