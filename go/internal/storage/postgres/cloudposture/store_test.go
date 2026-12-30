// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeResult int64

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type fakeRows struct {
	values [][]any
	idx    int
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.values) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	row := r.values[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *sql.NullString:
			*d = row[i].(sql.NullString)
		case *sql.NullInt64:
			*d = row[i].(sql.NullInt64)
		case *sql.NullTime:
			*d = row[i].(sql.NullTime)
		case *time.Time:
			*d = row[i].(time.Time)
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

type fakeTx struct {
	execCalls      []string
	execArgs       [][]any
	execSummaries  []string
	querySummaries []string
	activeGen      sql.NullString
	commitFence    sql.NullInt64
	watermark      sql.NullTime
	insertRows     int64
	pruneRows      int64
	committed      bool
	rolledBack     bool
	execErr        error
}

func (t *fakeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.execCalls = append(t.execCalls, query)
	t.execArgs = append(t.execArgs, args)
	t.execSummaries = append(t.execSummaries, db.QuerySummaryFromContext(ctx))
	if t.execErr != nil {
		return nil, t.execErr
	}
	switch {
	case strings.Contains(query, "INSERT INTO"):
		return fakeResult(t.insertRows), nil
	case strings.Contains(query, "DELETE FROM"):
		return fakeResult(t.pruneRows), nil
	default:
		return fakeResult(0), nil
	}
}

func (t *fakeTx) QueryContext(ctx context.Context, query string, _ ...any) (db.Rows, error) {
	t.querySummaries = append(t.querySummaries, db.QuerySummaryFromContext(ctx))
	switch {
	case strings.Contains(query, "FROM ingestion_scopes"):
		return &fakeRows{values: [][]any{{t.activeGen}}}, nil
	case strings.Contains(query, "FROM generation_commit_fences"):
		return &fakeRows{values: [][]any{{t.commitFence}}}, nil
	case strings.Contains(query, "FROM scope_generations"):
		if !t.watermark.Valid {
			return &fakeRows{}, nil
		}
		return &fakeRows{values: [][]any{{t.watermark}}}, nil
	default:
		return &fakeRows{}, nil
	}
}

func (t *fakeTx) Commit() error   { t.committed = true; return nil }
func (t *fakeTx) Rollback() error { t.rolledBack = true; return nil }

type fakeDB struct {
	tx         *fakeTx
	queryCalls []string
	queryArgs  [][]any
}

func (f *fakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult(0), nil
}

func (f *fakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queryCalls = append(f.queryCalls, query)
	f.queryArgs = append(f.queryArgs, args)
	return &fakeRows{}, nil
}

func (f *fakeDB) Begin(context.Context) (db.Transaction, error) {
	return f.tx, nil
}

type nonTxDB struct{}

func (nonTxDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult(0), nil
}

func (nonTxDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &fakeRows{}, nil
}

func TestPostureStoreReplaceScopeGeneration(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("requires transaction", func(t *testing.T) {
		t.Parallel()
		store := NewPostureStore(nonTxDB{})
		_, err := store.ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-1",
		})
		if !errors.Is(err, ErrTransactionRequired) {
			t.Fatalf("error = %v, want ErrTransactionRequired", err)
		}
	})

	t.Run("superseded generation skips write", func(t *testing.T) {
		t.Parallel()
		tx := &fakeTx{activeGen: sql.NullString{String: "gen-2", Valid: true}}
		store := NewPostureStore(&fakeDB{tx: tx})
		res, err := store.ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-1", Complete: true,
			Rows: []PostureRow{{
				Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
				Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-1",
				ScanStatus: "ACTIVE", ObservedAt: now,
			}},
		})
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if !res.Superseded || res.PruneStatus != PruneStatusSuperseded || res.StaleSkipped != 1 {
			t.Fatalf("res = %+v", res)
		}
		if tx.committed || !tx.rolledBack {
			t.Fatalf("tx committed=%v rolledBack=%v, want false/true", tx.committed, tx.rolledBack)
		}
	})

	t.Run("complete generation locks upserts and prunes", func(t *testing.T) {
		t.Parallel()
		tx := &fakeTx{
			activeGen:  sql.NullString{String: "gen-2", Valid: true},
			insertRows: 1,
			pruneRows:  2,
		}
		store := NewPostureStore(&fakeDB{tx: tx})
		res, err := store.ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-2", Complete: true,
			FencingToken: 10, HasFencingToken: true, PruneWatermark: now,
			Rows: []PostureRow{{
				Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
				Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-1",
				ScanStatus: "ACTIVE", CriticalCount: 1, FencingToken: 10, ObservedAt: now,
			}},
		})
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if res.Upserted != 1 || res.Pruned != 2 || res.PruneStatus != PruneStatusApplied || res.PruneFenceSource != PruneFenceSourceBatch {
			t.Fatalf("res = %+v", res)
		}
		// scope lock, exposure (account, region) lock, upsert, prune.
		if !tx.committed || len(tx.execCalls) != 4 {
			t.Fatalf("committed=%v execCalls=%d", tx.committed, len(tx.execCalls))
		}
		if !strings.Contains(tx.execCalls[0], "hashtextextended") {
			t.Fatalf("lock SQL missing hashtextextended: %s", tx.execCalls[0])
		}
		if !strings.Contains(tx.execCalls[1], "hashtextextended") || len(tx.execArgs[1]) != 1 ||
			tx.execArgs[1][0] != "cloud_vulnerability_posture_exposure|123456789012|us-east-1" {
			t.Fatalf("exposure lock = %s %v, want the (account, region) exposure lock", tx.execCalls[1], tx.execArgs[1])
		}
		if !strings.Contains(tx.execCalls[2], "ON CONFLICT (scope_id, provider, source_service, account_id, region, resource_type, resource_id) DO UPDATE") {
			t.Fatalf("upsert SQL shape unexpected: %s", tx.execCalls[2])
		}
		if !strings.Contains(tx.execCalls[3], "DELETE FROM cloud_vulnerability_posture_current") {
			t.Fatalf("prune SQL shape unexpected: %s", tx.execCalls[3])
		}
	})

	t.Run("partial generation skips prune", func(t *testing.T) {
		t.Parallel()
		tx := &fakeTx{activeGen: sql.NullString{String: "gen-2", Valid: true}, insertRows: 1}
		store := NewPostureStore(&fakeDB{tx: tx})
		res, err := store.ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-2", Complete: false,
			Rows: []PostureRow{{
				Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
				Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-1",
				ScanStatus: "ACTIVE", ObservedAt: now,
			}},
		})
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		if res.PruneStatus != PruneStatusNotComplete || len(tx.execCalls) != 3 {
			t.Fatalf("res=%+v execCalls=%d", res, len(tx.execCalls))
		}
	})
}

