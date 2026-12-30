// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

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

type recordingQueryer struct {
	queries []string
	args    [][]any
	rows    *stubRows
	err     error
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if q.err != nil {
		return nil, q.err
	}
	if q.rows != nil {
		return q.rows, nil
	}
	return &stubRows{}, nil
}

type stubExecQueryer struct {
	queries   []string
	queryArgs [][]any
	execs     []string
	execArgs  [][]any
}

func (e *stubExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	e.queries = append(e.queries, query)
	e.queryArgs = append(e.queryArgs, args)
	return &stubRows{}, nil
}

func (e *stubExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	e.execs = append(e.execs, query)
	e.execArgs = append(e.execArgs, args)
	return stubResult{}, nil
}

type stubResult struct{}

func (stubResult) LastInsertId() (int64, error) { return 0, nil }
func (stubResult) RowsAffected() (int64, error) { return 1, nil }

type stubRows struct {
	data [][]any
	idx  int
}

func (r *stubRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	row := r.data[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *bool:
			*d = row[i].(bool)
		case *sql.NullInt64:
			*d = row[i].(sql.NullInt64)
		case *sql.NullString:
			*d = row[i].(sql.NullString)
		case *array.StringArray:
			*d = row[i].(array.StringArray)
		case *time.Time:
			*d = row[i].(time.Time)
		default:
			return errors.New("unsupported stub destination type")
		}
	}
	return nil
}

func (r *stubRows) Err() error   { return nil }
func (r *stubRows) Close() error { return nil }

func TestReadDNSRecordsEmptyGrantSkipsBackendRead(t *testing.T) {
	t.Parallel()

	recorder := &recordingQueryer{}
	reader := NewReader(recorder)
	page, err := reader.ReadDNSRecords(context.Background(), Filter{
		AllScopes: false,
	})
	if err != nil {
		t.Fatalf("ReadDNSRecords(empty grant) error = %v", err)
	}
	if len(recorder.queries) != 0 {
		t.Fatalf("expected 0 SQL queries for empty grant, got %d", len(recorder.queries))
	}
	if len(page.Records) != 0 || page.Truncated || page.NextCursor != "" {
		t.Fatalf("unexpected empty-grant page: %+v", page)
	}
}

func TestReadDNSRecordsValidatesProviderAndCursor(t *testing.T) {
	t.Parallel()

	reader := NewReader(&recordingQueryer{})
	if _, err := reader.ReadDNSRecords(context.Background(), Filter{
		AllScopes: true,
		Provider:  "oracle",
	}); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("invalid provider err = %v, want ErrInvalidFilter", err)
	}

	if _, err := reader.ReadDNSRecords(context.Background(), Filter{
		AllScopes: true,
		Cursor:    "not-valid-base64!!!",
	}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("invalid cursor err = %v, want ErrInvalidCursor", err)
	}
}

func TestCursorRoundTripAndPaginationSQL(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	rows := &stubRows{
		data: [][]any{
			{
				"dns:1", "aws", "aws:123:global:route53", "gen-1", "123", "global",
				"/hostedzone/Z1", "example.com.", "api.example.com.", "api.example.com",
				"A",
				sql.NullInt64{Int64: 60, Valid: true},
				array.StringArray{"1.2.3.4"},
				"dualstack.alb.amazonaws.com", "Z35SX", "cloud:alb:1", "cloud:zone:1",
				false, "repo-1", now,
			},
			{
				"dns:2", "aws", "aws:123:global:route53", "gen-1", "123", "global",
				"/hostedzone/Z1", "example.com.", "web.example.com.", "web.example.com",
				"CNAME",
				sql.NullInt64{},
				array.StringArray{"d111.cloudfront.net"},
				"", "", "cloud:cf:1", "cloud:zone:1",
				false, "", now,
			},
		},
	}
	recorder := &recordingQueryer{rows: rows}
	reader := NewReader(recorder)

	page, err := reader.ReadDNSRecords(context.Background(), Filter{
		AllScopes:    true,
		Provider:     "AWS",
		AccountID:    "123",
		RecordType:   "a",
		RecordName:   "api.example.com.",
		Target:       "cloud:alb:1",
		HostedZoneID: "/hostedzone/Z1",
		OwningRepoID: "repo-1",
		Limit:        1,
	})
	if err != nil {
		t.Fatalf("ReadDNSRecords() error = %v", err)
	}
	if !page.Truncated || page.NextCursor == "" || len(page.Records) != 1 {
		t.Fatalf("unexpected paginated response: %+v", page)
	}
	decoded, err := DecodeCursor(page.NextCursor)
	if err != nil {
		t.Fatalf("DecodeCursor() error = %v", err)
	}
	if decoded.RecordUID != "dns:1" || decoded.NormalizedRecordName != "api.example.com" {
		t.Fatalf("unexpected decoded cursor: %+v", decoded)
	}
	if len(recorder.queries) != 1 {
		t.Fatalf("expected 1 SQL query, got %d", len(recorder.queries))
	}
	sqlText := recorder.queries[0]
	for _, want := range []string{
		"FROM ingestion_scopes s",
		"INNER JOIN scope_generations g",
		"s.active_generation_id = r.generation_id",
		"OFFSET 0",
		"ORDER BY r.normalized_record_name ASC, r.record_type ASC, r.hosted_zone_id ASC, r.record_uid ASC",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("query missing %q:\n%s", want, sqlText)
		}
	}
}

