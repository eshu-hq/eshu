// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type supplyChainImpactLiveOutcome int

const (
	supplyChainImpactLiveRun supplyChainImpactLiveOutcome = iota
	supplyChainImpactLiveSkip
	supplyChainImpactLiveFail
)

func supplyChainImpactLiveDecision(dsn, required string) supplyChainImpactLiveOutcome {
	switch {
	case dsn != "":
		return supplyChainImpactLiveRun
	case required == "1":
		return supplyChainImpactLiveFail
	default:
		return supplyChainImpactLiveSkip
	}
}

func supplyChainImpactLiveDSN(t *testing.T, proof string) string {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	switch supplyChainImpactLiveDecision(dsn, os.Getenv("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF")) {
	case supplyChainImpactLiveFail:
		t.Fatalf("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF=1 but ESHU_POSTGRES_TEST_DSN is unset: %s would skip", proof)
	case supplyChainImpactLiveSkip:
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live " + proof)
	}
	return dsn
}

func supplyChainImpactDisposableAdmin(t *testing.T, proof string) (adminDSN, optIn string) {
	t.Helper()
	_ = supplyChainImpactLiveDSN(t, proof)
	adminDSN = os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN")
	if adminDSN == "" {
		t.Skip("set ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN to run the live " + proof + " on a disposable database")
	}
	return adminDSN, os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE")
}

func settleSupplyChainImpactSupports(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if err := postgres.ProofSyncSupportsFromFacts(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("sync supports from seeded facts: %v", err)
	}
}

func goEvidenceLockDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set")
	}
	ctx, db := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	db.SetMaxOpenConns(24)
	return ctx, db
}

func newGoEvidenceConvergence(t *testing.T) *convergence {
	t.Helper()
	ctx, db := goEvidenceLockDB(t)
	c := newConvergenceOn(t, ctx, db, false)
	settleSupplyChainImpactSupports(t, ctx, db)
	return c
}

func goEvidenceFenceStore(db *sql.DB, observe gomodules.GoEvidenceLockObserver) gomodules.Store {
	store := gomodules.NewStore(postgres.SQLDB{DB: db}).
		WithHolderReopener(supplyfanout.ReopenSupplyChainImpactHolderInTransaction)
	if observe != nil {
		store = store.WithGoEvidenceLockObserver(observe)
	}
	return store
}

func goEvidenceFence(ctx context.Context, db *sql.DB, scope, generation string, observe gomodules.GoEvidenceLockObserver) (scannercomponent.StaleEvidenceFenceResult, error) {
	return goEvidenceFenceStore(db, observe).FenceStaleGoEvidence(ctx,
		[]scannercomponent.StaleEvidenceFence{{ScopeID: scope, GenerationID: generation}}, time.Now().UTC())
}

type hookingWriter struct {
	inner  supplychaincore.SupplyChainImpactWriter
	before func(supplychaincore.SupplyChainImpactWrite)
	after  func(supplychaincore.SupplyChainImpactWrite, error)
}

func (w hookingWriter) WriteSupplyChainImpactFindings(ctx context.Context, write supplychaincore.SupplyChainImpactWrite) (supplychaincore.SupplyChainImpactWriteResult, error) {
	if w.before != nil {
		w.before(write)
	}
	result, err := w.inner.WriteSupplyChainImpactFindings(ctx, write)
	if w.after != nil {
		w.after(write, err)
	}
	return result, err
}

type recheckHookBeginner struct {
	inner      supplychaincore.SupplyChainImpactBeginner
	beforeLock func(ctx context.Context)
	hook       func(ctx context.Context)
	onEnd      func(statements []string, committed bool)
}

func (b recheckHookBeginner) BeginSupplyChainImpactTx(ctx context.Context) (supplychaincore.SupplyChainImpactTx, error) {
	tx, err := b.inner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return nil, err
	}
	return &recheckHookTx{tx: tx, beforeLock: b.beforeLock, hook: b.hook, onEnd: b.onEnd}, nil
}

type recheckHookTx struct {
	tx            supplychaincore.SupplyChainImpactTx
	beforeLock    func(ctx context.Context)
	hook          func(ctx context.Context)
	onEnd         func(statements []string, committed bool)
	statements    []string
	fired         bool
	lockedAlready bool
}

