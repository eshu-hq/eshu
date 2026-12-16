// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12701 disposable PostgreSQL 18 differential of terraform_remote_state resolution in the partition-scoped deferred maintenance pass against the whole pass (owner activates after reader, reader activates after owner, two owners, owner bucket from a variable default, reader drops the read, reader superseded between the index load and the first evidence batch, reader advanced between the index load and the closure's affected-generation read); enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE ESHU_TARGETED_MAINTENANCE_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const remoteStateLiveKey = "network/terraform.tfstate"

// remoteStateOwnerFact seeds a backend.tf file fact whose S3 backend owns
// remoteStateLiveKey. A non-literal bucket is resolved from the
// state_bucket variable default, which only the canonical adapter evaluates.
func remoteStateOwnerFact(p *targetedDiffPair, factID, scopeID, generationID, repoID, bucket string, bucketLiteral bool) {
	p.T.Helper()
	p.Fact(factID, scopeID, generationID, "file", fmt.Sprintf(`{"repo_id":%q,"relative_path":"backend.tf",
"parsed_file_data":{
 "terraform_variables":[{"name":"state_bucket","default":"tfstate-shared","path":"backend.tf"}],
 "terraform_backends":[{"backend_kind":"s3","bucket":%q,"bucket_is_literal":%t,"key":%q,"key_is_literal":true,"path":"backend.tf"}]}}`,
		repoID, bucket, bucketLiteral, remoteStateLiveKey))
}

// remoteStateReaderFact seeds a data.tf file fact with one
// data "terraform_remote_state" read of remoteStateLiveKey.
func remoteStateReaderFact(p *targetedDiffPair, factID, scopeID, generationID, repoID, bucket string) {
	p.T.Helper()
	p.Fact(factID, scopeID, generationID, "file", fmt.Sprintf(`{"repo_id":%q,"relative_path":"data.tf",
"parsed_file_data":{"terraform_data_sources":[{"data_type":"terraform_remote_state","data_name":"network","backend":"s3",
 "remote_state_locator":{"bucket":%q,"bucket_is_literal":true,"key":%q,"key_is_literal":true}}]}}`,
		repoID, bucket, remoteStateLiveKey))
}

// nextGeneration activates generationID for a one-repository git scope
// without a maintenance pass (the quiet Ack) and seeds its work items.
func nextGeneration(p *targetedDiffPair, scopeID, generationID, repoID, name string, seed func()) {
	p.T.Helper()
	p.Generation(scopeID, generationID, 90*time.Minute, true)
	p.Repo(scopeID, generationID, repoID, name)
	if seed != nil {
		seed()
	}
	p.WorkItems(scopeID, generationID)
}

