// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func sampleSnapshotRow(resID string, day time.Time) SnapshotRow {
	yes := true
	return SnapshotRow{
		ScopeID: "scope-1", SnapshotDate: day,
		Provider: "aws", SourceService: "inspector2",
		AccountID: "123456789012", Region: "us-east-1",
		ResourceType: "aws_ec2_instance", ResourceID: resID,
		CVEID: "CVE-2026-0001", PackageName: "openssl", FindingKey: "fk-1",
		ScanStatus: "ACTIVE", ResourceActive: true, SeverityLabel: "CRITICAL",
		FixAvailable: &yes, ExploitAvailable: &yes, LastScannedAt: &day,
	}
}

func TestSnapshotStoreInsertSnapshotsCoverage(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	sentinel := errors.New("snap-boom")

	t.Run("nil store nil DB empty batch invalid row and non-tx DB", func(t *testing.T) {
		t.Parallel()
		var nilStore *SnapshotStore
		if _, err := nilStore.InsertSnapshots(context.Background(), nil); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewSnapshotStore(nil).InsertSnapshots(context.Background(), nil); err == nil {
			t.Fatal("expected error for nil DB")
		}
		if n, err := NewSnapshotStore(nonTxDB{}).InsertSnapshots(context.Background(), nil); err != nil || n != 0 {
			t.Fatalf("empty batch got (%d, %v), want (0, nil)", n, err)
		}
		if _, err := NewSnapshotStore(nonTxDB{}).InsertSnapshots(context.Background(), []SnapshotRow{{}}); err == nil {
			t.Fatal("expected normalize error")
		}
		if _, err := NewSnapshotStore(nonTxDB{}).InsertSnapshots(context.Background(), []SnapshotRow{sampleSnapshotRow("i-1", day)}); !errors.Is(err, ErrTransactionRequired) {
			t.Fatalf("err = %v, want ErrTransactionRequired", err)
		}
		if _, err := NewSnapshotStore(&stubDB{beginErr: sentinel}).InsertSnapshots(context.Background(), []SnapshotRow{sampleSnapshotRow("i-1", day)}); !errors.Is(err, sentinel) {
			t.Fatalf("begin err = %v", err)
		}
	})

	t.Run("multi-batch insert succeeds without rollback", func(t *testing.T) {
		t.Parallel()
		rows := make([]SnapshotRow, upsertBatchSize+1)
		for i := range rows {
			rows[i] = sampleSnapshotRow(fmt.Sprintf("i-%04d", i+1), day)
		}
		tx := &stubTx{upsertRows: 10}
		n, err := NewSnapshotStore(&stubDB{tx: tx}).InsertSnapshots(context.Background(), rows)
		if err != nil || n != 20 || tx.upsertCalls != 2 || !tx.committed || tx.rolledBack {
			t.Fatalf("n=%d calls=%d err=%v committed=%v rolledBack=%v", n, tx.upsertCalls, err, tx.committed, tx.rolledBack)
		}
	})

	for _, tc := range []struct {
		name string
		tx   *stubTx
	}{
		{name: "insert exec error", tx: &stubTx{upsertErr: sentinel}},
		{name: "insert rows affected error", tx: &stubTx{upsertRowsAffectedErr: sentinel}},
		{name: "commit error", tx: &stubTx{upsertRows: 1, commitErr: sentinel}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewSnapshotStore(&stubDB{tx: tc.tx}).InsertSnapshots(context.Background(), []SnapshotRow{sampleSnapshotRow("i-1", day)})
			if !errors.Is(err, sentinel) || !tc.tx.rolledBack {
				t.Fatalf("err=%v rolledBack=%v", err, tc.tx.rolledBack)
			}
		})
	}
}

