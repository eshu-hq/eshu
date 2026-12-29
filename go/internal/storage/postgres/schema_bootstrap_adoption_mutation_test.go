// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// The tests in this file drive adoptOrPromoteBaselines directly with
// hand-built ledgers over the scripted driver (see
// schema_bootstrap_scripted_test.go), killing the diff-scoped mutants in
// the v1 baseline adoption branches without a live Postgres.

// adoptionDef builds a 001-path definition for direct adoption tests.
func adoptionDef(variant, marker string) Definition {
	return Definition{
		Name:         "baseline",
		Path:         migrations.BaselinePath,
		SQL:          "SELECT " + marker + ";",
		Variant:      variant,
		FullChecksum: "test-full-checksum",
	}
}

// adoptionDef002 builds the public-only baseline definition for direct
// adoption tests.
func adoptionDef002(marker string) Definition {
	return Definition{
		Name: "public-only",
		Path: migrations.BaselinePublicOnlyPath,
		SQL:  "SELECT " + marker + ";",
	}
}

func adoptionLedger(applied map[schemaMigrationKey]string) *schemaMigrationLedger {
	return &schemaMigrationLedger{schema: "public", table: trackedLedgerTable, applied: applied}
}

// legacyPinLedger stages the three legacy pins plus the deferred-004 pin
// the happy-path adoption needs.
func legacyPinLedger() map[schemaMigrationKey]string {
	return map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:     legacy557Checksum,
		{path: legacy555BPath, variant: "full"}:    legacy555BChecksum,
		{path: legacy559Path, variant: "full"}:     legacy559Checksum,
		{path: legacy004Path, variant: "deferred"}: legacyContentStoreDeferredChecksum,
	}
}

// TestAdoptSkipsWithoutBaselinePaths proves definitions that contain
// neither baseline return before touching the database.
func TestAdoptSkipsWithoutBaselinePaths(t *testing.T) {
	t.Parallel()

	executor, _, db := scriptedExecutor(t)
	defs := []Definition{{Name: "other", Path: "other.sql", SQL: "SELECT 1;"}}
	ledger := adoptionLedger(map[schemaMigrationKey]string{})

	if err := executor.adoptOrPromoteBaselines(context.Background(), defs, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	if len(ledger.applied) != 0 {
		t.Fatalf("adoptOrPromoteBaselines() recorded %v, want nothing", ledger.applied)
	}
	if len(scriptedExecs(db)) != 0 {
		t.Fatal("adoptOrPromoteBaselines() executed statements without a baseline path")
	}
}

// TestAdoptFreshDatabaseTakesNormalPath proves an empty ledger with a
// baseline request returns nil for the normal apply path instead of
// refusing the upgrade.
func TestAdoptFreshDatabaseTakesNormalPath(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t)
	ledger := adoptionLedger(map[schemaMigrationKey]string{})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "fresh")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	if len(ledger.applied) != 0 {
		t.Fatalf("fresh database adoption recorded %v, want nothing", ledger.applied)
	}
}

// TestAdoptKeepsExistingBaselineWithoutProbes proves a ledger that already
// holds the full baseline receipt returns without probing the catalog or
// executing anything.
func TestAdoptKeepsExistingBaselineWithoutProbes(t *testing.T) {
	t.Parallel()

	executor, _, db := scriptedExecutor(t)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:           legacy557Checksum,
		{path: migrations.BaselinePath, variant: "full"}: "test-full-checksum",
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "settled")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	if len(scriptedExecs(db)) != 0 {
		t.Fatal("settled baseline ran probes or writes")
	}
}

// TestAdoptRefusesLegacyPinMismatch proves a legacy receipt that does not
// match its pin fails closed naming the pin.
func TestAdoptRefusesLegacyPinMismatch(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		path string
		pin  string
	}{
		"557":  {path: legacy557Path, pin: legacy557Checksum},
		"555b": {path: legacy555BPath, pin: legacy555BChecksum},
		"559":  {path: legacy559Path, pin: legacy559Checksum},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			executor, _, _ := scriptedExecutor(t)
			ledger := adoptionLedger(map[schemaMigrationKey]string{
				{path: tc.path, variant: "full"}: "bogus-checksum",
			})

			err := executor.adoptOrPromoteBaselines(context.Background(),
				[]Definition{adoptionDef("full", "mismatch")}, ledger, trackedLogger())
			if err == nil {
				t.Fatal("adoptOrPromoteBaselines() error = nil, want the pin refusal")
			}
			if !strings.Contains(err.Error(), "legacy "+name+" receipt checksum") {
				t.Fatalf("adoptOrPromoteBaselines() error = %v, want the %s pin refusal", err, name)
			}
		})
	}
}