func TestStoreReplaceGenerationRecordsValidatesAndWrites(t *testing.T) {
	t.Parallel()

	exec := &stubExecQueryer{}
	store := NewStore(exec)

	err := store.ReplaceGenerationRecords(context.Background(), "aws:1:global:route53", "gen-1", []Record{
		{
			RecordUID:            "dns:1",
			Provider:             "aws",
			AccountID:            "1",
			Region:               "global",
			HostedZoneID:         "Z1",
			HostedZoneName:       "example.com.",
			RecordName:           "Api.Example.COM.",
			RecordType:           "a",
			Targets:              []string{"1.2.3.4"},
			ZoneCloudResourceUID: "cloud:zone:1",
		},
	})
	if err != nil {
		t.Fatalf("ReplaceGenerationRecords() error = %v", err)
	}
	if len(exec.execs) != 2 {
		t.Fatalf("expected 2 exec calls (retract stale + upsert batch), got %d", len(exec.execs))
	}

	if err := store.ReplaceGenerationRecords(context.Background(), "aws:1:global:route53", "gen-1", nil); err != nil {
		t.Fatalf("ReplaceGenerationRecords(empty) error = %v", err)
	}
	if !strings.Contains(exec.execs[2], "DELETE FROM dns_records_current") {
		t.Fatalf("empty generation write did not delete generation rows: %s", exec.execs[2])
	}
}

