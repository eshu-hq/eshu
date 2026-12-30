// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

type ownerScopeSupport struct {
	scope, generation, fact string
	repositoryID            string
	ownerScopeID            string
}

func (s ownerScopeSupport) expectedOwner() string {
	return supplychaincore.ResolveAssetOwnerScopeID(s.scope, s.repositoryID)
}

type ownerScopeFillFakeDB struct {
	t                           *testing.T
	supports                    []ownerScopeSupport
	markerSeen                  bool
	markerContractVersion       int
	cursor                      [3]string
	sweeps                      int64
	complete                    bool
	verifyCursor                [3]string
	verifySet                   bool
	verifySweep                 int64
	txSeq, curTx                int
	log                         []fillLogEntry
	markerNames                 map[string]bool
	stagedClear, stagedComplete bool
}

func (f *ownerScopeFillFakeDB) Begin(context.Context) (db.Transaction, error) {
	f.txSeq++
	return &ownerScopeFillFakeTx{f: f, id: f.txSeq}, nil
}

type ownerScopeFillFakeTx struct {
	f  *ownerScopeFillFakeDB
	id int
}

func (tx *ownerScopeFillFakeTx) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	tx.f.curTx = tx.id
	defer func() { tx.f.curTx = 0 }()
	return tx.f.ExecContext(ctx, q, a...)
}

func (tx *ownerScopeFillFakeTx) QueryContext(ctx context.Context, q string, a ...any) (db.Rows, error) {
	tx.f.curTx = tx.id
	defer func() { tx.f.curTx = 0 }()
	return tx.f.QueryContext(ctx, q, a...)
}

func (tx *ownerScopeFillFakeTx) Commit() error {
	if tx.f.stagedClear {
		tx.f.verifyCursor, tx.f.verifySet = [3]string{}, false
	}
	if tx.f.stagedComplete {
		tx.f.complete = true
	}
	tx.f.stagedClear, tx.f.stagedComplete = false, false
	return nil
}

func (tx *ownerScopeFillFakeTx) Rollback() error {
	tx.f.stagedClear, tx.f.stagedComplete = false, false
	return nil
}

func (f *ownerScopeFillFakeDB) sorted() []ownerScopeSupport {
	out := append([]ownerScopeSupport(nil), f.supports...)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.scope != b.scope {
			return a.scope < b.scope
		}
		if a.generation != b.generation {
			return a.generation < b.generation
		}
		return a.fact < b.fact
	})
	return out
}

func (f *ownerScopeFillFakeDB) noteMarker(name any) {
	if f.markerNames == nil {
		f.markerNames = map[string]bool{}
	}
	f.markerNames[fmt.Sprint(name)] = true
}

func (f *ownerScopeFillFakeDB) ExecContext(_ context.Context, q string, a ...any) (sql.Result, error) {
	f.log = append(f.log, fillLogEntry{tx: f.curTx, query: q, args: a})
	switch q {
	case pgshared.SupplyChainImpactSupportsBackfillEnsureMarkerSQL:
		f.noteMarker(a[0])
		f.markerSeen, f.markerContractVersion = true, a[1].(int)
		return verifyFakeResult(0), nil
	case supplychaincore.SupplyChainImpactConflictDomainLockQuery:
		return verifyFakeResult(1), nil
	case supplyChainImpactOwnerScopeFillUpdateSQL:
		ids := map[string]bool{}
		for _, id := range fillIDs(a[0]) {
			ids[id] = true
		}
		var n int64
		for i := range f.supports {
			s := &f.supports[i]
			want := s.expectedOwner()
			if !ids[s.fact] || s.ownerScopeID == want {
				continue
			}
			s.ownerScopeID = want
			n++
		}
		return verifyFakeResult(n), nil
	case pgshared.SupplyChainImpactSupportsBackfillAdvanceSQL:
		f.noteMarker(a[0])
		f.cursor = [3]string{a[1].(string), a[2].(string), a[3].(string)}
		return verifyFakeResult(1), nil
	case pgshared.SupplyChainImpactSupportsBackfillRestartSQL:
		f.noteMarker(a[0])
		f.cursor, f.sweeps = [3]string{}, f.sweeps+1
		f.verifyCursor, f.verifySet = [3]string{}, false
		return verifyFakeResult(1), nil
	case pgshared.SupplyChainImpactSupportsBackfillVerifyAdvanceSQL:
		f.noteMarker(a[0])
		f.verifyCursor = [3]string{a[1].(string), a[2].(string), a[3].(string)}
		f.verifySet, f.verifySweep = true, f.sweeps
		return verifyFakeResult(1), nil
	case pgshared.SupplyChainImpactSupportsBackfillVerifyClearSQL:
		f.noteMarker(a[0])
		f.stagedClear = true
		return verifyFakeResult(1), nil
	case supplyChainImpactOwnerScopeFillCompleteSQL:
		f.noteMarker(a[0])
		f.stagedComplete = true
		return verifyFakeResult(1), nil
	}
	f.t.Fatalf("unexpected exec: %s", q)
	return nil, nil
}