func (t *recheckHookTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.statements = append(t.statements, query)
	if query == supplychaincore.SupplyChainImpactGoEvidenceSharedLockQuery && !t.lockedAlready {
		t.lockedAlready = true
		if t.beforeLock != nil {
			t.beforeLock(ctx)
		}
	}
	return t.tx.ExecContext(ctx, query, args...)
}

func (t *recheckHookTx) QueryContext(ctx context.Context, query string, args ...any) (supplychaincore.SupplyChainImpactRows, error) {
	t.statements = append(t.statements, query)
	rows, err := t.tx.QueryContext(ctx, query, args...)
	if err == nil && !t.fired && strings.Contains(query, "AS pair(scope_id, generation_id)") {
		t.fired = true
		if t.hook != nil {
			t.hook(ctx)
		}
	}
	return rows, err
}

func (t *recheckHookTx) Commit() error {
	err := t.tx.Commit()
	if t.onEnd != nil {
		t.onEnd(t.statements, err == nil)
	}
	return err
}

func (t *recheckHookTx) Rollback() error {
	err := t.tx.Rollback()
	if t.onEnd != nil {
		t.onEnd(t.statements, false)
	}
	return err
}

func (t *recheckHookTx) CaptureWinnersDirtyFacts(ctx context.Context, identifiers []supplychaincore.WinnersDirtyIdentifier) (int64, error) {
	if capturer, ok := t.tx.(supplychaincore.SupplyChainImpactWinnersCapturer); ok {
		return capturer.CaptureWinnersDirtyFacts(ctx, identifiers)
	}
	return 0, nil
}

func (t *recheckHookTx) RecordWinnersCapture(ctx context.Context, source string, rows int64) {
	if capturer, ok := t.tx.(supplychaincore.SupplyChainImpactWinnersCapturer); ok {
		capturer.RecordWinnersCapture(ctx, source, rows)
	}
}

func (t *recheckHookTx) UpsertImpactSupportRows(ctx context.Context, rows []factwrite.VersionedRow) (supplychaincore.SupplyChainImpactSupportsWrite, error) {
	if maintainer, ok := t.tx.(supplychaincore.SupplyChainImpactSupportsMaintainer); ok {
		return maintainer.UpsertImpactSupportRows(ctx, rows)
	}
	return supplychaincore.SupplyChainImpactSupportsWrite{}, nil
}

func (t *recheckHookTx) RecordRetractedImpactSupports(ctx context.Context, rows int64) {
	if maintainer, ok := t.tx.(supplychaincore.SupplyChainImpactSupportsMaintainer); ok {
		maintainer.RecordRetractedImpactSupports(ctx, rows)
	}
}

func (t *recheckHookTx) AuthorizeProtectedScanImpactResults(ctx context.Context, set supplychaincore.ProtectedScanImpactPublicationSet) error {
	if authorizer, ok := t.tx.(supplychaincore.ProtectedScanImpactAuthorizer); ok {
		return authorizer.AuthorizeProtectedScanImpactResults(ctx, set)
	}
	return errors.New("protected scan impact authorization transaction is required")
}

func (t *recheckHookTx) PublishProtectedScanImpactResults(ctx context.Context, set supplychaincore.ProtectedScanImpactPublicationSet) error {
	if publisher, ok := t.tx.(supplychaincore.ProtectedScanImpactPublisher); ok {
		return publisher.PublishProtectedScanImpactResults(ctx, set)
	}
	return errors.New("protected scan impact publication transaction is required")
}

type goEvidenceChain struct {
	holder      string
	item        string
	advisory    string
	goScopes    []string
	generations []string
}

func goEvidenceTestRepoID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("repository:r_%08x", sum[:4])
}