func TestStoreNormalizesUnfingerprintedTargetsPreservesFingerprintsAndChecksAzurePhase(t *testing.T) {
	t.Parallel()

	exec := &stubExecQueryer{}
	store := NewStore(exec)

	err := store.ReplaceGenerationRecords(context.Background(), "aws:1:global:route53", "gen-1", []Record{
		{
			RecordUID:            "dns:cname",
			Provider:             "aws",
			AccountID:            "1",
			Region:               "global",
			HostedZoneID:         "Z1",
			RecordName:           "App.Example.COM.",
			RecordType:           "cname",
			Targets:              []string{"DualStack.ALB.us-east-1.elb.amazonaws.com."},
			IsFingerprinted:      false,
			ZoneCloudResourceUID: "cloud:zone:1",
		},
		{
			RecordUID:            "dns:az-fp",
			Provider:             "azure",
			AccountID:            "1111-Mixed-Sub",
			Region:               "global",
			HostedZoneID:         "/subscriptions/1111-mixed-sub/zones/z",
			RecordName:           "Fp:Name",
			NormalizedRecordName: "Fp:Name",
			RecordType:           "CNAME",
			Targets:              []string{"Fp:HMAC:CaseSensitive"},
			IsFingerprinted:      true,
			ZoneCloudResourceUID: "azure:zone:1",
		},
	})
	if err != nil {
		t.Fatalf("ReplaceGenerationRecords() error = %v", err)
	}
	if len(exec.execArgs) < 2 {
		t.Fatalf("expected upsert args, got %d execs", len(exec.execArgs))
	}
	// execArgs[1] is upsertBatchSQL args: index 4 is accounts, index 12 is targetsJSON.
	upsertArgs := exec.execArgs[1]
	accounts := upsertArgs[4].(array.StringArray)
	targetsJSON := upsertArgs[12].(array.StringArray)
	// Sorted by UID: "dns:az-fp" < "dns:cname".
	if accounts[0] != "1111-mixed-sub" {
		t.Fatalf("azure AccountID = %q, want lowercased 1111-mixed-sub", accounts[0])
	}
	if targetsJSON[0] != `["Fp:HMAC:CaseSensitive"]` {
		t.Fatalf("fingerprinted targetsJSON = %q, want case preserved", targetsJSON[0])
	}
	if targetsJSON[1] != `["dualstack.alb.us-east-1.elb.amazonaws.com"]` {
		t.Fatalf("unfingerprinted CNAME targetsJSON = %q, want normalized [\"dualstack.alb.us-east-1.elb.amazonaws.com\"]", targetsJSON[1])
	}

	// Verify Azure account resource SQL uses case-insensitive subscription comparison and phase commit gate.
	azSQL, _ := buildLoadActiveAccountResourcesSQL("azure", "Sub-Mixed")
	if !strings.Contains(azSQL, "lower(COALESCE(fr.payload->>'subscription_id', '')) = lower($1)") {
		t.Fatalf("azure account resource SQL missing case-insensitive subscription filter:\n%s", azSQL)
	}
	for _, provider := range []string{"aws", "gcp", "azure", "cloudflare"} {
		if !IsValidProvider(provider) {
			t.Fatalf("IsValidProvider(%q) = false, want true", provider)
		}
		sqlText, _ := buildLoadActiveAccountResourcesSQL(provider, "acct-1")
		if !strings.Contains(sqlText, "graph_projection_phase_state") || !strings.Contains(sqlText, "canonical_nodes_committed") {
			t.Fatalf("%s LoadActiveAccountResources SQL missing phase commit gate:\n%s", provider, sqlText)
		}
		sibSQL, sibArgs := buildListAccountSiblingScopesSQL(provider, "Acct-1", "self-scope")
		if !strings.Contains(sibSQL, "canonical_nodes_committed") || len(sibArgs) < 2 {
			t.Fatalf("%s ListAccountSiblingScopes SQL unexpected: args=%v\n%s", provider, sibArgs, sibSQL)
		}
	}

	// Reader normalizes Azure AccountID filter casing whether provider is azure or wildcard.
	azureFilterSQL, azureFilterArgs, err := BuildReadDNSRecordsSQLForTest(Filter{
		AllScopes: true, Provider: "azure", AccountID: "Sub-Upper-Case", Limit: 10,
	}, nil)
	if err != nil || azureFilterArgs[0] != "azure" || azureFilterArgs[1] != "sub-upper-case" {
		t.Fatalf("azure AccountID filter = (%v, %v, %s)", azureFilterArgs, err, azureFilterSQL)
	}
	anyProvSQL, anyProvArgs, err := BuildReadDNSRecordsSQLForTest(Filter{
		AllScopes: true, AccountID: "Sub-Upper-Case", Limit: 10,
	}, nil)
	if err != nil || len(anyProvArgs) < 3 || anyProvArgs[0] != "Sub-Upper-Case" || anyProvArgs[1] != "sub-upper-case" {
		t.Fatalf("any-provider AccountID filter = (%v, %v, %s)", anyProvArgs, err, anyProvSQL)
	}

	singleScopeSQL, singleScopeArgs, err := BuildReadDNSRecordsSQLForTest(Filter{
		AllowedScopeIDs: []string{"aws:1:us-east-1:route53", "aws:1:us-east-1:route53"}, Limit: 10,
	}, nil)
	if err != nil || !strings.Contains(singleScopeSQL, "AND r.scope_id = $1") || strings.Contains(singleScopeSQL, "ANY($1") {
		t.Fatalf("single-scope filter should use scalar equality, got SQL:\n%s", singleScopeSQL)
	}
	if len(singleScopeArgs) != 2 || singleScopeArgs[0] != "aws:1:us-east-1:route53" {
		t.Fatalf("single-scope args = %v, want [aws:1:us-east-1:route53 11]", singleScopeArgs)
	}

	multiScopeSQL, _, err := BuildReadDNSRecordsSQLForTest(Filter{
		AllowedScopeIDs: []string{"aws:1:us-east-1:route53", "aws:2:us-east-1:route53"}, Limit: 10,
	}, nil)
	if err != nil || !strings.Contains(multiScopeSQL, "AND r.scope_id = ANY($1::text[])") {
		t.Fatalf("multi-scope filter should use ANY($1::text[]), got SQL:\n%s", multiScopeSQL)
	}

	gcpLoadSQL, gcpLoadArgs := buildLoadActiveAccountResourcesSQL("gcp", "123456789")
	if len(gcpLoadArgs) != 2 {
		t.Fatalf("gcp load args = %v, want 2 args (project, asset types)", gcpLoadArgs)
	}
	gcpTypes, ok := gcpLoadArgs[1].(array.StringArray)
	if !ok {
		t.Fatalf("gcp load arg[1] type = %T, want array.StringArray", gcpLoadArgs[1])
	}
	for _, wantType := range []string{
		"dns.googleapis.com/ManagedZone",
		"storage.googleapis.com/Bucket",
		"appengine.googleapis.com/Application",
		"compute.googleapis.com/GlobalAddress",
		"compute.googleapis.com/Address",
		"compute.googleapis.com/ForwardingRule",
		"compute.googleapis.com/GlobalForwardingRule",
		"run.googleapis.com/Service",
	} {
		found := false
		for _, gotType := range gcpTypes {
			if gotType == wantType {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("gcpDNSJoinAssetTypes missing %q: %v", wantType, gcpTypes)
		}
	}
	for _, wantClause := range []string{
		"COALESCE(fr.payload->>'asset_type', '') = ANY($2::text[])",
		"COALESCE(fr.payload->'attributes'->>'project_number', '') = $1",
		"COALESCE(fr.payload->'attributes'->>'project_id', '') = $1",
	} {
		if !strings.Contains(gcpLoadSQL, wantClause) {
			t.Fatalf("gcp load SQL missing %q:\n%s", wantClause, gcpLoadSQL)
		}
	}
	gcpSibSQL, gcpSibArgs := buildListAccountSiblingScopesSQL("gcp", "123456789", "self-scope")
	if len(gcpSibArgs) != 3 || !strings.Contains(gcpSibSQL, "COALESCE(fr.payload->>'asset_type', '') = ANY($3::text[])") {
		t.Fatalf("gcp sibling SQL unexpected: args=%v\n%s", gcpSibArgs, gcpSibSQL)
	}
}