func TestSnapshotStoreInsertSnapshotsImmutableSQL(t *testing.T) {
	t.Parallel()
	tx := &fakeTx{insertRows: 1}
	store := NewSnapshotStore(&fakeDB{tx: tx})
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	n, err := store.InsertSnapshots(context.Background(), []SnapshotRow{
		{
			ScopeID: "aws:123456789012:us-east-1", SnapshotDate: day,
			AccountID: "123456789012", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-1",
			CVEID: "CVE-2026-0001", PackageName: "openssl",
			ScanStatus: "ACTIVE", ResourceActive: true, SeverityLabel: "CRITICAL",
		},
		// Duplicate key within batch must dedup cleanly.
		{
			ScopeID: "aws:123456789012:us-east-1", SnapshotDate: day,
			AccountID: "123456789012", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-1",
			CVEID: "CVE-2026-0001", PackageName: "openssl",
			ScanStatus: "INACTIVE", ResourceActive: false, SeverityLabel: "LOW",
		},
	})
	if err != nil {
		t.Fatalf("InsertSnapshots() error = %v", err)
	}
	if n != 1 || !tx.committed || len(tx.execCalls) != 1 {
		t.Fatalf("n=%d committed=%v execCalls=%d", n, tx.committed, len(tx.execCalls))
	}
	if !strings.Contains(tx.execCalls[0], "ON CONFLICT (scope_id, snapshot_date, provider, source_service, account_id, region, resource_type, resource_id, cve_id, package_name, finding_key) DO NOTHING") {
		t.Fatalf("snapshot SQL must be immutable ON CONFLICT DO NOTHING with full PK: %s", tx.execCalls[0])
	}
	if len(tx.execArgs) != 1 || len(tx.execArgs[0]) == 0 {
		t.Fatalf("expected captured execArgs, got %d", len(tx.execArgs))
	}
	scopeArr, ok := tx.execArgs[0][0].(array.StringArray)
	if !ok || len(scopeArr) != 1 {
		t.Fatalf("expected batch dedup to length 1, got %T len=%d", tx.execArgs[0][0], len(scopeArr))
	}
}