// TestAdoptRecordsBaselineAndPublicOnly proves the pre-squash happy path:
// with all legacy pins and invalid substring indexes, the full 001 request
// adopts the deferred receipt and the 002 request adopts its own receipt,
// and the adoption is logged loudly.
func TestAdoptRecordsBaselineAndPublicOnly(t *testing.T) {
	t.Parallel()

	def001 := adoptionDef("full", "happy-001")
	def002 := adoptionDef002("happy-002")
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)

	ledger := adoptionLedger(legacyPinLedger())
	defs := []Definition{def001, def002}
	if err := executor.adoptOrPromoteBaselines(context.Background(), defs, ledger, logger); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}

	deferredPin := migrationChecksum(migrations.DeferredBaselineSQL())
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "deferred"}]; got != deferredPin {
		t.Fatalf("001 deferred receipt = %q, want %q", got, deferredPin)
	}
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePublicOnlyPath, variant: "full"}]; got != migrationChecksum(def002.SQL) {
		t.Fatalf("002 receipt = %q, want the definition checksum", got)
	}
	if !strings.Contains(logBuf.String(), "adopted") {
		t.Fatalf("adoption was not logged loudly: %q", logBuf.String())
	}
}

// TestAdoptDeferredVariantDefRecordsDeferred proves a deferred-variant 001
// request adopts the deferred receipt even without a deferred-004 pin,
// because the deferred request cannot promote.
func TestAdoptDeferredVariantDefRecordsDeferred(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}: legacy557Checksum,
		{path: legacy559Path, variant: "full"}: legacy559Checksum,
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("deferred", "deferred-def")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	deferredPin := migrationChecksum(migrations.DeferredBaselineSQL())
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "deferred"}]; got != deferredPin {
		t.Fatalf("001 deferred receipt = %q, want %q", got, deferredPin)
	}
}

// TestAdoptRefusesUnprovenCatalog proves the fact_records catalog proof
// gates adoption: a catalog missing the composite primary key fails the
// run, so the baseline never adopts over a shape the squash did not ship.
func TestAdoptRefusesUnprovenCatalog(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t,
		catalogProofRule(true, false, true),
		invalidNamesRule(),
		retiredTablesRule(),
	)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}: legacy557Checksum,
	})

	err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "unproven")}, ledger, trackedLogger())
	if err == nil {
		t.Fatal("adoptOrPromoteBaselines() error = nil, want the catalog refusal")
	}
	if !strings.Contains(err.Error(), "catalog proof failed") {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want the catalog refusal", err)
	}
	if !strings.Contains(err.Error(), "pk=(domain_family,fact_id)=false") {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want it to name the failed predicate", err)
	}
}

// TestAdoptRecordsFullWithout004 proves a full 001 request with no
// deferred-004 receipt adopts the full baseline.
func TestAdoptRecordsFullWithout004(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}: legacy557Checksum,
		{path: legacy559Path, variant: "full"}: legacy559Checksum,
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "no-004")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	fullPin := migrationChecksum(fullBaseline001SQL)
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; got != fullPin {
		t.Fatalf("001 full receipt = %q, want %q", got, fullPin)
	}
}

// TestAdoptAcceptsDeferredAliasPin proves the retired pre-#8028
// deferred-004 alias checksum still adopts the deferred baseline.
func TestAdoptAcceptsDeferredAliasPin(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:     legacy557Checksum,
		{path: legacy559Path, variant: "full"}:     legacy559Checksum,
		{path: legacy004Path, variant: "deferred"}: legacy004DeferredAliasChecksum,
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "alias")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	deferredPin := migrationChecksum(migrations.DeferredBaselineSQL())
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "deferred"}]; got != deferredPin {
		t.Fatalf("001 deferred receipt = %q, want %q", got, deferredPin)
	}
}

// TestAdoptRejectsUnknownDeferredPin proves a deferred-004 receipt that
// matches neither known pin fails closed instead of adopting as full.
func TestAdoptRejectsUnknownDeferredPin(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:     legacy557Checksum,
		{path: legacy559Path, variant: "full"}:     legacy559Checksum,
		{path: legacy004Path, variant: "deferred"}: "bogus-004",
	})

	err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "bogus-004")}, ledger, trackedLogger())
	if err == nil {
		t.Fatal("adoptOrPromoteBaselines() error = nil, want the unknown-pin refusal")
	}
	if !strings.Contains(err.Error(), "matches neither known deferred pin") {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want the unknown-pin refusal", err)
	}
}