func TestSnapshotStoreListByDateAndListDates(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	sentinel := errors.New("snap-list-fail")
	vals := []any{
		"scope-1", day, "aws", "inspector2", "123456789012",
		"us-east-1", "aws_ec2_instance", "i-1", "CVE-2026-0001", "openssl",
		"fk-1", "1.0", "1.1", "ACTIVE", false,
		true, "CRITICAL",
		sql.NullBool{Bool: true, Valid: true},
		sql.NullBool{Bool: false, Valid: true},
		"AL2023",
		"sha256:abc", "gen-1",
		sql.NullTime{Time: day, Valid: true},
		day,
	}

	var nilStore *SnapshotStore
	if _, err := nilStore.ListByDate(context.Background(), SnapshotFilter{}); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := NewSnapshotStore(nil).ListByDate(context.Background(), SnapshotFilter{}); err == nil {
		t.Fatal("expected error for nil DB")
	}
	if _, err := NewSnapshotStore(&stubDB{queryErr: sentinel}).ListByDate(context.Background(), SnapshotFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("query err = %v", err)
	}
	if _, err := NewSnapshotStore(&stubDB{queryRows: &stubRows{values: [][]any{vals}, scanErr: sentinel}}).ListByDate(context.Background(), SnapshotFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("scan err = %v", err)
	}
	if _, err := NewSnapshotStore(&stubDB{queryRows: &stubRows{err: sentinel}}).ListByDate(context.Background(), SnapshotFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("rows.Err = %v", err)
	}

	db := &stubDB{queryRows: &stubRows{values: [][]any{vals}}}
	got, err := NewSnapshotStore(db).ListByDate(context.Background(), SnapshotFilter{
		ScopeIDs: []string{"scope-1"}, SnapshotDate: day, Provider: "aws", SourceService: "inspector2",
		AccountID: "123456789012", Region: "us-east-1", ResourceType: "aws_ec2_instance",
		ResourceID: "i-1", CVEID: "CVE-2026-0001", PackageName: "openssl", FindingKey: "fk-1",
		Limit: 10, Offset: 2,
	})
	if err != nil || len(got) != 1 || got[0].FixAvailable == nil || !*got[0].FixAvailable || got[0].LastScannedAt == nil {
		t.Fatalf("ListByDate got=%+v err=%v", got, err)
	}
	if !strings.Contains(db.queryCalls[0], "scope_id = ANY($1::text[])") ||
		!strings.Contains(db.queryCalls[0], "snapshot_date = $2::date") ||
		!strings.Contains(db.queryCalls[0], "OFFSET $13") {
		t.Fatalf("unexpected SQL:\n%s", db.queryCalls[0])
	}
	bareSQL, bareArgs := buildSnapshotListSQL(SnapshotFilter{})
	if strings.Contains(bareSQL, "OFFSET") || strings.Contains(bareSQL, "scope_id = ANY") || strings.Contains(bareSQL, "snapshot_date =") || len(bareArgs) != 1 {
		t.Fatalf("unexpected bare SQL: %s args=%v", bareSQL, bareArgs)
	}

	// ListDates coverage
	if _, err := nilStore.ListDates(context.Background(), nil, "", 10); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := NewSnapshotStore(nil).ListDates(context.Background(), nil, "", 10); err == nil {
		t.Fatal("expected error for nil DB")
	}
	if _, err := NewSnapshotStore(&stubDB{queryErr: sentinel}).ListDates(context.Background(), nil, "", 10); !errors.Is(err, sentinel) {
		t.Fatalf("ListDates query err = %v", err)
	}
	if _, err := NewSnapshotStore(&stubDB{queryRows: &stubRows{values: [][]any{{day}}, scanErr: sentinel}}).ListDates(context.Background(), nil, "", 10); !errors.Is(err, sentinel) {
		t.Fatalf("ListDates scan err = %v", err)
	}
	if _, err := NewSnapshotStore(&stubDB{queryRows: &stubRows{err: sentinel}}).ListDates(context.Background(), nil, "", 10); !errors.Is(err, sentinel) {
		t.Fatalf("ListDates rows.Err = %v", err)
	}
	dbDates := &stubDB{queryRows: &stubRows{values: [][]any{{day}}}}
	dates, err := NewSnapshotStore(dbDates).ListDates(context.Background(), []string{"s-1"}, "123456789012", 5)
	if err != nil || len(dates) != 1 || !dates[0].Equal(day) {
		t.Fatalf("ListDates got=%v err=%v", dates, err)
	}
	if !strings.Contains(dbDates.queryCalls[0], "scope_id = ANY($1::text[])") || !strings.Contains(dbDates.queryCalls[0], "account_id = $2") {
		t.Fatalf("unexpected ListDates SQL: %s", dbDates.queryCalls[0])
	}
	dbDatesBare := &stubDB{queryRows: &stubRows{}}
	if _, err := NewSnapshotStore(dbDatesBare).ListDates(context.Background(), nil, "  ", 5); err != nil {
		t.Fatalf("bare ListDates err = %v", err)
	}
	if strings.Contains(dbDatesBare.queryCalls[0], "scope_id = ANY") || strings.Contains(dbDatesBare.queryCalls[0], "account_id =") {
		t.Fatalf("unexpected bare ListDates SQL: %s", dbDatesBare.queryCalls[0])
	}
}