func seedGoEvidenceChain(c *convergence, tag string, repositories int) goEvidenceChain {
	c.t.Helper()
	chainSeed := goEvidenceChain{
		holder:   "scope:11327:holder:" + tag,
		advisory: "GO-2026-" + strings.ToUpper(tag),
	}
	module := "example.com/ge-" + tag
	pkg := "gomod://proxy.golang.org/" + module
	fanOutSeedScope(c.t, c.ctx, c.db, chainSeed.holder, "g1")
	holderGeneration := fanOutGen(chainSeed.holder, "g1")
	envelopes := []facts.Envelope{
		c.envelope(chainSeed.holder, holderGeneration, "fact:11327:"+tag+":cve", chain.VulnerabilityCVEFactKind, map[string]any{
			"advisory_id": chainSeed.advisory, "cve_id": chainSeed.advisory, "source": "osv", "cvss_score": 7.5,
			"aliases": []any{chainSeed.advisory},
		}),
		c.envelope(chainSeed.holder, holderGeneration, "fact:11327:"+tag+":affected", chain.VulnerabilityAffectedPackageFactKind, map[string]any{
			"advisory_id": chainSeed.advisory, "cve_id": chainSeed.advisory, "package_id": pkg, "ecosystem": "gomod",
			"package_name": module, "purl": "pkg:golang/" + module, "fixed_versions": []any{"1.2.0"},
			"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{
				map[string]any{"introduced": "0"}, map[string]any{"fixed": "1.2.0"},
			}}},
		}),
	}
	for i := 0; i < repositories; i++ {
		repository := goEvidenceTestRepoID(fmt.Sprintf("11327:%s:%d", tag, i))
		envelopes = append(envelopes, c.envelope(chainSeed.holder, holderGeneration, fmt.Sprintf("fact:11327:%s:consumption:%d", tag, i),
			factschema.FactKindReducerPackageConsumptionCorrelation, map[string]any{
				"package_id": pkg, "relationship_kind": "consumption", "repository_id": repository,
				"dependency_range": "v1.1.0", "canonical_writes": 1, "evidence_fact_ids": []string{"fact:11327:" + tag + ":manifest"},
			}))
	}
	c.upsert(envelopes...)
	chainSeed.item = fanOutSeedItem(c.t, c.ctx, c.db, chainSeed.holder, "g1")
	for i := 0; i < repositories; i++ {
		repository := goEvidenceTestRepoID(fmt.Sprintf("11327:%s:%d", tag, i))
		goScope := "go-reachability://" + repository
		fanOutSeedScope(c.t, c.ctx, c.db, goScope, "g1")
		generation := fanOutGen(goScope, "g1")
		c.upsert(
			c.envelope(goScope, generation, fmt.Sprintf("fact:11327:%s:module:%d", tag, i), chain.VulnerabilityGoModuleEvidenceFactKind, map[string]any{
				"repository_id": repository, "relative_path": "go.mod", "module_path": module,
				"required_version": "v1.1.0", "indirect": false, "replacement_path": "", "replacement_version": "",
				"ecosystem": "go-module", "package_id": "go-module/proxy.golang.org/" + module,
				"package_name": module, "line_number": 5,
			}),
			c.envelope(goScope, generation, fmt.Sprintf("fact:11327:%s:reach:%d", tag, i), chain.VulnerabilityGoCallReachabilityFactKind, map[string]any{
				"repository_id": repository, "osv_id": chainSeed.advisory, "deepest_module": module,
				"deepest_package": "", "deepest_symbol": "", "reachability_level": "not_called",
				"trace": []map[string]string{{"module": module, "version": "v1.1.0"}},
			}),
		)
		chainSeed.goScopes = append(chainSeed.goScopes, goScope)
		chainSeed.generations = append(chainSeed.generations, generation)
	}
	return chainSeed
}

func addHolderSecondAdvisory(c *convergence, seed goEvidenceChain, tag string) {
	c.t.Helper()
	holderGeneration := fanOutGen(seed.holder, "g1")
	advisory2 := "GO-2026-2-" + strings.ToUpper(tag)
	module := "example.com/ge-" + tag
	pkg := "gomod://proxy.golang.org/" + module
	c.upsert(
		c.envelope(seed.holder, holderGeneration, "fact:11327:"+tag+":cve2", chain.VulnerabilityCVEFactKind, map[string]any{
			"advisory_id": advisory2, "cve_id": advisory2, "source": "osv", "cvss_score": 8.0,
			"aliases": []any{advisory2},
		}),
		c.envelope(seed.holder, holderGeneration, "fact:11327:"+tag+":affected2", chain.VulnerabilityAffectedPackageFactKind, map[string]any{
			"advisory_id": advisory2, "cve_id": advisory2, "package_id": pkg, "ecosystem": "gomod",
			"package_name": module, "purl": "pkg:golang/" + module, "fixed_versions": []any{"1.2.0"},
			"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{
				map[string]any{"introduced": "0"}, map[string]any{"fixed": "1.2.0"},
			}}},
		}),
	)
}
