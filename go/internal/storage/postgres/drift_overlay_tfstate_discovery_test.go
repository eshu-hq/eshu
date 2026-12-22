// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type discoveryStubRows struct {
	rows    [][]any
	index   int
	scanErr error
	iterErr error
}

func (r *discoveryStubRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *discoveryStubRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.index-1]
	if len(dest) != len(row) {
		return errors.New("column count mismatch")
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			*target = row[i].(string)
		case *[]byte:
			*target = row[i].([]byte)
		case *bool:
			*target = row[i].(bool)
		case *time.Time:
			*target = row[i].(time.Time)
		default:
			return errors.New("unsupported scan target")
		}
	}
	return nil
}

func (r *discoveryStubRows) Err() error   { return r.iterErr }
func (r *discoveryStubRows) Close() error { return nil }

type discoveryStubResponse struct {
	rows [][]any
	err  error
}

type discoveryStubDB struct {
	responses []discoveryStubResponse
	queries   []string
	idx       int
}

func (d *discoveryStubDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	d.queries = append(d.queries, query)
	if d.idx >= len(d.responses) {
		return &discoveryStubRows{}, nil
	}
	resp := d.responses[d.idx]
	d.idx++
	if resp.err != nil {
		return nil, resp.err
	}
	return &discoveryStubRows{rows: resp.rows}, nil
}

func (*discoveryStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected write")
}

func (d *discoveryStubDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &discoveryStubTx{d: d}, nil
}

type discoveryStubTx struct{ d *discoveryStubDB }

func (t *discoveryStubTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.d.QueryContext(ctx, query, args...)
}

func (*discoveryStubTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected write")
}

func (*discoveryStubTx) Commit() error   { return nil }
func (*discoveryStubTx) Rollback() error { return nil }

func TestDeltaOverlayTerraformBackendFactsByFilterShape(t *testing.T) {
	t.Parallel()

	active := tfstate.ActiveTerraformBackendFactsByFilterQuery
	if got := countDeltaOverlayFactBranches(active); got != 1 {
		t.Fatalf("countDeltaOverlayFactBranches(active) = %d, want 1", got)
	}
	if placeholderUsed(active, 2) {
		t.Fatalf("active filtered query must leave $2 unbound")
	}
	if strings.Contains(active, "active_delta") {
		t.Fatalf("active filtered query must not reference active_delta")
	}
	base, err := deriveDeltaOverlayBaseQuery(active, 2)
	if err != nil {
		t.Fatalf("deriveDeltaOverlayBaseQuery() error = %v", err)
	}
	for _, want := range []string{
		"matching_backend_generations AS MATERIALIZED (",
		"JOIN fact_records AS backend_fact",
		"backend_fact.is_tombstone = FALSE",
		"active_delta",
		"fact.generation_id = ANY($2::text[])",
	} {
		if !strings.Contains(base, want) {
			t.Errorf("derived filtered base query missing %q", want)
		}
	}
}