func TestNormalizeSnapshotRowsValidationDefaultsAndSort(t *testing.T) {
	t.Parallel()
	d1 := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)

	base := sampleSnapshotRow("i-1", d1)
	badCases := []func(*SnapshotRow){
		func(r *SnapshotRow) { r.ScopeID = "" },
		func(r *SnapshotRow) { r.SnapshotDate = time.Time{} },
		func(r *SnapshotRow) { r.AccountID = "" },
		func(r *SnapshotRow) { r.Region = "" },
		func(r *SnapshotRow) { r.ResourceType = "" },
		func(r *SnapshotRow) { r.ResourceID = "" },
	}
	for i, mutate := range badCases {
		r := base
		mutate(&r)
		if _, err := normalizeSnapshotRows([]SnapshotRow{r}); err == nil {
			t.Fatalf("badCases[%d] expected error", i)
		}
	}

	// Defaults when Provider, SourceService, ScanStatus are blank.
	defRows, err := normalizeSnapshotRows([]SnapshotRow{{
		ScopeID: "s", SnapshotDate: d1, AccountID: "111", Region: "us-east-1",
		ResourceType: "t", ResourceID: "r",
	}})
	if err != nil || defRows[0].Provider != "aws" || defRows[0].SourceService != "inspector2" || defRows[0].ScanStatus != "UNKNOWN" {
		t.Fatalf("defaults got=%+v err=%v", defRows, err)
	}

	// Full 11-key sort order.
	mk := func(scope string, day time.Time, prov, svc, acct, reg, rtype, rid, cve, pkg, fk string) SnapshotRow {
		return SnapshotRow{
			ScopeID: scope, SnapshotDate: day, Provider: prov, SourceService: svc,
			AccountID: acct, Region: reg, ResourceType: rtype, ResourceID: rid,
			CVEID: cve, PackageName: pkg, FindingKey: fk, ScanStatus: "ACTIVE",
		}
	}
	sorted, err := normalizeSnapshotRows([]SnapshotRow{
		mk("s2", d1, "aws", "inspector2", "111", "us-east-1", "t1", "r1", "c1", "p1", "f1"),
		mk("s1", d2, "aws", "inspector2", "111", "us-east-1", "t1", "r1", "c1", "p1", "f1"),
		mk("s1", d1, "gcp", "inspector2", "111", "us-east-1", "t1", "r1", "c1", "p1", "f1"),
		mk("s1", d1, "aws", "securityhub", "111", "us-east-1", "t1", "r1", "c1", "p1", "f1"),
		mk("s1", d1, "aws", "inspector2", "222", "us-east-1", "t1", "r1", "c1", "p1", "f1"),
		mk("s1", d1, "aws", "inspector2", "111", "us-west-2", "t1", "r1", "c1", "p1", "f1"),
		mk("s1", d1, "aws", "inspector2", "111", "us-east-1", "t2", "r1", "c1", "p1", "f1"),
		mk("s1", d1, "aws", "inspector2", "111", "us-east-1", "t1", "r2", "c1", "p1", "f1"),
		mk("s1", d1, "aws", "inspector2", "111", "us-east-1", "t1", "r1", "c2", "p1", "f1"),
		mk("s1", d1, "aws", "inspector2", "111", "us-east-1", "t1", "r1", "c1", "p2", "f1"),
		mk("s1", d1, "aws", "inspector2", "111", "us-east-1", "t1", "r1", "c1", "p1", "f2"),
		mk("s1", d1, "aws", "inspector2", "111", "us-east-1", "t1", "r1", "c1", "p1", "f1"),
	})
	if err != nil || len(sorted) != 12 {
		t.Fatalf("sorted len=%d err=%v", len(sorted), err)
	}
	if sorted[0].FindingKey != "f1" || sorted[1].FindingKey != "f2" ||
		sorted[2].PackageName != "p2" || sorted[3].CVEID != "c2" ||
		sorted[4].ResourceID != "r2" || sorted[5].ResourceType != "t2" ||
		sorted[6].Region != "us-west-2" || sorted[7].AccountID != "222" ||
		sorted[8].SourceService != "securityhub" || sorted[9].Provider != "gcp" ||
		!sorted[10].SnapshotDate.Equal(d2) || sorted[11].ScopeID != "s2" {
		t.Fatalf("unexpected snapshot sort order: %+v", sorted)
	}
}
