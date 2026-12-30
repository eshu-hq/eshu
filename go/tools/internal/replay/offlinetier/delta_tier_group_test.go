// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package offlinetier_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/tools/internal/replay/offlinetier"
)

// --- merged from delta_tier_test.go ---
// deltaCassetteRelPath is the multi-generation tombstone cassette relative to
// this package directory (go/tools/internal/replay/offlinetier).
var deltaCassetteRelPath = filepath.Join("..", "..", "..", "..", "..", "testdata", "cassettes", "replaydelta", "multi-generation-tombstone.json")

// deltaRepoID is the canonical repository ID for the delta tombstone scenario.
const deltaRepoID = "replay-delta-tombstone"

// deltaRepoPath is the canonical repository path for the delta tombstone scenario.
const deltaRepoPath = "/repos/replay-delta-tombstone"

const (
	deltaGitlabBuildJobUID  = "replay-delta-tombstone:gitlab:job:build"
	deltaGitlabTestJobUID   = "replay-delta-tombstone:gitlab:job:test"
	deltaGitlabDeployJobUID = "replay-delta-tombstone:gitlab:job:deploy"
)

// --- Offline (no-backend) structural checks — run every PR ---

// TestDeltaMaterializationGen1Baseline verifies the gen1 cassette materializes
// alpha, beta, gamma, and the parent/child directories used for direct
// CONTAINS edge-retraction coverage. This proves the baseline is correct before
// gen2 delta/retraction is applied.
func TestDeltaMaterializationGen1Baseline(t *testing.T) {
	t.Parallel()

	src := loadDeltaCassette(t)

	gen1, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen1: %v", err)
	}
	if !ok {
		t.Fatal("cassette yielded no gen1")
	}
	gen2, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen2: %v", err)
	}
	if !ok {
		t.Fatal("cassette yielded no gen2")
	}

	dm, err := offlinetier.DeltaMaterializationFromGenerations(gen1, gen2)
	if err != nil {
		t.Fatalf("DeltaMaterializationFromGenerations: %v", err)
	}

	// Gen2 must retain alpha, beta, delta, both edge parents, and edge-child.
	if got, want := len(dm.Gen2.Directories), 6; got != want {
		t.Fatalf("gen2 surviving directory rows = %d, want %d", got, want)
	}

	// Gamma must appear in TombstonedDirectoryPaths.
	if got, want := len(dm.TombstonedDirectoryPaths), 1; got != want {
		t.Fatalf("tombstoned directory paths = %d, want %d", got, want)
	}
	if got, want := dm.TombstonedDirectoryPaths[0], deltaRepoPath+"/gamma"; got != want {
		t.Fatalf("tombstoned path = %q, want %q", got, want)
	}

	// Gen2 must have FirstGeneration=false so the production retract phase fires.
	if dm.Gen2.FirstGeneration {
		t.Fatal("gen2 FirstGeneration = true, want false — retraction would be skipped")
	}
	if !dm.Gen2.DeltaProjection {
		t.Fatal("gen2 DeltaProjection = false, want true — replaydelta must exercise bounded delta retraction")
	}
	if got, want := dm.Gen2.DeltaDeletedDirectoryPaths, []string{deltaRepoPath + "/gamma"}; !equalStringSlices(got, want) {
		t.Fatalf("gen2 DeltaDeletedDirectoryPaths = %#v, want %#v", got, want)
	}

	// Gen1 baseline must be materialized from a single drain.
	// This guards the double-drain regression: a CollectedGeneration's fact
	// channel is closed after one range, so the caller must use dm.Gen1 rather
	// than re-materializing gen1 (which would yield an empty generation).
	if dm.Gen1.Repository == nil {
		t.Fatal("dm.Gen1.Repository is nil — gen1 baseline not materialized (double-drain regression?)")
	}
	if got, want := len(dm.Gen1.Directories), 6; got != want {
		t.Fatalf("gen1 baseline directory rows = %d, want %d", got, want)
	}
}

// TestDeltaMaterializationEntitySourcesHaveFiles guards the production
// NornicDB writer invariant that every entity source path is materialized as a
// File before batched entity containment runs.
func TestDeltaMaterializationEntitySourcesHaveFiles(t *testing.T) {
	t.Parallel()

	src := loadDeltaCassette(t)
	gen1, ok, err := src.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("read gen1: err=%v ok=%v", err, ok)
	}
	gen2, ok, err := src.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("read gen2: err=%v ok=%v", err, ok)
	}
	dm, err := offlinetier.DeltaMaterializationFromGenerations(gen1, gen2)
	if err != nil {
		t.Fatalf("DeltaMaterializationFromGenerations: %v", err)
	}

	assertEntitySourceFiles(t, dm.Gen1)
	assertEntitySourceFiles(t, dm.Gen2)
}

