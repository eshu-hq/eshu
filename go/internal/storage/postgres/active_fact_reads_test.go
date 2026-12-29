// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type noopLSNReader struct{}

func (noopLSNReader) ReadAtOrAfterLSN(context.Context, string, func(context.Context, db.Queryer) error) error {
	return nil
}

func TestFactStoreEnvAndActiveReadForwarders(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	inst := &telemetry.Instruments{}
	logger := slog.Default()
	lsn := noopLSNReader{}
	store := FactStore{
		database:             q,
		instruments:          inst,
		logger:               logger,
		lsnReader:            lsn,
		impactStaticSnapshot: true,
	}
	env := store.env()
	if env.DB != q || env.Instruments != inst || env.Logger != logger || env.LSN != lsn || !env.StaticSnapshot {
		t.Fatalf("FactStore.env() = %+v, want all fields forwarded", env)
	}

	converted := toRootSupplyChainImpactResolvedIDs([]activefacts.SupplyChainImpactResolvedID{
		{ID: "f-1", DomainFamily: "code"},
		{ID: "f-2", DomainFamily: "supply_chain"},
	})
	if len(converted) != 2 || converted[0].id != "f-1" || converted[0].domainFamily != "code" || converted[1].id != "f-2" {
		t.Fatalf("toRootSupplyChainImpactResolvedIDs() = %+v", converted)
	}

	// Nil-DB fail-closed checks on root forwarders.
	nilStore := FactStore{}
	ctx := context.Background()
	if _, err := nilStore.ListActivePackageOwnershipFacts(ctx); err == nil {
		t.Fatal("ListActivePackageOwnershipFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveInTreeManifestOwners(ctx); err == nil {
		t.Fatal("ListActiveInTreeManifestOwners(nil) expected error")
	}
	if _, err := nilStore.ListScopeCodeImportFileFacts(ctx, "s", "g"); err == nil {
		t.Fatal("ListScopeCodeImportFileFacts(nil) expected error")
	}
	if _, _, err := nilStore.ListActiveSupplyChainImpactFacts(ctx, contractsupply.SupplyChainImpactFactFilter{CVEIDs: []string{"CVE-1"}}); err == nil {
		t.Fatal("ListActiveSupplyChainImpactFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveContainerImageCIFacts(ctx, "repo-1"); err == nil {
		t.Fatal("ListActiveContainerImageCIFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveCICDRunCorrelationFacts(ctx, []string{"sha256:1"}, nil); err == nil {
		t.Fatal("ListActiveCICDRunCorrelationFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveCICDWorkflowImageFacts(ctx, []string{"repo-1"}); err == nil {
		t.Fatal("ListActiveCICDWorkflowImageFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveRepositoryFacts(ctx); err == nil {
		t.Fatal("ListActiveRepositoryFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveContainerImageSLSAFacts(ctx); err == nil {
		t.Fatal("ListActiveContainerImageSLSAFacts(nil) expected error")
	}
	if _, err := nilStore.ListScopeContainerImageContentEntityFacts(ctx, "s", "g"); err == nil {
		t.Fatal("ListScopeContainerImageContentEntityFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveSBOMAttestationAttachmentFacts(ctx, []string{"sha256:1"}); err == nil {
		t.Fatal("ListActiveSBOMAttestationAttachmentFacts(nil) expected error")
	}
	if _, err := (&nilStore).ListActiveContainerImageIdentityFacts(ctx); err == nil {
		t.Fatal("ListActiveContainerImageIdentityFacts(nil) expected error")
	}
	if _, err := nilStore.ListActiveContainerImageIdentityWarnings(ctx); err == nil {
		t.Fatal("ListActiveContainerImageIdentityWarnings(nil) expected error")
	}
	if _, _, err := nilStore.ListActiveKubernetesCorrelationOCISourceFacts(ctx); err == nil {
		t.Fatal("ListActiveKubernetesCorrelationOCISourceFacts(nil) expected error")
	}
}

type fixedRowsAffectedResult struct {
	rows int64
	err  error
}

func (r fixedRowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r fixedRowsAffectedResult) RowsAffected() (int64, error) { return r.rows, r.err }

type stubLSNReader struct {
	queryer db.Queryer
	calls   int
}

func (s *stubLSNReader) ReadAtOrAfterLSN(ctx context.Context, _ string, fn func(context.Context, db.Queryer) error) error {
	s.calls++
	return fn(ctx, s.queryer)
}

func TestIngestionReopenEpochHelpers(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	if _, err := (&FactStore{}).ProbeKubernetesTopologyReopenEpoch(ctx); err == nil {
		t.Fatal("expected nil DB error for topology epoch probe")
	}

	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{int64(3), sql.NullTime{Time: ts, Valid: true}, "fp-topo"}}},
			{Data: [][]any{{int64(0), sql.NullTime{Valid: false}, ""}}},
			{FailWith: errors.New("probe boom")},
		},
	}
	ing := IngestionStore{database: q}
	if err := ing.RecordKubernetesCorrelationReopenEpoch(ctx, "scope-1", ts, reducercontract.KubernetesCorrelationReopenEpoch{
		EpochCount: 2, EpochMaxObservedAt: &ts, EpochFingerprint: "fp-corr",
	}); err != nil {
		t.Fatalf("RecordKubernetesCorrelationReopenEpoch() error = %v", err)
	}
	if err := ing.RecordKubernetesTopologyReopenEpoch(ctx, "scope-1", ts, reducercontract.KubernetesTopologyReopenEpoch{
		EpochCount: 3, EpochMaxObservedAt: &ts, EpochFingerprint: "fp-topo",
	}); err != nil {
		t.Fatalf("RecordKubernetesTopologyReopenEpoch() error = %v", err)
	}
	if len(q.Execs) != 2 {
		t.Fatalf("Execs = %d, want 2", len(q.Execs))
	}

	// Zero rows affected -> ErrExecutionClaimRejected; RowsAffected error propagates.
	qZero := &fake.ExecQueryer{
		ExecResults: []sql.Result{
			fixedRowsAffectedResult{rows: 0},
			fixedRowsAffectedResult{err: errors.New("ra err")},
			fixedRowsAffectedResult{rows: 0},
			fixedRowsAffectedResult{err: errors.New("ra err")},
		},
	}
	ingZero := IngestionStore{database: qZero}
	if err := ingZero.RecordKubernetesCorrelationReopenEpoch(ctx, "w1", ts, reducercontract.KubernetesCorrelationReopenEpoch{}); !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("correlation 0 rows err = %v, want ErrExecutionClaimRejected", err)
	}
	if err := ingZero.RecordKubernetesCorrelationReopenEpoch(ctx, "w1", ts, reducercontract.KubernetesCorrelationReopenEpoch{}); err == nil {
		t.Fatal("expected correlation RowsAffected error")
	}
	if err := ingZero.RecordKubernetesTopologyReopenEpoch(ctx, "w1", ts, reducercontract.KubernetesTopologyReopenEpoch{}); !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
		t.Fatalf("topology 0 rows err = %v, want ErrExecutionClaimRejected", err)
	}
	if err := ingZero.RecordKubernetesTopologyReopenEpoch(ctx, "w1", ts, reducercontract.KubernetesTopologyReopenEpoch{}); err == nil {
		t.Fatal("expected topology RowsAffected error")
	}

	fs := &FactStore{database: q}
	got, err := fs.ProbeKubernetesTopologyReopenEpoch(ctx)
	if err != nil || got.EpochCount != 3 || got.EpochFingerprint != "fp-topo" || got.EpochMaxObservedAt == nil || !got.EpochMaxObservedAt.Equal(ts) {
		t.Fatalf("ProbeKubernetesTopologyReopenEpoch() = (%+v, %v)", got, err)
	}
	empty, err := fs.ProbeKubernetesTopologyReopenEpoch(ctx)
	if err != nil || empty.EpochCount != 0 || empty.EpochMaxObservedAt != nil {
		t.Fatalf("empty topology epoch = (%+v, %v)", empty, err)
	}
	if _, err := fs.ProbeKubernetesTopologyReopenEpoch(ctx); err == nil {
		t.Fatal("expected topology probe error")
	}

	// LSN standby path vs StaticSnapshot bypass.
	qPrimary := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{sql.NullString{String: "0/777", Valid: true}}}},
			{FailWith: errors.New("lsn err")},
		},
	}
	qStandby := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{int64(4), sql.NullTime{Time: ts, Valid: true}, "fp-lsn"}}},
		},
	}
	lsn := &stubLSNReader{queryer: qStandby}
	fsLSN := &FactStore{database: qPrimary, lsnReader: lsn}
	gotLSN, err := fsLSN.ProbeKubernetesTopologyReopenEpoch(ctx)
	if err != nil || gotLSN.EpochCount != 4 || gotLSN.EpochFingerprint != "fp-lsn" || lsn.calls != 1 {
		t.Fatalf("LSN topology epoch = (%+v, %v, calls=%d)", gotLSN, err, lsn.calls)
	}
	if _, err := fsLSN.ProbeKubernetesTopologyReopenEpoch(ctx); err == nil {
		t.Fatal("expected LSN resolution error")
	}

	qErr := &fake.ExecQueryer{ExecErrors: []error{errors.New("exec1"), errors.New("exec2")}}
	if err := (IngestionStore{database: qErr}).RecordKubernetesCorrelationReopenEpoch(ctx, "scope-1", ts, reducercontract.KubernetesCorrelationReopenEpoch{}); err == nil {
		t.Fatal("expected correlation exec error")
	}
	if err := (IngestionStore{database: qErr}).RecordKubernetesTopologyReopenEpoch(ctx, "scope-1", ts, reducercontract.KubernetesTopologyReopenEpoch{}); err == nil {
		t.Fatal("expected topology exec error")
	}
}