// TestTargetedMaintenanceResolvesTerraformRemoteState proves remote-state
// evidence lands under the reader's generation in both ingestion orders and
// that the partition-scoped pass agrees with the whole pass on every
// compared row.
func TestTargetedMaintenanceResolvesTerraformRemoteState(t *testing.T) {
	t.Run("owner_activates_after_reader", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
		remoteStateReaderFact(p, "rdr-1-data", "git:rdr", "rdr-1", "repo-rdr", "tfstate-shared")
		p.WorkItems("git:rdr", "rdr-1")
		p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
		p.WorkItems("git:own", "own-1")
		p.Prepass()
		assertRemoteStateRows(p, p.Targeted, "rdr-1", 0)
		nextGeneration(p, "git:own", "own-2", "repo-own", "network-stack", func() {
			remoteStateOwnerFact(p, "own-2-backend", "git:own", "own-2", "repo-own", "tfstate-shared", true)
		})
		runTargetedDiff(p, "owner_activates_after_reader", targetedDiffCase{
			owed:        owedPartitions("git:own", "own-2"),
			compared:    partitionSet("git:own", "own-2", "git:rdr", "rdr-1"),
			newEvidence: []string{"repo-rdr->repo-own"},
			published:   partitionSet("git:own", "own-2", "git:rdr", "rdr-1"),
			// rdr-1 was a memo hit, but the pass inserted a new row into it,
			// so both arms reopen its items (#7636).
			reopened: concatIDs(workIDs("own-2"), workIDs("rdr-1")),
		})
		assertRemoteStateRows(p, p.Targeted, "rdr-1", 1)
		assertRemoteStateRows(p, p.Targeted, "own-2", 0)
	})

	t.Run("reader_activates_after_owner", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
		remoteStateOwnerFact(p, "own-1-backend", "git:own", "own-1", "repo-own", "tfstate-shared", true)
		p.WorkItems("git:own", "own-1")
		p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
		p.WorkItems("git:rdr", "rdr-1")
		p.Prepass()
		nextGeneration(p, "git:rdr", "rdr-2", "repo-rdr", "app-stack", func() {
			remoteStateReaderFact(p, "rdr-2-data", "git:rdr", "rdr-2", "repo-rdr", "tfstate-shared")
		})
		runTargetedDiff(p, "reader_activates_after_owner", targetedDiffCase{
			owed:        owedPartitions("git:rdr", "rdr-2"),
			compared:    partitionSet("git:rdr", "rdr-2"),
			newEvidence: []string{"repo-rdr->repo-own"},
			published:   partitionSet("git:rdr", "rdr-2"),
			reopened:    workIDs("rdr-2"),
			unchanged:   partitionSet("git:own", "own-1"),
		})
		assertRemoteStateRows(p, p.Targeted, "rdr-2", 1)
	})

	t.Run("two_owners_fail_closed", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
		remoteStateOwnerFact(p, "own-1-backend", "git:own", "own-1", "repo-own", "tfstate-shared", true)
		p.WorkItems("git:own", "own-1")
		p.GitRepo("git:dup", "dup-1", "repo-dup", "network-copy")
		remoteStateOwnerFact(p, "dup-1-backend", "git:dup", "dup-1", "repo-dup", "tfstate-shared", true)
		p.WorkItems("git:dup", "dup-1")
		p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
		p.WorkItems("git:rdr", "rdr-1")
		p.Prepass()
		nextGeneration(p, "git:rdr", "rdr-2", "repo-rdr", "app-stack", func() {
			remoteStateReaderFact(p, "rdr-2-data", "git:rdr", "rdr-2", "repo-rdr", "tfstate-shared")
		})
		runTargetedDiff(p, "two_owners_fail_closed", targetedDiffCase{
			owed:      owedPartitions("git:rdr", "rdr-2"),
			compared:  partitionSet("git:rdr", "rdr-2"),
			published: partitionSet("git:rdr", "rdr-2"),
			reopened:  workIDs("rdr-2"),
			unchanged: partitionSet("git:own", "own-1", "git:dup", "dup-1"),
		})
		assertRemoteStateRows(p, p.Targeted, "rdr-2", 0)
		assertRemoteStateRows(p, p.Whole, "rdr-2", 0)
	})

	t.Run("owner_bucket_from_variable_default", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
		remoteStateOwnerFact(p, "own-1-backend", "git:own", "own-1", "repo-own", "var.state_bucket", false)
		p.WorkItems("git:own", "own-1")
		p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
		p.WorkItems("git:rdr", "rdr-1")
		p.Prepass()
		nextGeneration(p, "git:rdr", "rdr-2", "repo-rdr", "app-stack", func() {
			remoteStateReaderFact(p, "rdr-2-data", "git:rdr", "rdr-2", "repo-rdr", "tfstate-shared")
		})
		runTargetedDiff(p, "owner_bucket_from_variable_default", targetedDiffCase{
			owed:        owedPartitions("git:rdr", "rdr-2"),
			compared:    partitionSet("git:rdr", "rdr-2"),
			newEvidence: []string{"repo-rdr->repo-own"},
			published:   partitionSet("git:rdr", "rdr-2"),
			reopened:    workIDs("rdr-2"),
			unchanged:   partitionSet("git:own", "own-1"),
		})
		// The static scan saw a non-literal owner bucket and would have used
		// the key-only fallback; the canonical adapter evaluates the
		// variable default and links on the exact locator.
		for _, database := range []*sql.DB{p.Whole, p.Targeted} {
			if mode := remoteStateResolutionMode(p, database, "rdr-2"); mode != "exact_locator" {
				t.Fatalf("resolution_mode = %q, want exact_locator", mode)
			}
		}
	})

	t.Run("reader_drops_the_read", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
		remoteStateOwnerFact(p, "own-1-backend", "git:own", "own-1", "repo-own", "tfstate-shared", true)
		p.WorkItems("git:own", "own-1")
		p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
		remoteStateReaderFact(p, "rdr-1-data", "git:rdr", "rdr-1", "repo-rdr", "tfstate-shared")
		p.WorkItems("git:rdr", "rdr-1")
		p.Prepass()
		assertRemoteStateRows(p, p.Targeted, "rdr-1", 1)
		nextGeneration(p, "git:rdr", "rdr-2", "repo-rdr", "app-stack", nil)
		runTargetedDiff(p, "reader_drops_the_read", targetedDiffCase{
			owed:      owedPartitions("git:rdr", "rdr-2"),
			compared:  partitionSet("git:rdr", "rdr-2"),
			published: partitionSet("git:rdr", "rdr-2"),
			reopened:  workIDs("rdr-2"),
			unchanged: partitionSet("git:own", "own-1"),
		})
		// Evidence is generation-scoped: the new generation carries none,
		// and the superseded rdr-1 rows are no longer read.
		assertRemoteStateRows(p, p.Targeted, "rdr-2", 0)
	})
}