func (f *ownerScopeFillFakeDB) QueryContext(_ context.Context, q string, a ...any) (db.Rows, error) {
	f.log = append(f.log, fillLogEntry{tx: f.curTx, query: q, args: a})
	switch q {
	case pgshared.SupplyChainImpactSupportsBackfillReadMarkerSQL:
		f.noteMarker(a[0])
		valid := f.verifySet && f.verifySweep == f.sweeps
		return &fakeRows{rows: [][]any{{
			f.cursor[0], f.cursor[1], f.cursor[2], f.complete, f.sweeps,
			f.verifyCursor[0], f.verifyCursor[1], f.verifyCursor[2], valid,
		}}}, nil
	case supplyChainImpactOwnerScopeFillNextPairSQL:
		for _, s := range f.sorted() {
			if s.ownerScopeID != "" {
				continue
			}
			if s.scope > a[0].(string) || (s.scope == a[0].(string) && s.generation > a[1].(string)) {
				return &fakeRows{rows: [][]any{{s.scope, s.generation}}}, nil
			}
		}
		return &fakeRows{}, nil
	case supplyChainImpactOwnerScopeFillChunkSQL:
		limit := a[3].(int)
		var rows [][]any
		for _, s := range f.sorted() {
			if s.scope == a[0] && s.generation == a[1] && s.ownerScopeID != s.expectedOwner() && s.fact > a[2].(string) {
				rows = append(rows, []any{s.fact})
				if len(rows) == limit {
					break
				}
			}
		}
		return &fakeRows{rows: rows}, nil
	case supplyChainImpactOwnerScopeFillVerifySliceSQL:
		size := a[3].(int)
		after := [3]string{a[0].(string), a[1].(string), a[2].(string)}
		var slice []ownerScopeSupport
		for _, s := range f.sorted() {
			k := [3]string{s.scope, s.generation, s.fact}
			if lessKey(after, k) {
				slice = append(slice, s)
				if len(slice) == size {
					break
				}
			}
		}
		var missing int64
		for _, s := range slice {
			if s.ownerScopeID != s.expectedOwner() {
				missing++
			}
		}
		var bound [3]string
		if n := len(slice); n > 0 {
			bound = [3]string{slice[n-1].scope, slice[n-1].generation, slice[n-1].fact}
		}
		return &fakeRows{rows: [][]any{{int64(len(slice)), missing, len(slice) < size, bound[0], bound[1], bound[2]}}}, nil
	case supplyChainImpactOwnerScopeReadySQL:
		ready := f.complete && f.markerContractVersion == a[1].(int) && a[0].(string) == SupplyChainImpactOwnerScopeFillMarker
		return &fakeRows{rows: [][]any{{ready}}}, nil
	}
	f.t.Fatalf("unexpected query: %s", q)
	return nil, nil
}