func TestTerraformDriftOverlayDiscoveryUnitPaths(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)

	t.Run("nil store fails closed", func(t *testing.T) {
		t.Parallel()
		_, err := (TerraformDriftOverlay{}).TerraformStateCandidates(context.Background(), terraformstate.DiscoveryQuery{
			RepoIDs: []string{"repo-a"},
		})
		if err == nil {
			t.Fatal("TerraformStateCandidates() with nil store = nil, want error")
		}
	})

	t.Run("empty query returns nil with zero statements", func(t *testing.T) {
		t.Parallel()
		stub := &discoveryStubDB{}
		overlay := TerraformDriftOverlay{Store: NewFactStore(stub)}
		got, err := overlay.TerraformStateCandidates(context.Background(), terraformstate.DiscoveryQuery{})
		if err != nil {
			t.Fatalf("TerraformStateCandidates() error = %v", err)
		}
		if len(got) != 0 || len(stub.queries) != 0 {
			t.Fatalf("got=%d queries=%d, want 0 and 0", len(got), len(stub.queries))
		}
	})

	t.Run("repo + local + filter union deduplicates and records filtered metric", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments(): %v", err)
		}
		backendCtx := []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"b1","bucket_is_literal":true,"key":"k1","key_is_literal":true,"region":"us-east-1","region_is_literal":true}],"terraform_variables":[],"terraform_locals":[]}`)
		tgPayload := []byte(`[{"backend_kind":"s3","bucket":"b1","bucket_is_literal":true,"key":"tg1","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"resolved_from":"self"}]`)
		filterBackendCtx := []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"b1","bucket_is_literal":true,"key":"k2","key_is_literal":true,"region":"us-east-1","region_is_literal":true}],"terraform_variables":[],"terraform_locals":[]}`)
		filterTGPayload := []byte(`[{"backend_kind":"s3","bucket":"b1","bucket_is_literal":true,"key":"tg2","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"resolved_from":"self"}]`)

		stub := &discoveryStubDB{
			responses: []discoveryStubResponse{
				// 1. backend facts active
				{rows: [][]any{{"repo-a", backendCtx, "f1", "s1", "g1", "k:f1", false, "backend.tf", now}}},
				// 2. delta targets (empty -> zero base scans)
				{},
				// 3. terragrunt active
				{rows: [][]any{{"repo-a", "/repo", tgPayload, "f2", "s1", "g1", "k:f2", false, "terragrunt.hcl", now}}},
				// 4. local candidates active (approved, duplicate approved, unapproved, unsafe path)
				{rows: [][]any{
					{"repo-a", "env/prod/terraform.tfstate", "/repo", "f3", "s1", "g1", "k:f3", false, now},
					{"repo-a", "env/prod/terraform.tfstate", "/repo", "f3-dup", "s1", "g1", "k:f3-dup", false, now},
					{"repo-a", "env/unapproved/terraform.tfstate", "/repo", "f4", "s1", "g1", "k:f4", false, now},
					{"repo-a", "../escape/terraform.tfstate", "/repo", "f5", "s1", "g1", "k:f5", false, now},
				}},
				// 5. filtered backends active (includes already-seen k1 + new k2)
				{rows: [][]any{
					{"repo-a", backendCtx, "f1", "s1", "g1", "k:f1", false, "backend.tf", now},
					{"repo-b", filterBackendCtx, "f6", "s2", "g2", "k:f6", false, "backend.tf", now},
				}},
				// 6. filtered terragrunt active (new tg2)
				{rows: [][]any{{"repo-b", "/repo-b", filterTGPayload, "f7", "s2", "g2", "k:f7", false, "terragrunt.hcl", now}}},
			},
		}
		overlay := TerraformDriftOverlay{Store: NewFactStore(stub).WithInstruments(inst)}
		got, err := overlay.TerraformStateCandidates(context.Background(), terraformstate.DiscoveryQuery{
			RepoIDs:                     []string{"repo-a"},
			IncludeLocalStateCandidates: true,
			ApprovedLocalCandidates: []terraformstate.LocalStateCandidateRef{
				{RepoID: "repo-a", RelativePath: "env/prod/terraform.tfstate", TargetScopeID: "aws-prod"},
			},
			BackendFilters: []terraformstate.DiscoveryBackendFilter{
				{TargetScopeID: "aws-prod", BackendKind: terraformstate.BackendS3, Bucket: "b1", Region: "us-east-1"},
			},
		})
		if err != nil {
			t.Fatalf("TerraformStateCandidates() error = %v", err)
		}
		if len(got) != 5 {
			t.Fatalf("len(candidates) = %d (%+v), want 5", len(got), got)
		}
		if len(stub.queries) != 6 {
			t.Fatalf("query count = %d, want 6 (5 active + 1 shared targets)", len(stub.queries))
		}
		if count := filteredReadHistogramCount(t, reader, "success"); count != 1 {
			t.Fatalf("filtered read success count = %d, want 1", count)
		}
	})

	t.Run("local candidates disabled skips local query", func(t *testing.T) {
		t.Parallel()
		stub := &discoveryStubDB{responses: []discoveryStubResponse{{}, {}, {}}}
		overlay := TerraformDriftOverlay{Store: NewFactStore(stub)}
		_, err := overlay.TerraformStateCandidates(context.Background(), terraformstate.DiscoveryQuery{
			RepoIDs:                     []string{"repo-a"},
			IncludeLocalStateCandidates: false,
			ApprovedLocalCandidates: []terraformstate.LocalStateCandidateRef{
				{RepoID: "repo-a", RelativePath: "env/prod/terraform.tfstate", TargetScopeID: "aws-prod"},
			},
		})
		if err != nil {
			t.Fatalf("TerraformStateCandidates() error = %v", err)
		}
		if len(stub.queries) != 3 {
			t.Fatalf("query count = %d, want 3 (backend + targets + terragrunt, no local)", len(stub.queries))
		}
	})

	t.Run("error propagation across legs and filtered error metric", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("db boom")
		badJSON := []byte(`not-json`)

		cases := []struct {
			name        string
			query       terraformstate.DiscoveryQuery
			responses   []discoveryStubResponse
			wantErrSub  string
			wantMetric  string
			wantErrIs   error
			wantJSONErr bool
		}{
			{
				name:       "backend facts query error",
				query:      terraformstate.DiscoveryQuery{RepoIDs: []string{"repo-a"}},
				responses:  []discoveryStubResponse{{err: boom}},
				wantErrSub: "db boom",
				wantErrIs:  boom,
			},
			{
				name:  "backend facts decode error",
				query: terraformstate.DiscoveryQuery{RepoIDs: []string{"repo-a"}},
				responses: []discoveryStubResponse{
					{rows: [][]any{{"repo-a", badJSON, "f1", "s1", "g1", "k:f1", false, "backend.tf", now}}},
					{},
				},
				wantErrSub:  "invalid character",
				wantJSONErr: true,
			},
			{
				name:  "terragrunt query error",
				query: terraformstate.DiscoveryQuery{RepoIDs: []string{"repo-a"}},
				responses: []discoveryStubResponse{
					{},
					{},
					{err: boom},
				},
				wantErrSub: "db boom",
				wantErrIs:  boom,
			},
			{
				name:  "terragrunt decode error",
				query: terraformstate.DiscoveryQuery{RepoIDs: []string{"repo-a"}},
				responses: []discoveryStubResponse{
					{},
					{},
					{rows: [][]any{{"repo-a", "/repo", badJSON, "f2", "s1", "g1", "k:f2", false, "terragrunt.hcl", now}}},
				},
				wantErrSub:  "terragrunt_remote_states",
				wantJSONErr: true,
			},
			{
				name: "local candidate query error",
				query: terraformstate.DiscoveryQuery{
					RepoIDs:                     []string{"repo-a"},
					IncludeLocalStateCandidates: true,
					ApprovedLocalCandidates:     []terraformstate.LocalStateCandidateRef{{RepoID: "repo-a", RelativePath: "a.tfstate", TargetScopeID: "aws"}},
				},
				responses:  []discoveryStubResponse{{}, {}, {}, {err: boom}},
				wantErrSub: "db boom",
				wantErrIs:  boom,
			},
			{
				name: "filtered backend query error records error metric",
				query: terraformstate.DiscoveryQuery{
					BackendFilters: []terraformstate.DiscoveryBackendFilter{{BackendKind: terraformstate.BackendS3, Bucket: "b1"}},
				},
				responses:  []discoveryStubResponse{{err: boom}},
				wantErrSub: "list filtered terraform state backend facts",
				wantMetric: "error",
				wantErrIs:  boom,
			},
			{
				name: "filtered backend decode error records error metric",
				query: terraformstate.DiscoveryQuery{
					BackendFilters: []terraformstate.DiscoveryBackendFilter{{BackendKind: terraformstate.BackendS3, Bucket: "b1"}},
				},
				responses: []discoveryStubResponse{
					{rows: [][]any{{"repo-a", badJSON, "f1", "s1", "g1", "k:f1", false, "backend.tf", now}}},
					{},
				},
				wantErrSub:  "list filtered terraform state backend facts",
				wantMetric:  "error",
				wantJSONErr: true,
			},
			{
				name: "filtered terragrunt query error records error metric",
				query: terraformstate.DiscoveryQuery{
					BackendFilters: []terraformstate.DiscoveryBackendFilter{{BackendKind: terraformstate.BackendS3, Bucket: "b1"}},
				},
				responses:  []discoveryStubResponse{{}, {}, {err: boom}},
				wantErrSub: "list filtered terragrunt remote_state facts",
				wantMetric: "error",
				wantErrIs:  boom,
			},
			{
				name: "filtered terragrunt decode error records error metric",
				query: terraformstate.DiscoveryQuery{
					BackendFilters: []terraformstate.DiscoveryBackendFilter{{BackendKind: terraformstate.BackendS3, Bucket: "b1"}},
				},
				responses: []discoveryStubResponse{
					{},
					{},
					{rows: [][]any{{"repo-a", "/repo", badJSON, "f2", "s1", "g1", "k:f2", false, "terragrunt.hcl", now}}},
				},
				wantErrSub:  "list filtered terragrunt remote_state facts",
				wantMetric:  "error",
				wantJSONErr: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				reader := sdkmetric.NewManualReader()
				inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
				if err != nil {
					t.Fatalf("NewInstruments(): %v", err)
				}
				overlay := TerraformDriftOverlay{Store: NewFactStore(&discoveryStubDB{responses: tc.responses}).WithInstruments(inst)}
				_, err = overlay.TerraformStateCandidates(context.Background(), tc.query)
				if err == nil || !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("TerraformStateCandidates() error = %v, want substring %q", err, tc.wantErrSub)
				}
				if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("TerraformStateCandidates() error %v does not wrap %v", err, tc.wantErrIs)
				}
				if tc.wantJSONErr {
					var synErr *json.SyntaxError
					if !errors.As(err, &synErr) {
						t.Fatalf("TerraformStateCandidates() error %v does not wrap *json.SyntaxError", err)
					}
				}
				if tc.wantMetric != "" {
					if count := filteredReadHistogramCount(t, reader, tc.wantMetric); count != 1 {
						t.Fatalf("filtered read %q count = %d, want 1", tc.wantMetric, count)
					}
				}
			})
		}
	})
}