// TestTargetedMaintenanceRemoteStateReaderSupersededMidPass is the
// snapshot-conflict interleaving for #12701: the owner's obligation pulls the
// reader in through the reverse closure, then the reader's scope advances
// before the first evidence batch begins. Neither arm may file remote-state
// evidence or publish a phase under the superseded reader generation.
func TestTargetedMaintenanceRemoteStateReaderSupersededMidPass(t *testing.T) {
	p := newTargetedDiffPair(t)
	p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
	remoteStateReaderFact(p, "rdr-1-data", "git:rdr", "rdr-1", "repo-rdr", "tfstate-shared")
	p.WorkItems("git:rdr", "rdr-1")
	p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
	p.WorkItems("git:own", "own-1")
	p.Prepass()
	nextGeneration(p, "git:own", "own-2", "repo-own", "network-stack", func() {
		remoteStateOwnerFact(p, "own-2-backend", "git:own", "own-2", "repo-own", "tfstate-shared", true)
	})
	outcome := runTargetedDiff(p, "remote_state_reader_superseded_mid_pass", targetedDiffCase{
		owed:      owedPartitions("git:own", "own-2"),
		compared:  partitionSet("git:own", "own-2", "git:rdr", "rdr-1"),
		published: partitionSet("git:own", "own-2"),
		reopened:  workIDs("own-2"),
		hooks: func(_ string, database *sql.DB) *hookBeginner {
			return &hookBeginner{OnBegin: func(n int) error {
				if n == 1 {
					return supersedeReader(database)
				}
				return nil
			}}
		},
	})
	// rdr-1 keeps the phase row its pre-pass published; the differential
	// already proves neither arm rewrote it.
	assertNoBackwardPhase(t, outcome, "git:rdr", "rdr-2")
	for _, database := range []*sql.DB{p.Whole, p.Targeted} {
		assertRemoteStateRows(p, database, "rdr-1", 0)
		assertRemoteStateRows(p, database, "rdr-2", 0)
	}
}