func TestFindingTrustedAdvisorAndAccountStores(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("finding store complete write", func(t *testing.T) {
		t.Parallel()
		tx := &fakeTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, insertRows: 1, pruneRows: 1}
		res, err := NewFindingStore(&fakeDB{tx: tx}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-1", Complete: true,
			FencingToken: 5, HasFencingToken: true, PruneWatermark: now,
			Rows: []FindingRow{{
				Provider: "aws", SourceService: "inspector2", DedupKey: "finding-1",
				AccountID: "123456789012", Region: "us-east-1",
				SeverityLabel: "CRITICAL", RecordState: "ACTIVE",
				FencingToken: 5, ObservedAt: now,
			}},
		})
		if err != nil {
			t.Fatalf("FindingStore.ReplaceScopeGeneration() error = %v", err)
		}
		if res.Upserted != 1 || res.Pruned != 1 {
			t.Fatalf("res = %+v", res)
		}
	})

	t.Run("trusted advisor checks and resources", func(t *testing.T) {
		t.Parallel()
		txChecks := &fakeTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, insertRows: 1}
		resC, err := NewTrustedAdvisorStore(&fakeDB{tx: txChecks}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "aws:123456789012:global", GenerationID: "gen-1", Complete: true,
			FencingToken: 1, HasFencingToken: true, PruneWatermark: now,
			Rows: []TrustedAdvisorCheckRow{{
				Provider: "aws", DedupKey: "ta:123456789012:chk-1", AccountID: "123456789012",
				CheckID: "chk-1", Name: "S3 Public", Status: "ERROR", Source: "ta_check",
				FencingToken: 1, ObservedAt: now,
			}},
		})
		if err != nil || resC.Upserted != 1 {
			t.Fatalf("ReplaceChecksScopeGeneration() res=%+v err=%v", resC, err)
		}

		txRes := &fakeTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, insertRows: 1}
		resR, err := NewTrustedAdvisorStore(&fakeDB{tx: txRes}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "aws:123456789012:global", GenerationID: "gen-1", Complete: true,
			FencingToken: 1, HasFencingToken: true, PruneWatermark: now,
			Rows: []TrustedAdvisorResourceRow{{
				Provider: "aws", DedupKey: "ta-res:123456789012:chk-1:res-1", AccountID: "123456789012",
				CheckID: "chk-1", ResourceID: "res-1", Status: "WARNING",
				FencingToken: 1, ObservedAt: now,
			}},
		})
		if err != nil || resR.Upserted != 1 {
			t.Fatalf("ReplaceResourcesScopeGeneration() res=%+v err=%v", resR, err)
		}
	})

	t.Run("account metadata auto-classifies environment and rejects invalid enum", func(t *testing.T) {
		t.Parallel()
		rows, err := normalizeAccountMetadataRows("aws:org:root", "gen-1", []AccountMetadataRow{
			{Provider: "aws", AccountID: "111111111111", Alias: "acme-non-prod", ObservedAt: now},
			{Provider: "aws", AccountID: "222222222222", Alias: "acme-production", ObservedAt: now},
			{Provider: "aws", AccountID: "333333333333", Alias: "acme-products-data", ObservedAt: now},
		})
		if err != nil {
			t.Fatalf("normalizeAccountMetadataRows() error = %v", err)
		}
		if rows[0].Environment != AccountEnvNonProd || rows[1].Environment != AccountEnvProd || rows[2].Environment != AccountEnvUnknown {
			t.Fatalf("derived environments = [%s, %s, %s]", rows[0].Environment, rows[1].Environment, rows[2].Environment)
		}
		if _, err := normalizeAccountMetadataRows("aws:org:root", "gen-1", []AccountMetadataRow{
			{Provider: "aws", AccountID: "111111111111", Environment: "INVALID", ObservedAt: now},
		}); err == nil {
			t.Fatal("expected invalid environment error, got nil")
		}
	})
}