func TestOwnerScopeFillMarkerAndSQLContract(t *testing.T) {
	t.Parallel()

	if SupplyChainImpactOwnerScopeFillContractVersion > pgshared.SupplyChainImpactSupportsContractVersion {
		t.Fatalf("owner_scope_id fill contract_version %d exceeds supports contract_version %d: would 503 readers",
			SupplyChainImpactOwnerScopeFillContractVersion, pgshared.SupplyChainImpactSupportsContractVersion)
	}
	if SupplyChainImpactOwnerScopeFillContractVersion != 1 {
		t.Fatalf("owner_scope_id fill contract_version = %d, want 1", SupplyChainImpactOwnerScopeFillContractVersion)
	}
	for _, other := range []string{
		pgshared.SupplyChainImpactSupportsBackfillMarker,
		SupplyChainImpactStableKeyFillMarker,
		SupplyChainImpactKeyPresenceFillMarker,
	} {
		if SupplyChainImpactOwnerScopeFillMarker == other {
			t.Fatalf("owner_scope_id fill marker %q collides with %q", SupplyChainImpactOwnerScopeFillMarker, other)
		}
	}
	if !strings.Contains(supplyChainImpactOwnerScopeFillNextPairSQL, "WHERE owner_scope_id = ''") {
		t.Fatalf("nextPair SQL must predicate WHERE owner_scope_id = '' to use partial index 412:\n%s", supplyChainImpactOwnerScopeFillNextPairSQL)
	}
	wantExpr := pgshared.SupplyChainImpactOwnerScopeIDExpr("s.scope_id", "COALESCE(s.payload->>'repository_id', '')")
	if !strings.Contains(supplyChainImpactOwnerScopeFillChunkSQL, "s.owner_scope_id IS DISTINCT FROM "+wantExpr) {
		t.Fatalf("chunk SQL must use IS DISTINCT FROM %s:\n%s", wantExpr, supplyChainImpactOwnerScopeFillChunkSQL)
	}
	if !strings.Contains(supplyChainImpactOwnerScopeFillUpdateSQL, "SET owner_scope_id = "+wantExpr) ||
		!strings.Contains(supplyChainImpactOwnerScopeFillUpdateSQL, "s.owner_scope_id IS DISTINCT FROM "+wantExpr) {
		t.Fatalf("update SQL must set and check IS DISTINCT FROM %s:\n%s", wantExpr, supplyChainImpactOwnerScopeFillUpdateSQL)
	}
	wantVerifyExpr := pgshared.SupplyChainImpactOwnerScopeIDExpr("x.scope_id", "COALESCE(x.payload->>'repository_id', '')")
	if !strings.Contains(supplyChainImpactOwnerScopeFillVerifySliceSQL, "x.owner_scope_id IS DISTINCT FROM "+wantVerifyExpr) {
		t.Fatalf("verify slice SQL must use IS DISTINCT FROM %s:\n%s", wantVerifyExpr, supplyChainImpactOwnerScopeFillVerifySliceSQL)
	}
}

func TestOwnerScopeFillFillsAttributedRowsKeepsUnanchoredEmptyAndVerifiesCleanly(t *testing.T) {
	t.Parallel()

	f := &ownerScopeFillFakeDB{
		t: t,
		supports: []ownerScopeSupport{
			{scope: "git-repository-scope:repository:a", generation: "g1", fact: "f1", repositoryID: "repository:a"},
			{scope: "sbom://tenant-a/img", generation: "g1", fact: "f2"},
			{scope: "vuln-intel://nvd/cve", generation: "g1", fact: "f3", repositoryID: "repository:a"},
			{scope: "vuln-intel://nvd/cve", generation: "g1", fact: "f4", repositoryID: ""},
			{scope: "scope:legacy", generation: "g1", fact: "f5"},
			{scope: "aws-ssm://111111111111/us-east-1", generation: "g1", fact: "f6"},
		},
	}
	ready, err := SupplyChainImpactOwnerScopeReady(context.Background(), f)
	if err != nil || ready {
		t.Fatalf("SupplyChainImpactOwnerScopeReady before fill = (%v, %v), want (false, nil)", ready, err)
	}

	fill := SupplyChainImpactOwnerScopeFill{DB: f, ChunkSize: 2, VerifySliceSize: 2}
	var completed bool
	for step := 0; step < 30; step++ {
		report, err := fill.RunStep(context.Background())
		if err != nil {
			t.Fatalf("RunStep %d: %v", step, err)
		}
		if report.Complete {
			completed = true
			break
		}
	}
	if !completed {
		t.Fatal("owner scope fill did not complete within 30 steps")
	}

	got := map[string]string{}
	for _, s := range f.supports {
		got[s.fact] = s.ownerScopeID
	}
	want := map[string]string{
		"f1": "git-repository-scope:repository:a",
		"f2": "sbom://tenant-a/img",
		"f3": "git-repository-scope:repository:a",
		"f4": "",
		"f5": "",
		"f6": "aws-ssm://111111111111/us-east-1",
	}
	for fact, wantOwner := range want {
		if got[fact] != wantOwner {
			t.Errorf("%s owner_scope_id = %q, want %q", fact, got[fact], wantOwner)
		}
	}
	if !f.markerSeen || f.markerContractVersion != 1 {
		t.Fatalf("marker ensured at contract_version=%d seen=%v, want 1/true", f.markerContractVersion, f.markerSeen)
	}
	if len(f.markerNames) != 1 || !f.markerNames[SupplyChainImpactOwnerScopeFillMarker] {
		t.Fatalf("marker names touched = %v, want only %q", f.markerNames, SupplyChainImpactOwnerScopeFillMarker)
	}
	ready, err = SupplyChainImpactOwnerScopeReady(context.Background(), f)
	if err != nil || !ready {
		t.Fatalf("SupplyChainImpactOwnerScopeReady after fill = (%v, %v), want (true, nil)", ready, err)
	}
}

