// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12724 disposable PostgreSQL 18 differential of terraform_remote_state retraction in the partition-scoped deferred maintenance pass against the whole pass (owner drops the key, owner moves the key, a second owner makes the key ambiguous, an idempotent repeat, reader superseded between the index load and the first evidence batch); enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE ESHU_TARGETED_MAINTENANCE_PROOF_DSN

import (
	"database/sql"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// seedRemoteStateLink activates a reader rdr-1 that reads remoteStateLiveKey
// and an owner own-1 that owns it, and runs the pre-pass, which files one
// remote-state evidence row under rdr-1.
func seedRemoteStateLink(p *targetedDiffPair) {
	p.T.Helper()
	p.GitRepo("git:own", "own-1", "repo-own", "network-stack")
	remoteStateOwnerFact(p, "own-1-backend", "git:own", "own-1", "repo-own", "tfstate-shared", true)
	p.WorkItems("git:own", "own-1")
	p.GitRepo("git:rdr", "rdr-1", "repo-rdr", "app-stack")
	remoteStateReaderFact(p, "rdr-1-data", "git:rdr", "rdr-1", "repo-rdr", "tfstate-shared")
	p.WorkItems("git:rdr", "rdr-1")
	p.Prepass()
	assertRemoteStateRows(p, p.Targeted, "rdr-1", 1)
	assertRemoteStateRows(p, p.Whole, "rdr-1", 1)
}

// assertRemoteStateTargets checks the targets of the remote-state evidence
// rows under generationID.
func assertRemoteStateTargets(p *targetedDiffPair, database *sql.DB, generationID string, want []string) {
	p.T.Helper()
	rows, err := database.QueryContext(p.Ctx, `SELECT target_repo_id FROM relationship_evidence_facts
WHERE generation_id = $1 AND evidence_kind = 'TERRAFORM_REMOTE_STATE' ORDER BY target_repo_id`, generationID)
	if err != nil {
		p.T.Fatalf("read remote-state targets for %s: %v", generationID, err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var target string
		if err := rows.Scan(&target); err != nil {
			p.T.Fatalf("scan remote-state target: %v", err)
		}
		got = append(got, target)
	}
	if !reflect.DeepEqual(got, want) {
		p.T.Fatalf("remote-state targets under %s = %v, want %v", generationID, got, want)
	}
}

// TestTargetedMaintenanceRetractsTerraformRemoteState proves a stale
// remote-state read under the reader's still-active generation is retracted
// when its owner drops, moves, or shares the key, that the reverse closure
// pulls the reader in for each, and that both arms agree on every row.
func TestTargetedMaintenanceRetractsTerraformRemoteState(t *testing.T) {
	t.Run("owner_drops_the_key", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedRemoteStateLink(p)
		nextGeneration(p, "git:own", "own-2", "repo-own", "network-stack", nil)
		runTargetedDiff(p, "owner_drops_the_key", targetedDiffCase{
			owed: owedPartitions("git:own", "own-2"),
			// The current index has no owner of the key; only the stored
			// evidence row of rdr-1 names repo-own.
			compared:  partitionSet("git:own", "own-2", "git:rdr", "rdr-1"),
			published: partitionSet("git:own", "own-2", "git:rdr", "rdr-1"),
			// The retraction changed rdr-1, so its items reopen.
			reopened: concatIDs(workIDs("own-2"), workIDs("rdr-1")),
		})
		for _, database := range []*sql.DB{p.Whole, p.Targeted} {
			assertRemoteStateRows(p, database, "rdr-1", 0)
		}

		// Idempotent repeat: the owner's partition owed again changes nothing.
		before := p.Capture(p.Targeted)
		if _, err := targetedDiffStoreWithConfig(postgres.SQLDB{DB: p.Targeted}, targetedDiffArmsAt, 0).
			RunDeferredRelationshipMaintenanceForPartitions(p.Ctx, nil, nil, owedPartitions("git:own", "own-2")); err != nil {
			t.Fatalf("repeat pass: %v", err)
		}
		if changed := changedRows(before, p.Capture(p.Targeted), "evidence"); len(changed) != 0 {
			t.Fatalf("repeat pass changed evidence rows %v, want none", changed)
		}
		if changed := changedRows(before, p.Capture(p.Targeted), "work"); len(changed) != 0 {
			t.Fatalf("repeat pass reopened %v, want none", changed)
		}
	})

	t.Run("owner_moves_the_key", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedRemoteStateLink(p)
		p.GitRepo("git:mov", "mov-1", "repo-mov", "network-moved")
		p.WorkItems("git:mov", "mov-1")
		p.Prepass()
		nextGeneration(p, "git:own", "own-2", "repo-own", "network-stack", nil)
		nextGeneration(p, "git:mov", "mov-2", "repo-mov", "network-moved", func() {
			remoteStateOwnerFact(p, "mov-2-backend", "git:mov", "mov-2", "repo-mov", "tfstate-shared", true)
		})
		runTargetedDiff(p, "owner_moves_the_key", targetedDiffCase{
			owed:        owedPartitions("git:mov", "mov-2", "git:own", "own-2"),
			compared:    partitionSet("git:mov", "mov-2", "git:own", "own-2", "git:rdr", "rdr-1"),
			newEvidence: []string{"repo-rdr->repo-mov"},
			published:   partitionSet("git:mov", "mov-2", "git:own", "own-2", "git:rdr", "rdr-1"),
			reopened:    concatIDs(workIDs("mov-2"), workIDs("own-2"), workIDs("rdr-1")),
		})
		for _, database := range []*sql.DB{p.Whole, p.Targeted} {
			assertRemoteStateTargets(p, database, "rdr-1", []string{"repo-mov"})
		}
	})

	t.Run("second_owner_makes_the_key_ambiguous", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedRemoteStateLink(p)
		p.GitRepo("git:dup", "dup-1", "repo-dup", "network-copy")
		p.WorkItems("git:dup", "dup-1")
		p.Prepass()
		nextGeneration(p, "git:dup", "dup-2", "repo-dup", "network-copy", func() {
			remoteStateOwnerFact(p, "dup-2-backend", "git:dup", "dup-2", "repo-dup", "tfstate-shared", true)
		})
		runTargetedDiff(p, "second_owner_makes_the_key_ambiguous", targetedDiffCase{
			owed: owedPartitions("git:dup", "dup-2"),
			// The key now has two owners: no edge, but the reverse closure
			// still pulls the reader in through the owed owner.
			compared:  partitionSet("git:dup", "dup-2", "git:rdr", "rdr-1"),
			published: partitionSet("git:dup", "dup-2", "git:rdr", "rdr-1"),
			reopened:  concatIDs(workIDs("dup-2"), workIDs("rdr-1")),
			unchanged: partitionSet("git:own", "own-1"),
		})
		for _, database := range []*sql.DB{p.Whole, p.Targeted} {
			assertRemoteStateRows(p, database, "rdr-1", 0)
		}
	})
}

// TestTargetedMaintenanceRemoteStateRetractionReaderSupersededMidPass is the
// #12701 P1 guard on the retraction path: the owner drops the key, the
// reverse closure pulls the reader in, then the reader's scope advances
// before the first evidence batch. Neither arm may delete the superseded
// generation's evidence or file any under the new one.
func TestTargetedMaintenanceRemoteStateRetractionReaderSupersededMidPass(t *testing.T) {
	p := newTargetedDiffPair(t)
	seedRemoteStateLink(p)
	nextGeneration(p, "git:own", "own-2", "repo-own", "network-stack", nil)
	runTargetedDiff(p, "remote_state_retraction_reader_superseded_mid_pass", targetedDiffCase{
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
	for _, database := range []*sql.DB{p.Whole, p.Targeted} {
		// The superseded generation is never mutated.
		assertRemoteStateRows(p, database, "rdr-1", 1)
		assertRemoteStateRows(p, database, "rdr-2", 0)
	}
}