func TestQueryBuildersEnforceLimitAndDeterministicOrder(t *testing.T) {
	t.Parallel()

	pSQL, pArgs := buildPostureListSQL(PostureFilter{AccountID: "123456789012", Limit: 5000})
	if !strings.Contains(pSQL, "ORDER BY") || !strings.Contains(pSQL, "LIMIT $") {
		t.Fatalf("posture SQL missing ORDER BY or LIMIT: %s", pSQL)
	}
	if pArgs[len(pArgs)-1] != MaxQueryLimit {
		t.Fatalf("posture limit = %v, want %d", pArgs[len(pArgs)-1], MaxQueryLimit)
	}

	sSQL, sArgs := buildSnapshotListSQL(SnapshotFilter{AccountID: "123456789012", Limit: 0})
	if !strings.Contains(sSQL, "ORDER BY") || sArgs[len(sArgs)-1] != DefaultQueryLimit {
		t.Fatalf("snapshot SQL/limit unexpected: %s args=%v", sSQL, sArgs)
	}

	fSQL, fArgs := buildFindingListSQL(FindingFilter{CVEID: "CVE-2026-0001", Limit: -5})
	if !strings.Contains(fSQL, "ORDER BY") || fArgs[len(fArgs)-1] != DefaultQueryLimit {
		t.Fatalf("finding SQL/limit unexpected: %s args=%v", fSQL, fArgs)
	}

	cSQL, _ := buildTACheckListSQL(TrustedAdvisorCheckFilter{AccountID: "123456789012"})
	if !strings.Contains(cSQL, "ORDER BY") || !strings.Contains(cSQL, "LIMIT $") {
		t.Fatalf("TA check SQL unexpected: %s", cSQL)
	}

	rSQL, _ := buildTAResourceListSQL(TrustedAdvisorResourceFilter{AccountID: "123456789012"})
	if !strings.Contains(rSQL, "is_excluded = FALSE") || !strings.Contains(rSQL, "ORDER BY") {
		t.Fatalf("TA resource SQL unexpected: %s", rSQL)
	}

	aSQL, _ := buildAccountMetadataListSQL(AccountMetadataFilter{Environment: AccountEnvProd})
	if !strings.Contains(aSQL, "ORDER BY account_id, provider, scope_id") || !strings.Contains(aSQL, "LIMIT $") {
		t.Fatalf("account SQL unexpected: %s", aSQL)
	}
}