// TestDeltaMaterializationGen2RetainsSupersededRepo verifies that gen2 carries
// the updated repository name (supersession): the repo fact in gen2 changes the
// name from "replay-delta-tombstone" to "replay-delta-tombstone-v2".
func TestDeltaMaterializationGen2RetainsSupersededRepo(t *testing.T) {
	t.Parallel()

	src := loadDeltaCassette(t)
	gen1, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen1: %v", err)
	}
	gen2, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen2: %v", err)
	}

	dm, err := offlinetier.DeltaMaterializationFromGenerations(gen1, gen2)
	if err != nil {
		t.Fatalf("DeltaMaterializationFromGenerations: %v", err)
	}

	if dm.Gen2.Repository == nil {
		t.Fatal("gen2 Repository is nil")
	}
	if got, want := dm.Gen2.Repository.Name, "replay-delta-tombstone-v2"; got != want {
		t.Fatalf("gen2 repository name = %q, want %q (supersession not reflected)", got, want)
	}
}

// TestDeltaMaterializationSurvivingDirNames verifies that alpha, beta, delta,
// both edge parents, and edge-child are present in the gen2 materialization and
// gamma is absent (tombstoned).
func TestDeltaMaterializationSurvivingDirNames(t *testing.T) {
	t.Parallel()

	src := loadDeltaCassette(t)
	gen1, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen1: %v", err)
	}
	gen2, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen2: %v", err)
	}

	dm, err := offlinetier.DeltaMaterializationFromGenerations(gen1, gen2)
	if err != nil {
		t.Fatalf("DeltaMaterializationFromGenerations: %v", err)
	}

	survivingPaths := make(map[string]struct{}, len(dm.Gen2.Directories))
	for _, d := range dm.Gen2.Directories {
		survivingPaths[d.Path] = struct{}{}
	}

	for _, want := range []string{
		deltaRepoPath + "/alpha",
		deltaRepoPath + "/beta",
		deltaRepoPath + "/delta",
		deltaRepoPath + "/edge-parent-a",
		deltaRepoPath + "/edge-parent-b",
		deltaRepoPath + "/edge-parent-a/edge-child",
	} {
		if _, ok := survivingPaths[want]; !ok {
			t.Errorf("directory %q missing from gen2 surviving rows", want)
		}
	}
	// Gamma must not appear in surviving rows (tombstoned in gen2).
	if _, ok := survivingPaths[deltaRepoPath+"/gamma"]; ok {
		t.Error("gamma present in gen2 surviving rows — tombstone not filtered")
	}
}

// TestDeltaMaterializationMovedChildKeepsNodeAndChangesParent verifies the
// replaydelta cassette models direct CONTAINS edge retraction, not node removal:
// edge-child survives both generations, but gen2 points it at edge-parent-b
// instead of edge-parent-a.
func TestDeltaMaterializationMovedChildKeepsNodeAndChangesParent(t *testing.T) {
	t.Parallel()

	src := loadDeltaCassette(t)
	gen1, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen1: %v", err)
	}
	gen2, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen2: %v", err)
	}

	dm, err := offlinetier.DeltaMaterializationFromGenerations(gen1, gen2)
	if err != nil {
		t.Fatalf("DeltaMaterializationFromGenerations: %v", err)
	}

	const childPath = deltaRepoPath + "/edge-parent-a/edge-child"
	assertDirectoryParentPath(t, dm.Gen1.Directories, childPath, deltaRepoPath+"/edge-parent-a")
	assertDirectoryParentPath(t, dm.Gen2.Directories, childPath, deltaRepoPath+"/edge-parent-b")
}

// TestDeltaMaterializationGitlabNeedsChangesBetweenSurvivingJobs verifies the
// replaydelta cassette models direct NEEDS edge retraction, not job deletion:
// the same test job survives both generations, but gen2 points it at deploy
// instead of build.
func TestDeltaMaterializationGitlabNeedsChangesBetweenSurvivingJobs(t *testing.T) {
	t.Parallel()

	src := loadDeltaCassette(t)
	gen1, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen1: %v", err)
	}
	gen2, _, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read gen2: %v", err)
	}

	dm, err := offlinetier.DeltaMaterializationFromGenerations(gen1, gen2)
	if err != nil {
		t.Fatalf("DeltaMaterializationFromGenerations: %v", err)
	}

	assertGitlabJobNeeds(t, dm.Gen1.Entities, deltaGitlabTestJobUID, "build")
	assertGitlabJobNeeds(t, dm.Gen2.Entities, deltaGitlabTestJobUID, "deploy")
	for _, jobUID := range []string{deltaGitlabBuildJobUID, deltaGitlabTestJobUID, deltaGitlabDeployJobUID} {
		assertGitlabJobPresent(t, dm.Gen1.Entities, jobUID)
		assertGitlabJobPresent(t, dm.Gen2.Entities, jobUID)
	}
}