func TestOwnerScopeFillCapsChunkAt500LocksConflictDomainAndRestartsOnVerificationGap(t *testing.T) {
	t.Parallel()

	supports := make([]ownerScopeSupport, 0, 1100)
	for i := range 1100 {
		supports = append(supports, ownerScopeSupport{
			scope:        "git-repository-scope:repository:big",
			generation:   "g1",
			fact:         fmt.Sprintf("f%05d", i),
			repositoryID: "repository:big",
		})
	}
	f := &ownerScopeFillFakeDB{t: t, supports: supports}
	fill := SupplyChainImpactOwnerScopeFill{DB: f, ChunkSize: 99999, VerifySliceSize: 1000}

	for i := 0; i < 3; i++ {
		if _, err := fill.RunStep(context.Background()); err != nil {
			t.Fatalf("RunStep %d: %v", i, err)
		}
	}
	var updateCount int
	for _, entry := range f.log {
		if entry.query == supplyChainImpactOwnerScopeFillUpdateSQL {
			updateCount++
			if n := len(fillIDs(entry.args[0])); n > 500 {
				t.Fatalf("chunk updated %d rows, want <= 500", n)
			}
		}
	}
	if updateCount != 3 {
		t.Fatalf("1,100 rows took %d updates, want 3 (500, 500, 100)", updateCount)
	}

	// Corrupt one row before verification so verify must detect missing=1 and restart.
	f.supports[0].ownerScopeID = ""
	report, err := fill.RunStep(context.Background())
	if err != nil {
		t.Fatalf("verify step: %v", err)
	}
	if !report.Verified || report.Missing != 1 || report.Complete {
		t.Fatalf("verify after corruption = %+v, want Verified=true Missing=1 Complete=false", report)
	}
	if f.sweeps != 1 {
		t.Fatalf("sweeps = %d, want 1 after gap restart", f.sweeps)
	}
	for i := 0; i < 20 && !f.complete; i++ {
		if _, err := fill.RunStep(context.Background()); err != nil {
			t.Fatalf("post-restart RunStep %d: %v", i, err)
		}
	}
	if !f.complete || f.supports[0].ownerScopeID != "git-repository-scope:repository:big" {
		t.Fatalf("post-restart did not converge: complete=%v owner=%q", f.complete, f.supports[0].ownerScopeID)
	}
}

