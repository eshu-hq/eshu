// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

// TestLiveShellCommandOrphanCleanupPreservesConnectedNode proves on live Neo4j
// that EdgeWriter.RetractEdges for DomainShellExec deletes genuine orphan
// ShellCommand nodes while preserving connected ShellCommand nodes (carrying a
// surviving edge from another evidence_source) and out-of-scope orphans, for
// both whole-repo and delta file-path retracts.
//
// Gate: ESHU_CYPHER_BOLT_DSN must be set (e.g. bolt://127.0.0.1:17687).
// Optional ESHU_CYPHER_BOLT_USER / ESHU_CYPHER_BOLT_PASSWORD supply basic auth.
// When ESHU_CYPHER_BOLT_DSN is unset the test skips.
func TestLiveShellCommandOrphanCleanupPreservesConnectedNode(t *testing.T) {
	runner := openBoltTestRunner(t)
	t.Cleanup(func() { runner.close(context.Background()) })
	ctx := context.Background()

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	repoID := "5310-repo-" + suffix
	otherRepoID := "5310-other-repo-" + suffix
	connectedUID := "5310-connected-" + suffix
	orphanUID := "5310-orphan-" + suffix
	otherRepoOrphanUID := "5310-other-orphan-" + suffix
	deltaConnectedUID := "5310-delta-connected-" + suffix
	deltaOrphanUID := "5310-delta-orphan-" + suffix
	deltaOtherPathOrphanUID := "5310-delta-other-path-orphan-" + suffix
	peerFnUID := "5310-peer-fn-" + suffix
	scopeEvidenceSource := "reducer/shell-exec-5310-live"
	otherEvidenceSource := "reducer/shell-exec-5310-other"
	targetPath := "/repo/cmd/target-" + suffix + "/main.go"
	otherPath := "/repo/cmd/other-" + suffix + "/main.go"

	allUIDs := []string{
		connectedUID, orphanUID, otherRepoOrphanUID,
		deltaConnectedUID, deltaOrphanUID, deltaOtherPathOrphanUID,
		peerFnUID,
	}

	cleanupScope := func(ctx context.Context) error {
		return boltWriteStatement(
			ctx, runner,
			`MATCH (n) WHERE n.uid IN $uids DETACH DELETE n`,
			map[string]any{"uids": allUIDs},
		)
	}
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := cleanupScope(cleanCtx); err != nil {
			t.Errorf("cleanup live shell command proof: %v", err)
		}
	})
	_ = cleanupScope(ctx)

	seedShellCommand := func(uid, repo, path string) {
		t.Helper()
		if err := boltWriteStatement(
			ctx, runner,
			`MERGE (n:ShellCommand {uid: $uid}) SET n.repo_id = $repo_id, n.path = $path, n.evidence_source = $evidence_source`,
			map[string]any{"uid": uid, "repo_id": repo, "path": path, "evidence_source": scopeEvidenceSource},
		); err != nil {
			t.Fatalf("seed ShellCommand %s: %v", uid, err)
		}
	}
	connectShellCommand := func(targetUID, evidenceSource string) {
		t.Helper()
		if err := boltWriteStatement(
			ctx, runner,
			`MERGE (f:Function {uid: $fn_uid})`,
			map[string]any{"fn_uid": peerFnUID},
		); err != nil {
			t.Fatalf("merge Function %s: %v", peerFnUID, err)
		}
		if err := boltWriteStatement(
			ctx, runner,
			`MATCH (f:Function {uid: $fn_uid})
MATCH (t:ShellCommand {uid: $target_uid})
MERGE (f)-[rel:EXECUTES_SHELL]->(t)
SET rel.evidence_source = $evidence_source`,
			map[string]any{"fn_uid": peerFnUID, "target_uid": targetUID, "evidence_source": evidenceSource},
		); err != nil {
			t.Fatalf("connect ShellCommand %s: %v", targetUID, err)
		}
	}

	writer := NewEdgeWriter(&boltTestExecutor{runner: runner}, 0)

	t.Run("whole_repo_retract", func(t *testing.T) {
		seedShellCommand(connectedUID, repoID, targetPath)
		seedShellCommand(orphanUID, repoID, targetPath)
		seedShellCommand(otherRepoOrphanUID, otherRepoID, targetPath)
		connectShellCommand(connectedUID, otherEvidenceSource)
		connectShellCommand(orphanUID, scopeEvidenceSource)

		rows := []sharedintent.Row{
			{RepositoryID: repoID, Payload: wholeScopeRefreshPayload(repoID)},
		}
		if err := writer.RetractEdges(ctx, reducercontract.DomainShellExec, rows, scopeEvidenceSource); err != nil {
			t.Fatalf("RetractEdges whole-repo: %v", err)
		}

		assertBoltCount(t, ctx, runner,
			`MATCH (n:ShellCommand {uid: $uid}) RETURN count(n) AS count`,
			map[string]any{"uid": connectedUID}, 1, "connected ShellCommand preserved")
		assertBoltCount(t, ctx, runner,
			`MATCH (n:ShellCommand {uid: $uid}) RETURN count(n) AS count`,
			map[string]any{"uid": orphanUID}, 0, "orphan ShellCommand deleted")
		assertBoltCount(t, ctx, runner,
			`MATCH (n:ShellCommand {uid: $uid}) RETURN count(n) AS count`,
			map[string]any{"uid": otherRepoOrphanUID}, 1, "other-repo ShellCommand preserved")
		assertBoltCount(t, ctx, runner,
			`MATCH (:Function {uid: $fn_uid})-[r:EXECUTES_SHELL]->(:ShellCommand {uid: $target_uid}) RETURN count(r) AS count`,
			map[string]any{"fn_uid": peerFnUID, "target_uid": connectedUID}, 1, "other-evidence-source edge preserved")
	})

	t.Run("delta_file_path_retract", func(t *testing.T) {
		seedShellCommand(deltaConnectedUID, repoID, targetPath)
		seedShellCommand(deltaOrphanUID, repoID, targetPath)
		seedShellCommand(deltaOtherPathOrphanUID, repoID, otherPath)
		connectShellCommand(deltaConnectedUID, otherEvidenceSource)
		connectShellCommand(deltaOrphanUID, scopeEvidenceSource)

		rows := []sharedintent.Row{
			{
				RepositoryID: repoID,
				Payload: map[string]any{
					"repo_id":          repoID,
					"delta_projection": true,
					"delta_file_paths": []any{targetPath},
				},
			},
		}
		if err := writer.RetractEdges(ctx, reducercontract.DomainShellExec, rows, scopeEvidenceSource); err != nil {
			t.Fatalf("RetractEdges delta: %v", err)
		}

		assertBoltCount(t, ctx, runner,
			`MATCH (n:ShellCommand {uid: $uid}) RETURN count(n) AS count`,
			map[string]any{"uid": deltaConnectedUID}, 1, "delta connected ShellCommand preserved")
		assertBoltCount(t, ctx, runner,
			`MATCH (n:ShellCommand {uid: $uid}) RETURN count(n) AS count`,
			map[string]any{"uid": deltaOrphanUID}, 0, "delta orphan ShellCommand deleted")
		assertBoltCount(t, ctx, runner,
			`MATCH (n:ShellCommand {uid: $uid}) RETURN count(n) AS count`,
			map[string]any{"uid": deltaOtherPathOrphanUID}, 1, "delta other-path ShellCommand preserved")
		assertBoltCount(t, ctx, runner,
			`MATCH (:Function {uid: $fn_uid})-[r:EXECUTES_SHELL]->(:ShellCommand {uid: $target_uid}) RETURN count(r) AS count`,
			map[string]any{"fn_uid": peerFnUID, "target_uid": deltaConnectedUID}, 1, "delta other-evidence-source edge preserved")
	})
}