func TestPartialIndexPredicatesInAllListBuilders(t *testing.T) {
	t.Parallel()

	pSQL, _ := buildPostureListSQL(PostureFilter{
		Platform: "AMAZON_LINUX_2023", ImageDigest: "sha256:abc", ExposureTier: "internet_exposed",
	})
	for _, want := range []string{
		"AND platform <> '' AND platform = $",
		"AND image_digest <> '' AND image_digest = $",
		"AND exposure_tier <> '' AND exposure_tier = $",
	} {
		if !strings.Contains(pSQL, want) {
			t.Errorf("posture SQL missing partial-index guard %q:\n%s", want, pSQL)
		}
	}

	sSQL, _ := buildSnapshotListSQL(SnapshotFilter{CVEID: "CVE-2026-0001"})
	if !strings.Contains(sSQL, "AND cve_id <> '' AND cve_id = $") {
		t.Errorf("snapshot SQL missing partial-index guard:\n%s", sSQL)
	}

	fSQL, _ := buildFindingListSQL(FindingFilter{
		ResourceID: "i-1", ImageDigest: "sha256:abc", CVEID: "CVE-2026-0001", PackageName: "openssl",
	})
	for _, want := range []string{
		"AND resource_id <> '' AND resource_id = $",
		"AND image_digest <> '' AND image_digest = $",
		"AND cve_id <> '' AND cve_id = $",
		"AND package_name <> '' AND package_name = $",
	} {
		if !strings.Contains(fSQL, want) {
			t.Errorf("finding SQL missing partial-index guard %q:\n%s", want, fSQL)
		}
	}

	cSQL, _ := buildTACheckListSQL(TrustedAdvisorCheckFilter{AWSService: "s3"})
	if !strings.Contains(cSQL, "AND aws_service <> '' AND aws_service = $") {
		t.Errorf("TA check SQL missing partial-index guard:\n%s", cSQL)
	}

	rSQL, _ := buildTAResourceListSQL(TrustedAdvisorResourceFilter{
		TargetResourceID: "bucket-1", ResourceARN: "arn:aws:s3:::bucket-1",
	})
	for _, want := range []string{
		"AND target_resource_id <> '' AND target_resource_id = $",
		"AND resource_arn <> '' AND resource_arn = $",
	} {
		if !strings.Contains(rSQL, want) {
			t.Errorf("TA resource SQL missing partial-index guard %q:\n%s", want, rSQL)
		}
	}

	aSQL, _ := buildAccountMetadataListSQL(AccountMetadataFilter{OrgUnitID: "ou-1234"})
	if !strings.Contains(aSQL, "AND org_unit_id <> '' AND org_unit_id = $") {
		t.Errorf("account SQL missing partial-index guard:\n%s", aSQL)
	}
}

func TestAccountMetadataGetByAccountIDGuardsAndOrder(t *testing.T) {
	t.Parallel()

	t.Run("empty account_id returns not found without querying DB", func(t *testing.T) {
		t.Parallel()
		fdb := &fakeDB{}
		store := NewAccountMetadataStore(fdb)
		for _, id := range []string{"", "   ", "\t\n"} {
			row, found, err := store.GetByAccountID(context.Background(), []string{"s-1"}, "aws", id)
			if err != nil || found || row.AccountID != "" {
				t.Fatalf("GetByAccountID(%q) = (%+v, %v, %v), want (zero, false, nil)", id, row, found, err)
			}
		}
		if len(fdb.queryCalls) != 0 {
			t.Fatalf("empty accountID must not query DB; got %d queries", len(fdb.queryCalls))
		}
	})

	t.Run("non-empty account_id orders by freshness", func(t *testing.T) {
		t.Parallel()
		fdb := &fakeDB{}
		store := NewAccountMetadataStore(fdb)
		_, found, err := store.GetByAccountID(context.Background(), []string{"s-1", "s-2"}, "aws", "123456789012")
		if err != nil || found {
			t.Fatalf("GetByAccountID() = (%v, %v), want (false, nil)", found, err)
		}
		if len(fdb.queryCalls) != 1 {
			t.Fatalf("expected 1 query, got %d", len(fdb.queryCalls))
		}
		q := fdb.queryCalls[0]
		if !strings.Contains(q, "WHERE account_id = $1") ||
			!strings.Contains(q, `ORDER BY observed_at DESC, fencing_token DESC, generation_id COLLATE "C" DESC, scope_id ASC`) ||
			!strings.Contains(q, "LIMIT 1") {
			t.Fatalf("unexpected GetByAccountID SQL:\n%s", q)
		}
	})
}