// supersedeReader activates rdr-2 for git:rdr, with no remote-state read,
// outside the pass's transactions.
func supersedeReader(database *sql.DB) error {
	at := targetedDiffBase.Add(100 * time.Minute)
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`UPDATE scope_generations SET status = 'superseded', superseded_at = $1 WHERE scope_id = 'git:rdr' AND status = 'active'`, []any{at}},
		{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ('rdr-2', 'git:rdr', 'poll', $1, $1, 'active', $1)`, []any{at}},
		{`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('repo-rdr-2-repo-rdr', 'git:rdr', 'rdr-2', 'repository', fact_domain_family('repository'), 'repo-rdr-2-repo-rdr', 'git', 'repo-rdr-2-repo-rdr', $1, $1, '{"repo_id":"repo-rdr","name":"app-stack"}'::jsonb)`, []any{targetedDiffBase}},
		{`UPDATE ingestion_scopes SET active_generation_id = 'rdr-2' WHERE scope_id = 'git:rdr'`, nil},
	} {
		if _, err := database.Exec(statement.query, statement.args...); err != nil {
			return fmt.Errorf("supersede reader: %w", err)
		}
	}
	return nil
}

// assertRemoteStateRows checks the number of terraform_remote_state evidence
// rows filed under generationID.
func assertRemoteStateRows(p *targetedDiffPair, database *sql.DB, generationID string, want int) {
	p.T.Helper()
	var got int
	if err := database.QueryRowContext(p.Ctx, `SELECT count(*) FROM relationship_evidence_facts
WHERE generation_id = $1 AND evidence_kind = 'TERRAFORM_REMOTE_STATE'`, generationID).Scan(&got); err != nil {
		p.T.Fatalf("count remote-state evidence for %s: %v", generationID, err)
	}
	if got != want {
		p.T.Fatalf("remote-state evidence rows under %s = %d, want %d", generationID, got, want)
	}
}

// remoteStateResolutionMode returns the resolution_mode detail of the single
// terraform_remote_state evidence row under generationID.
func remoteStateResolutionMode(p *targetedDiffPair, database *sql.DB, generationID string) string {
	p.T.Helper()
	var mode string
	if err := database.QueryRowContext(p.Ctx, `SELECT details->>'resolution_mode' FROM relationship_evidence_facts
WHERE generation_id = $1 AND evidence_kind = 'TERRAFORM_REMOTE_STATE'`, generationID).Scan(&mode); err != nil {
		p.T.Fatalf("read remote-state resolution_mode for %s: %v", generationID, err)
	}
	return mode
}

// advanceOnQueryDB runs advance once, immediately before the first autocommit
// read whose text contains marker, then lets that read through.
type advanceOnQueryDB struct {
	postgres.SQLDB
	marker  string
	advance func() error
	once    sync.Once
	err     error
}

func (a *advanceOnQueryDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, a.marker) {
		a.once.Do(func() { a.err = a.advance() })
		if a.err != nil {
			return nil, a.err
		}
	}
	return a.SQLDB.QueryContext(ctx, query, args...)
}

// TestTargetedMaintenanceRemoteStateReaderAdvancesBeforeClosureRead is the
// #12701 race: the remote-state index observes git:rdr at rdr-1 (which holds
// the read), the owner's obligation pulls the reader in through the reverse
// closure, and rdr-2 (which dropped the read) activates before the closure
// reads the affected repositories' active generations. The pass must file no
// remote-state evidence under rdr-2 (rdr-2 never declared the read) and must
// report git:rdr as a snapshot conflict instead of publishing it.
func TestTargetedMaintenanceRemoteStateReaderAdvancesBeforeClosureRead(t *testing.T) {
	p := newTargetedDiffPair(t)
	p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
	remoteStateReaderFact(p, "rdr-1-data", "git:rdr", "rdr-1", "repo-rdr", "tfstate-shared")
	p.WorkItems("git:rdr", "rdr-1")
	p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
	p.WorkItems("git:own", "own-1")
	p.Prepass()
	nextGeneration(p, "git:own", "own-2", "repo-own", "network-stack", func() {
		remoteStateOwnerFact(p, "own-2-backend", "git:own", "own-2", "repo-own", "tfstate-shared", true)
	})

	database := &advanceOnQueryDB{
		SQLDB:   postgres.SQLDB{DB: p.Targeted},
		marker:  "AND repo_id = ANY($1)",
		advance: func() error { return supersedeReader(p.Targeted) },
	}
	result, err := targetedDiffStoreWithConfig(database, targetedDiffArmsAt, 0).
		RunDeferredRelationshipMaintenanceForPartitions(p.Ctx, nil, nil, owedPartitions("git:own", "own-2"))
	if err != nil {
		t.Fatalf("RunDeferredRelationshipMaintenanceForPartitions() error = %v", err)
	}
	if database.err != nil {
		t.Fatalf("advance reader: %v", database.err)
	}
	for _, generationID := range []string{"rdr-1", "rdr-2"} {
		assertRemoteStateRows(p, p.Targeted, generationID, 0)
	}
	if !reflect.DeepEqual(result.SnapshotConflicts, []string{"git:rdr"}) {
		t.Fatalf("snapshot conflicts = %v, want [git:rdr]", result.SnapshotConflicts)
	}
	var phases int
	if err := p.Targeted.QueryRowContext(p.Ctx, `SELECT count(*) FROM graph_projection_phase_state
WHERE scope_id = 'git:rdr' AND generation_id = 'rdr-2' AND keyspace = 'cross_repo_evidence'`).Scan(&phases); err != nil {
		t.Fatalf("count rdr-2 backward_evidence phases: %v", err)
	}
	if phases != 0 {
		t.Fatalf("rdr-2 backward_evidence phase rows = %d, want 0: the pass must not publish a generation whose scope advanced mid-pass", phases)
	}
}