func TestScanDriftDiscoveryRowErrors(t *testing.T) {
	t.Parallel()

	scanBoom := errors.New("scan boom")
	bad := &discoveryStubRows{rows: [][]any{{"x"}}, index: 1, scanErr: scanBoom}
	if _, err := scanDriftCanonicalRow(bad); !errors.Is(err, scanBoom) {
		t.Fatalf("scanDriftCanonicalRow() err = %v, want %v", err, scanBoom)
	}
	if _, err := scanDriftPayloadRow(bad); !errors.Is(err, scanBoom) {
		t.Fatalf("scanDriftPayloadRow() err = %v, want %v", err, scanBoom)
	}
	if _, err := scanDriftTerragruntRow(bad); !errors.Is(err, scanBoom) {
		t.Fatalf("scanDriftTerragruntRow() err = %v, want %v", err, scanBoom)
	}
	if _, err := scanDriftLocalCandidateRow(bad); !errors.Is(err, scanBoom) {
		t.Fatalf("scanDriftLocalCandidateRow() err = %v, want %v", err, scanBoom)
	}
	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	goodPayload := &discoveryStubRows{
		rows:  [][]any{{"f1", "s1", "g1", "k:f1", false, "main.tf", []byte(`[]`), now}},
		index: 1,
	}
	got, err := scanDriftPayloadRow(goodPayload)
	if err != nil || got.factID != "f1" {
		t.Fatalf("scanDriftPayloadRow(good) = (%+v, %v), want factID=f1", got, err)
	}
}