func TestResolvePruneFenceMissingWatermarkAndQuerySummary(t *testing.T) {
	t.Parallel()

	t.Run("missing watermark skips prune across all fence sources", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			hasToken    bool
			token       int64
			commitFence sql.NullInt64
			isActive    bool
		}{
			{name: "batch_source", hasToken: true, token: 10, isActive: true},
			{name: "commit_fence_source", hasToken: false, commitFence: sql.NullInt64{Int64: 20, Valid: true}, isActive: true},
			{name: "generation_watermark_source", hasToken: false, isActive: true},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tx := &fakeTx{commitFence: tc.commitFence, watermark: sql.NullTime{Valid: false}}
				fence, err := resolvePruneFence(context.Background(), tx, "scope-1", "gen-1", tc.hasToken, tc.token, time.Time{}, tc.isActive)
				if err != nil {
					t.Fatalf("resolvePruneFence() error = %v", err)
				}
				if !fence.skip {
					t.Fatalf("resolvePruneFence() = %+v, want skip=true when watermark is zero", fence)
				}
			})
		}
	})

	t.Run("query summary propagates to upsert fence lookup and prune", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		tx := &fakeTx{
			activeGen:  sql.NullString{String: "gen-1", Valid: true},
			watermark:  sql.NullTime{Time: now, Valid: true},
			insertRows: 1,
			pruneRows:  1,
		}
		store := NewPostureStore(&fakeDB{tx: tx})
		_, err := store.ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-1", Complete: true,
			Rows: []PostureRow{{
				Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
				Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-1",
				ScanStatus: "ACTIVE", ObservedAt: now,
			}},
		})
		if err != nil {
			t.Fatalf("ReplaceScopeGeneration() error = %v", err)
		}
		const wantSummary = "cloud_vulnerability_posture.replace_scope_generation"
		for i, s := range tx.execSummaries {
			if s != wantSummary {
				t.Errorf("execSummaries[%d] = %q, want %q", i, s, wantSummary)
			}
		}
		for i, s := range tx.querySummaries {
			if s != wantSummary {
				t.Errorf("querySummaries[%d] = %q, want %q", i, s, wantSummary)
			}
		}
	})

	t.Run("nullableFloat64String preserves full precision", func(t *testing.T) {
		t.Parallel()
		v := 0.123456789
		if got := nullableFloat64String(&v); got != "0.123456789" {
			t.Fatalf("nullableFloat64String(%v) = %q, want %q", v, got, "0.123456789")
		}
	})
}

func TestNormalizeSnapshotRowsTrimmingAndPKDistinction(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	scanned := time.Date(2026, 12, 10, 11, 30, 0, 0, time.UTC)
	rows, err := normalizeSnapshotRows([]SnapshotRow{
		{
			ScopeID: " scope-1 ", SnapshotDate: day,
			Provider: " aws ", SourceService: " inspector2 ",
			AccountID: " 123456789012 ", Region: " us-east-1 ",
			ResourceType: " aws_ec2_instance ", ResourceID: " i-1 ",
			CVEID: " CVE-2026-0001 ", PackageName: " openssl ", FindingKey: " fk-1 ",
			ScanStatus: " ACTIVE ", Truncated: true, LastScannedAt: &scanned,
		},
		// Same identity after trimming -> deduplicated
		{
			ScopeID: "scope-1", SnapshotDate: day,
			Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-1",
			CVEID: "CVE-2026-0001", PackageName: "openssl", FindingKey: "fk-1",
			ScanStatus: "INACTIVE",
		},
		// Distinct finding_key -> kept
		{
			ScopeID: "scope-1", SnapshotDate: day,
			Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-1",
			CVEID: "CVE-2026-0001", PackageName: "openssl", FindingKey: "fk-2",
			ScanStatus: "ACTIVE",
		},
		// Distinct source_service -> kept
		{
			ScopeID: "scope-1", SnapshotDate: day,
			Provider: "aws", SourceService: "securityhub",
			AccountID: "123456789012", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-1",
			CVEID: "CVE-2026-0001", PackageName: "openssl", FindingKey: "fk-1",
			ScanStatus: "ACTIVE",
		},
	})
	if err != nil {
		t.Fatalf("normalizeSnapshotRows() error = %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3 (dedup trimmed duplicate, keep distinct finding_key and source_service)", len(rows))
	}
	if rows[0].Provider != "aws" || rows[0].SourceService != "inspector2" ||
		rows[0].CVEID != "CVE-2026-0001" || rows[0].PackageName != "openssl" ||
		rows[0].FindingKey != "fk-1" || rows[0].ScanStatus != "ACTIVE" ||
		!rows[0].Truncated || rows[0].LastScannedAt == nil || !rows[0].LastScannedAt.Equal(scanned) {
		t.Fatalf("unexpected normalized row[0]: %+v", rows[0])
	}
}