// TestAdoptRecordsFullWhenContentValid proves valid substring indexes adopt
// the full baseline directly: with nothing deferred, the full request needs
// no deferred receipt. The validity probe answers per call (valid during
// adoption, invalid during the promotion recheck) so the full receipt must
// come from the adoption block itself: if the variant selection slipped to
// deferred, the promotion recheck refuses to backfill it.
func TestAdoptRecordsFullWhenContentValid(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t,
		catalogProofRule(true, true, true),
		invalidNamesRule(),
		retiredTablesRule(),
		rolePolicyRule(true),
		scriptedRule{
			match:   "eshu_content_substring_indexes_valid()",
			columns: []string{"valid"},
			rows:    [][]driver.Value{{true}},
			rowsByCall: map[int][][]driver.Value{
				1: {{false}},
			},
		},
	)
	ledger := adoptionLedger(legacyPinLedger())

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "valid-full")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	fullPin := migrationChecksum(fullBaseline001SQL)
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; got != fullPin {
		t.Fatalf("001 full receipt = %q, want %q", got, fullPin)
	}
	if _, ok := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "deferred"}]; ok {
		t.Fatal("valid-content adoption recorded a deferred receipt")
	}
}

// TestAdoptRecordsFullWithFull004Present proves a database that completed
// the 004 full build adopts the full baseline even when a deferred-004
// receipt also lingers.
func TestAdoptRecordsFullWithFull004Present(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:     legacy557Checksum,
		{path: legacy559Path, variant: "full"}:     legacy559Checksum,
		{path: legacy004Path, variant: "full"}:     "test-full-004",
		{path: legacy004Path, variant: "deferred"}: legacyContentStoreDeferredChecksum,
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "full-004")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	fullPin := migrationChecksum(fullBaseline001SQL)
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; got != fullPin {
		t.Fatalf("001 full receipt = %q, want %q", got, fullPin)
	}
}

// TestAdopt002RefusedWithout555B proves 002 adoption requires the 555b
// legacy receipt even when every other predicate passes.
func TestAdopt002RefusedWithout555B(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(legacyPinLedger())
	delete(ledger.applied, schemaMigrationKey{path: legacy555BPath, variant: "full"})

	err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "no-555b"), adoptionDef002("no-555b")}, ledger, trackedLogger())
	if err == nil {
		t.Fatal("adoptOrPromoteBaselines() error = nil, want the 555b refusal")
	}
	if !strings.Contains(err.Error(), "555b") {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want the 555b refusal", err)
	}
	if _, ok := ledger.applied[schemaMigrationKey{path: migrations.BaselinePublicOnlyPath, variant: "full"}]; ok {
		t.Fatal("002 receipt was recorded despite the missing 555b pin")
	}
}

// TestAdoptSkipsRecorded002 proves an already-recorded 002 receipt is not
// adopted twice: only the 001 side records.
func TestAdoptSkipsRecorded002(t *testing.T) {
	t.Parallel()

	executor, _, db := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:                     legacy557Checksum,
		{path: legacy559Path, variant: "full"}:                     legacy559Checksum,
		{path: migrations.BaselinePublicOnlyPath, variant: "full"}: "test-002-pin",
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef002("recorded-002")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	inserts := 0
	for _, exec := range scriptedExecs(db) {
		if strings.Contains(exec, "INSERT INTO "+trackedLedgerTable) {
			inserts++
		}
	}
	if inserts != 1 {
		t.Fatalf("ledger INSERTs = %d, want exactly the 001 adoption (002 was already recorded)", inserts)
	}
}

// TestAdoptSkipsAdoptionWhenBaselinePresent proves a pre-squash database
// that already holds the full 001 receipt skips the whole adoption block
// without probing the catalog.
func TestAdoptSkipsAdoptionWhenBaselinePresent(t *testing.T) {
	t.Parallel()

	// No 557 receipt: with the full baseline already present and no legacy
	// pin, the run must still skip adoption cleanly (this is the 274
	// baselinePresent-true shape, distinct from the fresh-database path).
	executor, _, db := scriptedExecutor(t)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: migrations.BaselinePath, variant: "full"}: "test-full-checksum",
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "present")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	if len(scriptedExecs(db)) != 0 {
		t.Fatal("baseline-present adoption executed statements")
	}
}

// TestAdoptRoleProbeErrorAborts002 proves a failing role-policy probe fails
// the 002 adoption carrying the probe's cause.
func TestAdoptRoleProbeErrorAborts002(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("role probe boom")
	executor, _, _ := scriptedExecutor(t,
		catalogProofRule(true, true, true),
		invalidNamesRule(),
		retiredTablesRule(),
		contentValidRule(false),
		scriptedRule{match: "role_policy_state", queryErr: sentinel},
	)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:  legacy557Checksum,
		{path: legacy555BPath, variant: "full"}: legacy555BChecksum,
		{path: legacy559Path, variant: "full"}:  legacy559Checksum,
	})

	err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef002("role-boom")}, ledger, trackedLogger())
	if err == nil {
		t.Fatal("adoptOrPromoteBaselines() error = nil, want the role probe failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want it to wrap %v", err, sentinel)
	}
}