func TestOwnerScopeFillSkipsTrailingUnanchoredPairsDuringVerifySlicesAndRestartsOnGap(t *testing.T) {
	t.Parallel()

	seedSupports := func() []ownerScopeSupport {
		return []ownerScopeSupport{
			{scope: "git-repository-scope:repository:a", generation: "g1", fact: "f1", repositoryID: "repository:a"},
			{scope: "git-repository-scope:repository:a", generation: "g1", fact: "f2", repositoryID: "repository:a"},
			{scope: "vuln-intel://nvd/cve", generation: "g1", fact: "v1", repositoryID: ""},
			{scope: "vuln-intel://nvd/cve", generation: "g1", fact: "v2", repositoryID: ""},
			{scope: "vuln-intel://nvd/cve", generation: "g1", fact: "v3", repositoryID: ""},
			{scope: "vuln-intel://nvd/cve", generation: "g1", fact: "v4", repositoryID: ""},
		}
	}

	t.Run("verify slices 2..N skip nextPair and conflict-domain locks", func(t *testing.T) {
		t.Parallel()
		f := &ownerScopeFillFakeDB{t: t, supports: seedSupports()}
		fill := SupplyChainImpactOwnerScopeFill{DB: f, ChunkSize: 2, VerifySliceSize: 2}
		for step := 0; step < 20 && !f.complete; step++ {
			if _, err := fill.RunStep(context.Background()); err != nil {
				t.Fatalf("RunStep %d: %v", step, err)
			}
		}
		if !f.complete {
			t.Fatal("fill did not complete")
		}
		firstVerifyIdx := -1
		verifyCount := 0
		for i, entry := range f.log {
			if entry.query == supplyChainImpactOwnerScopeFillVerifySliceSQL {
				if firstVerifyIdx == -1 {
					firstVerifyIdx = i
				}
				verifyCount++
			}
		}
		if verifyCount < 3 {
			t.Fatalf("verify slice count = %d, want >= 3", verifyCount)
		}
		for i := firstVerifyIdx + 1; i < len(f.log); i++ {
			switch f.log[i].query {
			case supplyChainImpactOwnerScopeFillNextPairSQL,
				supplyChainImpactOwnerScopeFillChunkSQL,
				supplychaincore.SupplyChainImpactConflictDomainLockQuery:
				t.Fatalf("verify slices 2..N must not re-walk/re-lock trailing unanchored pairs; saw %q at log[%d]", f.log[i].query, i)
			}
		}
	})

	t.Run("gap on verify slice 2 restarts cleanly and converges", func(t *testing.T) {
		t.Parallel()
		supports := seedSupports()
		supports = append(supports, ownerScopeSupport{scope: "git-repository-scope:repository:b", generation: "g1", fact: "b1", repositoryID: "repository:b"})
		f := &ownerScopeFillFakeDB{t: t, supports: supports}
		fill := SupplyChainImpactOwnerScopeFill{DB: f, ChunkSize: 2, VerifySliceSize: 2}
		// Run until verify slice 1 advances (entering verify phase with verifySet=true).
		var enteredVerify bool
		for step := 0; step < 15; step++ {
			rep, err := fill.RunStep(context.Background())
			if err != nil {
				t.Fatalf("RunStep %d: %v", step, err)
			}
			if rep.Verified && !rep.Complete {
				enteredVerify = true
				break
			}
		}
		if !enteredVerify || !f.verifySet {
			t.Fatalf("did not enter multi-slice verify phase: enteredVerify=%v verifySet=%v", enteredVerify, f.verifySet)
		}
		// Corrupt repo b row (in slice 2) while in verify phase.
		for i := range f.supports {
			if f.supports[i].fact == "b1" {
				f.supports[i].ownerScopeID = ""
			}
		}
		rep, err := fill.RunStep(context.Background())
		if err != nil {
			t.Fatalf("verify slice 2 after corruption: %v", err)
		}
		if !rep.Verified || rep.Missing != 1 || rep.Complete || f.sweeps != 1 || f.verifySet {
			t.Fatalf("verify slice 2 = %+v sweeps=%d verifySet=%v, want Verified=true Missing=1 Complete=false sweeps=1 verifySet=false", rep, f.sweeps, f.verifySet)
		}
		for step := 0; step < 25 && !f.complete; step++ {
			if _, err := fill.RunStep(context.Background()); err != nil {
				t.Fatalf("post-restart RunStep %d: %v", step, err)
			}
		}
		if !f.complete {
			t.Fatal("post-restart fill did not complete")
		}
	})
}

// fillLogEntry records one statement a fill fake saw (#12921: shared by the
// owner-scope fill tests after the stable-key fill tests were deleted).
type fillLogEntry struct {
	tx    int
	query string
	args  []any
}

func fillIDs(arg any) []string {
	ids, ok := arg.(*array.StringArray)
	if !ok {
		panic(fmt.Sprintf("fill update bound %T, want *array.StringArray", arg))
	}
	return []string(*ids)
}

func lessKey(a, b [3]string) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}
