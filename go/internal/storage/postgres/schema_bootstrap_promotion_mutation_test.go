// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// The tests in this file drive the deferred-to-full promotion, the 002
// adoption refusals, and the receipt-write failures over the scripted
// driver (see schema_bootstrap_scripted_test.go).

// TestAdoptPromotesDeferredToFull proves a full 001 request with a valid
// deferred receipt and valid substring indexes promotes ledger-only to the
// full receipt without executing DDL.
func TestAdoptPromotesDeferredToFull(t *testing.T) {
	t.Parallel()

	executor, _, db := scriptedExecutor(t, contentValidRule(true))
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: migrations.BaselinePath, variant: "deferred"}: migrationChecksum(migrations.DeferredBaselineSQL()),
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "promote")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	fullPin := migrationChecksum(fullBaseline001SQL)
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; got != fullPin {
		t.Fatalf("001 full receipt = %q, want %q", got, fullPin)
	}
	if !execLogContains(db, "INSERT INTO "+trackedLedgerTable) {
		t.Fatal("ledger-only promotion did not record the full receipt")
	}
	for _, exec := range scriptedExecs(db) {
		if strings.Contains(exec, "promote") {
			t.Fatalf("ledger-only promotion executed definition DDL: %q", exec)
		}
	}
}

// TestAdoptPromotionRejectsPinMismatch proves a deferred receipt that does
// not match the shipped deferred pin fails the promotion instead of
// recording full.
func TestAdoptPromotionRejectsPinMismatch(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, contentValidRule(true))
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: migrations.BaselinePath, variant: "deferred"}: "bogus-deferred",
	})

	err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "promote-bogus")}, ledger, trackedLogger())
	if err == nil {
		t.Fatal("adoptOrPromoteBaselines() error = nil, want the promotion refusal")
	}
	if !strings.Contains(err.Error(), "promotion refused") {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want the promotion refusal", err)
	}
	if _, ok := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; ok {
		t.Fatal("full receipt was recorded despite the pin mismatch")
	}
}

// TestAdoptLeavesDeferredVariantAlone proves a deferred-variant 001 request
// never promotes to full: the promotion only serves full requests whose
// deferred receipt already exists.
func TestAdoptLeavesDeferredVariantAlone(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, contentValidRule(true))
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: migrations.BaselinePath, variant: "deferred"}: migrationChecksum(migrations.DeferredBaselineSQL()),
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("deferred", "stay-deferred")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	if _, ok := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; ok {
		t.Fatal("deferred-variant request was promoted to full")
	}
}

// TestAdoptSkipsPromotionWithout001 proves the promotion needs the 001
// definition in the request: a 002-only run leaves the deferred receipt
// alone even with valid indexes.
func TestAdoptSkipsPromotionWithout001(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, contentValidRule(true))
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: migrations.BaselinePath, variant: "deferred"}: migrationChecksum(migrations.DeferredBaselineSQL()),
	})

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef002("no-001")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	if _, ok := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; ok {
		t.Fatal("002-only run promoted the 001 baseline to full")
	}
}

// TestAdoptPromotionSeesAdoptedDeferredReceipt proves the assignment seam
// between adoption and promotion: a pre-squash database whose deferred
// receipt is adopted in this same run (first probe says invalid) promotes
// ledger-only once the second probe says valid, so the run converges to
// the full receipt without DDL.
func TestAdoptPromotionSeesAdoptedDeferredReceipt(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t,
		catalogProofRule(true, true, true),
		invalidNamesRule(),
		retiredTablesRule(),
		rolePolicyRule(true),
		scriptedRule{
			match:   "eshu_content_substring_indexes_valid()",
			columns: []string{"valid"},
			rows:    [][]driver.Value{{false}},
			rowsByCall: map[int][][]driver.Value{
				1: {{true}},
			},
		},
	)
	ledger := adoptionLedger(legacyPinLedger())

	if err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef("full", "adopt-then-promote")}, ledger, trackedLogger()); err != nil {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want nil", err)
	}
	fullPin := migrationChecksum(fullBaseline001SQL)
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "full"}]; got != fullPin {
		t.Fatalf("001 full receipt = %q, want %q", got, fullPin)
	}
	if got := ledger.applied[schemaMigrationKey{path: migrations.BaselinePath, variant: "deferred"}]; got != migrationChecksum(migrations.DeferredBaselineSQL()) {
		t.Fatalf("001 deferred receipt = %q, want the deferred pin", got)
	}
}