// --- helpers ---

// loadDeltaCassette loads the multi-generation tombstone cassette.
func loadDeltaCassette(t *testing.T) *cassette.Source {
	t.Helper()
	src, err := cassette.NewSource(deltaCassetteRelPath)
	if err != nil {
		t.Fatalf("load delta cassette %s: %v", deltaCassetteRelPath, err)
	}
	return src
}

func assertEntitySourceFiles(t *testing.T, materialization canonical.CanonicalMaterialization) {
	t.Helper()
	files := make(map[string]struct{}, len(materialization.Files))
	for _, file := range materialization.Files {
		files[file.Path] = struct{}{}
	}
	for _, entity := range materialization.Entities {
		if _, ok := files[entity.FilePath]; !ok {
			t.Errorf("generation %q entity %q references missing file %q", materialization.GenerationID, entity.EntityID, entity.FilePath)
		}
	}
}

func assertDirectoryParentPath(t *testing.T, dirs []canonical.DirectoryRow, childPath, wantParentPath string) {
	t.Helper()
	for _, dir := range dirs {
		if dir.Path != childPath {
			continue
		}
		if dir.ParentPath != wantParentPath {
			t.Fatalf("directory %q parent_path = %q, want %q", childPath, dir.ParentPath, wantParentPath)
		}
		return
	}
	t.Fatalf("missing directory %q", childPath)
}

func assertGitlabJobNeeds(t *testing.T, entities []canonical.EntityRow, uid, wantNeeds string) {
	t.Helper()
	for _, entity := range entities {
		if entity.Label != "GitlabJob" || entity.EntityID != uid {
			continue
		}
		got, _ := entity.Metadata["needs"].(string)
		if got != wantNeeds {
			t.Fatalf("GitlabJob %q needs metadata = %q, want %q", uid, got, wantNeeds)
		}
		return
	}
	t.Fatalf("missing GitlabJob %q", uid)
}

func assertGitlabJobPresent(t *testing.T, entities []canonical.EntityRow, uid string) {
	t.Helper()
	for _, entity := range entities {
		if entity.Label == "GitlabJob" && entity.EntityID == uid {
			return
		}
	}
	t.Fatalf("missing surviving GitlabJob %q", uid)
}