func TestDeriveDiscoveryOverlayBaseQueries(t *testing.T) {
	t.Parallel()

	queries, err := deriveDiscoveryOverlayBaseQueries()
	if err != nil {
		t.Fatalf("deriveDiscoveryOverlayBaseQueries() error = %v", err)
	}
	for name, sqlText := range map[string]string{
		"backendFacts":    queries.backendFacts,
		"terragrunt":      queries.terragrunt,
		"localCandidates": queries.localCandidates,
		"filteredBackend": queries.filteredBackend,
		"filteredTG":      queries.filteredTG,
	} {
		if !strings.Contains(sqlText, "active_delta") {
			t.Errorf("%s derived base query missing active_delta: %q", name, sqlText)
		}
	}
}

func filteredReadHistogramCount(t *testing.T, reader *sdkmetric.ManualReader, outcome string) uint64 {
	t.Helper()
	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &metrics); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var got uint64
	for _, scope := range metrics.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "eshu_dp_terraform_backend_canonical_read_duration_seconds" {
				continue
			}
			hist, ok := metric.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			for _, point := range hist.DataPoints {
				attrs := map[string]string{}
				for _, attr := range point.Attributes.ToSlice() {
					attrs[string(attr.Key)] = attr.Value.String()
				}
				if attrs["read"] == "filtered" && attrs["outcome"] == outcome {
					got += point.Count
				}
			}
		}
	}
	return got
}