// TestAdopt002RefusedOutsidePublic proves 002 adoption requires the public
// schema even when the 555b pin and the role policy are present.
func TestAdopt002RefusedOutsidePublic(t *testing.T) {
	t.Parallel()

	executor, _, _ := scriptedExecutor(t, successProbeRules(false)...)
	ledger := adoptionLedger(map[schemaMigrationKey]string{
		{path: legacy557Path, variant: "full"}:     legacy557Checksum,
		{path: legacy555BPath, variant: "full"}:    legacy555BChecksum,
		{path: legacy559Path, variant: "full"}:     legacy559Checksum,
		{path: legacy004Path, variant: "deferred"}: legacyContentStoreDeferredChecksum,
	})
	ledger.schema = "tenant1"

	err := executor.adoptOrPromoteBaselines(context.Background(),
		[]Definition{adoptionDef002("tenant")}, ledger, trackedLogger())
	if err == nil {
		t.Fatal("adoptOrPromoteBaselines() error = nil, want the public-schema refusal")
	}
	if !strings.Contains(err.Error(), "current_schema") {
		t.Fatalf("adoptOrPromoteBaselines() error = %v, want the public-schema refusal", err)
	}
	if _, ok := ledger.applied[schemaMigrationKey{path: migrations.BaselinePublicOnlyPath, variant: "full"}]; ok {
		t.Fatal("002 receipt was recorded for a non-public schema")
	}
}

// TestAdoptReceiptWriteFailuresWrapCause proves every baseline receipt
// write carries the executor's failure: the 001 adoption, the 002
// adoption, and the deferred-to-full promotion each wrap the cause.
func TestAdoptReceiptWriteFailuresWrapCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("receipt insert boom")

	t.Run("001-adoption", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t,
			append(successProbeRules(false), scriptedRule{match: "INSERT INTO ", execErr: sentinel})...,
		)
		ledger := adoptionLedger(map[schemaMigrationKey]string{
			{path: legacy557Path, variant: "full"}:     legacy557Checksum,
			{path: legacy559Path, variant: "full"}:     legacy559Checksum,
			{path: legacy004Path, variant: "deferred"}: legacyContentStoreDeferredChecksum,
		})

		err := executor.adoptOrPromoteBaselines(context.Background(),
			[]Definition{adoptionDef("full", "insert-boom")}, ledger, trackedLogger())
		if err == nil {
			t.Fatal("adoptOrPromoteBaselines() error = nil, want the receipt failure")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("adoptOrPromoteBaselines() error = %v, want it to wrap %v", err, sentinel)
		}
	})

	t.Run("002-adoption", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t,
			append(successProbeRules(true), scriptedRule{match: "INSERT INTO ", execErr: sentinel})...,
		)
		ledger := adoptionLedger(map[schemaMigrationKey]string{
			{path: migrations.BaselinePath, variant: "full"}: "test-full-checksum",
			{path: legacy557Path, variant: "full"}:           legacy557Checksum,
			{path: legacy555BPath, variant: "full"}:          legacy555BChecksum,
		})

		err := executor.adoptOrPromoteBaselines(context.Background(),
			[]Definition{adoptionDef002("insert-boom")}, ledger, trackedLogger())
		if err == nil {
			t.Fatal("adoptOrPromoteBaselines() error = nil, want the receipt failure")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("adoptOrPromoteBaselines() error = %v, want it to wrap %v", err, sentinel)
		}
	})

	t.Run("promotion", func(t *testing.T) {
		t.Parallel()

		executor, _, _ := scriptedExecutor(t,
			contentValidRule(true),
			scriptedRule{match: "INSERT INTO ", execErr: sentinel},
		)
		ledger := adoptionLedger(map[schemaMigrationKey]string{
			{path: migrations.BaselinePath, variant: "deferred"}: migrationChecksum(migrations.DeferredBaselineSQL()),
		})

		err := executor.adoptOrPromoteBaselines(context.Background(),
			[]Definition{adoptionDef("full", "promote-boom")}, ledger, trackedLogger())
		if err == nil {
			t.Fatal("adoptOrPromoteBaselines() error = nil, want the receipt failure")
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("adoptOrPromoteBaselines() error = %v, want it to wrap %v", err, sentinel)
		}
	})
}