func equalStringSlices(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// --- merged from delta_tier_cleanup_test.go ---
type deltaCleanupExecutor interface {
	Execute(context.Context, cypher.Statement) error
}

type recordingDeltaCleanupExecutor struct {
	calls []cypher.Statement
}

func (r *recordingDeltaCleanupExecutor) Execute(_ context.Context, stmt cypher.Statement) error {
	r.calls = append(r.calls, stmt)
	return nil
}

func TestCleanupDeltaScopeDeletesDeltaFileNodes(t *testing.T) {
	exec := &recordingDeltaCleanupExecutor{}

	cleanupDeltaScope(context.Background(), t, exec)

	for _, call := range exec.calls {
		if strings.Contains(call.Cypher, "MATCH (f:File") &&
			strings.Contains(call.Cypher, "DETACH DELETE f") {
			if got := call.Parameters["repo_id"]; got != deltaRepoID {
				t.Fatalf("File cleanup repo_id = %v, want %q", got, deltaRepoID)
			}
			if got := call.Parameters["repo_path_prefix"]; got != deltaRepoPath+"/" {
				t.Fatalf("File cleanup repo_path_prefix = %v, want %q", got, deltaRepoPath+"/")
			}
			return
		}
	}
	t.Fatalf("cleanupDeltaScope did not delete delta File nodes; calls=%v", exec.calls)
}

// --- merged from delta_tier_live_assertions_test.go ---
func assertDeltaDirectoryContainsEdgeCount(
	ctx context.Context,
	t *testing.T,
	exec liveExecutor,
	parentPath string,
	childPath string,
	want int64,
	msg string,
) {
	t.Helper()
	var count int64
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		count, err = exec.count(
			ctx,
			`MATCH (p:Directory {path: $parent_path})-[r:CONTAINS]->(d:Directory {path: $child_path}) RETURN count(r)`,
			map[string]any{"parent_path": parentPath, "child_path": childPath},
		)
		if err != nil {
			t.Fatalf("count CONTAINS edge %q -> %q: %v", parentPath, childPath, err)
		}
		if count == want || want != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if count != want {
		t.Fatalf("%s: CONTAINS edge %q -> %q count = %d, want %d", msg, parentPath, childPath, count, want)
	}
	t.Logf("CONTAINS edge %q -> %q count=%d (want %d) — %s", parentPath, childPath, count, want, msg)
}

func assertDeltaDirCount(ctx context.Context, t *testing.T, exec liveExecutor, path string, want int64, msg string) {
	t.Helper()
	var count int64
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		count, err = exec.count(
			ctx,
			`MATCH (d:Directory {path: $path}) RETURN count(d)`,
			map[string]any{"path": path},
		)
		if err != nil {
			t.Fatalf("count directory %q: %v", path, err)
		}
		if count == want || want != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if count != want {
		matchingCanonical, _ := exec.count(
			ctx,
			`MATCH (d:Directory {path: $path})
WHERE d.repo_id = $repo_id AND d.evidence_source = 'projector/canonical'
RETURN count(d)`,
			map[string]any{"path": path, "repo_id": deltaRepoID},
		)
		incoming, _ := exec.count(
			ctx,
			`MATCH ()-[:CONTAINS]->(d:Directory {path: $path}) RETURN count(d)`,
			map[string]any{"path": path},
		)
		outgoing, _ := exec.count(
			ctx,
			`MATCH (d:Directory {path: $path})-[:CONTAINS]->() RETURN count(d)`,
			map[string]any{"path": path},
		)
		t.Fatalf(
			"%s: directory %q count = %d, want %d (canonical_matches=%d incoming_contains=%d outgoing_contains=%d)",
			msg,
			path,
			count,
			want,
			matchingCanonical,
			incoming,
			outgoing,
		)
	}
	t.Logf("directory %q count=%d (want %d) — %s", path, count, want, msg)
}

func assertDeltaIncomingContainsCount(ctx context.Context, t *testing.T, exec liveExecutor, path string, want int64, msg string) {
	t.Helper()
	count, err := exec.count(
		ctx,
		`MATCH ()-[r:CONTAINS]->(d:Directory {path: $path}) RETURN count(r)`,
		map[string]any{"path": path},
	)
	if err != nil {
		t.Fatalf("count incoming CONTAINS edge for %q: %v", path, err)
	}
	if count != want {
		t.Fatalf("%s: incoming CONTAINS edge for %q count = %d, want %d", msg, path, count, want)
	}
	t.Logf("incoming CONTAINS edge for %q count=%d (want %d) — %s", path, count, want, msg)
}

func assertNoAnonymousDeltaDirectoryShells(ctx context.Context, t *testing.T, exec liveExecutor) {
	t.Helper()
	count, err := exec.count(
		ctx,
		`MATCH (d:Directory)
WHERE d.repo_id IS NULL
RETURN count(d)`,
		nil,
	)
	if err != nil {
		t.Fatalf("count anonymous Directory shells: %v", err)
	}
	if count != 0 {
		t.Fatalf("anonymous Directory shell count = %d, want 0", count)
	}
	t.Log("anonymous Directory shell count=0")
}

func cleanupDeltaScope(ctx context.Context, t *testing.T, exec deltaCleanupExecutor) {
	t.Helper()
	statements := []cypher.Statement{
		{Cypher: `MATCH (j:GitlabJob {repo_id: $repo_id}) DETACH DELETE j`, Parameters: map[string]any{"repo_id": deltaRepoID}},
		{Cypher: `MATCH (p:GitlabPipeline {repo_id: $repo_id}) DETACH DELETE p`, Parameters: map[string]any{"repo_id": deltaRepoID}},
		{
			Cypher: `MATCH (f:File)
WHERE f.repo_id = $repo_id OR f.path STARTS WITH $repo_path_prefix
DETACH DELETE f`,
			Parameters: map[string]any{"repo_id": deltaRepoID, "repo_path_prefix": deltaRepoPath + "/"},
		},
		{Cypher: `MATCH (d:Directory {repo_id: $repo_id}) DETACH DELETE d`, Parameters: map[string]any{"repo_id": deltaRepoID}},
		{Cypher: `MATCH (r:Repository {id: $repo_id}) DETACH DELETE r`, Parameters: map[string]any{"repo_id": deltaRepoID}},
	}
	for index, statement := range statements {
		if err := exec.Execute(ctx, statement); err != nil {
			t.Fatalf("cleanup delta scope statement %d/%d: %v", index+1, len(statements), err)
		}
	}
}
