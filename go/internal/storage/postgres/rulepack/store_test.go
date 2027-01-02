// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

type fakeRows struct {
	rows    [][]any
	idx     int
	err     error
	scanErr error
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan dest count %d != row count %d", len(dest), len(row))
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *[]byte:
			switch v := row[i].(type) {
			case []byte:
				*d = v
			case string:
				*d = []byte(v)
			case nil:
				*d = nil
			default:
				return fmt.Errorf("unsupported byte source %T", row[i])
			}
		case *sql.NullTime:
			if row[i] == nil {
				*d = sql.NullTime{}
			} else {
				*d = sql.NullTime{Time: row[i].(time.Time), Valid: true}
			}
		default:
			return fmt.Errorf("unsupported scan dest %T", dest[i])
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.err }
func (r *fakeRows) Close() error { return nil }

type fakeDB struct {
	queryFn func(ctx context.Context, query string, args ...any) (db.Rows, error)
	execFn  func(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (f *fakeDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if f.queryFn == nil {
		return &fakeRows{}, nil
	}
	return f.queryFn(ctx, query, args...)
}

func (f *fakeDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if f.execFn == nil {
		return fakeResult{}, nil
	}
	return f.execFn(ctx, query, args...)
}

func validTestRecord(src string) Record {
	return Record{
		Name:             "ec2_kms",
		Domain:           "ec2_block_device_kms_posture_materialization",
		Source:           src,
		Version:          "1.2.0",
		PackDigest:       "sha256:1234",
		EvidenceSource:   "reducer/ec2-block-device-kms-posture",
		WorkerLane:       "reducer-cloud-infra",
		ProvenancePrefix: "ec2_block_device_kms_",
	}
}

func TestStoreListAndGetRoundTripJSONB(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 10, 0, 0, 0, time.UTC)
	retired := now.Add(time.Hour)
	grantedJSON := `{"edges":[{"edge_type":"LOGS_TO","source_label":"CloudResource","target_label":"CloudResource"}],"node_properties":[{"label":"CloudResource","identity_key":"uid","properties":["p2","p1"]}],"nodes":[{"label":"ExternalPrincipal","identity_keys":["uid"]}],"retract_nodes":true,"adopt_legacy_owner":true}`
	metaJSON := `{"description":"Links S3 logging buckets","readiness_phase":"canonical_nodes_committed","inputs":[{"name":"posture","fact_kind":"s3_bucket_posture","scope":"scope"}],"rules":[{"name":"emit_logs","kind":"derive"}]}`

	fake := &fakeDB{
		queryFn: func(_ context.Context, query string, args ...any) (db.Rows, error) {
			if strings.Contains(query, "ORDER BY name ASC") {
				return &fakeRows{
					rows: [][]any{
						{
							"s3_logs_to", "s3_logs_to_materialization", SourceEmbedded, "1.0.0", "sha256:abc",
							"reducer/s3-logs-to", "reducer-cloud-infra", "s3_logs_",
							grantedJSON, metaJSON, StatusActive, now, now, nil,
						},
						{
							"z_external", "z_external_domain", SourceExternal, "0.1.0", "sha256:def",
							"reducer/rule-pack/z_external", "reducer-correlation", "",
							`{}`, `{}`, StatusRetired, now, retired, retired,
						},
					},
				}, nil
			}
			if strings.Contains(query, "WHERE name = $1") && len(args) == 1 && args[0] == "s3_logs_to" {
				return &fakeRows{
					rows: [][]any{
						{
							"s3_logs_to", "s3_logs_to_materialization", SourceEmbedded, "1.0.0", "sha256:abc",
							"reducer/s3-logs-to", "reducer-cloud-infra", "s3_logs_",
							grantedJSON, metaJSON, StatusActive, now, now, nil,
						},
					},
				}, nil
			}
			return &fakeRows{}, nil
		},
	}

	store := NewStore(fake)
	records, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("List() len = %d, want 2", len(records))
	}
	if records[0].Name != "s3_logs_to" || records[0].Status != StatusActive || records[0].RetiredAt != nil {
		t.Fatalf("records[0] = %+v, unexpected active record", records[0])
	}
	if len(records[0].GrantedOutputs.NodeProperties) != 1 ||
		strings.Join(records[0].GrantedOutputs.NodeProperties[0].Properties, ",") != "p1,p2" {
		t.Fatalf("GrantedOutputs not normalized: %+v", records[0].GrantedOutputs)
	}
	if len(records[0].GrantedOutputs.Nodes) != 1 ||
		!slices.Equal(records[0].GrantedOutputs.Nodes[0].IdentityKeys, []string{"uid"}) {
		t.Fatalf("GrantedOutputs.Nodes = %+v", records[0].GrantedOutputs.Nodes)
	}
	if records[0].PackMetadata.Description != "Links S3 logging buckets" ||
		records[0].PackMetadata.ReadinessPhase != "canonical_nodes_committed" ||
		len(records[0].PackMetadata.Inputs) != 1 ||
		len(records[0].PackMetadata.Rules) != 1 {
		t.Fatalf("PackMetadata = %+v", records[0].PackMetadata)
	}
	if records[1].RetiredAt == nil || !records[1].RetiredAt.Equal(retired) {
		t.Fatalf("records[1].RetiredAt = %v, want %v", records[1].RetiredAt, retired)
	}

	got, found, err := store.Get(context.Background(), "s3_logs_to")
	if err != nil || !found {
		t.Fatalf("Get(s3_logs_to) found=%v err=%v", found, err)
	}
	if got.PackDigest != "sha256:abc" {
		t.Fatalf("Get().PackDigest = %q, want sha256:abc", got.PackDigest)
	}

	_, found, err = store.Get(context.Background(), "missing")
	if err != nil || found {
		t.Fatalf("Get(missing) found=%v err=%v, want false, nil", found, err)
	}
}

func TestStoreUpsertActivePersistsCanonicalJSONAndClearsRetiredAt(t *testing.T) {
	t.Parallel()

	var (
		capturedQuery string
		capturedArgs  []any
	)
	fake := &fakeDB{
		execFn: func(_ context.Context, query string, args ...any) (sql.Result, error) {
			capturedQuery = query
			capturedArgs = args
			return fakeResult{}, nil
		},
	}

	now := time.Date(2026, time.April, 15, 12, 30, 0, 0, time.UTC)
	store := NewStore(fake)
	rec := validTestRecord(SourceEmbedded)
	rec.GrantedOutputs = GrantedOutputs{
		NodeProperties: []GrantedNodeProperty{
			{Label: "CloudResource", IdentityKey: "uid", Properties: []string{"z_prop", "a_prop"}},
		},
		RetractNodes:     true,
		AdoptLegacyOwner: true,
	}
	rec.PackMetadata = PackMetadata{
		Description:    "EC2 KMS posture",
		ReadinessPhase: "canonical_nodes_committed",
		Inputs:         []PackInputMetadata{{Name: "ec2", FactKind: "aws_resource"}},
		Rules:          []PackRuleMetadata{{Name: "r1", Kind: "admit"}},
	}
	rec.UpdatedAt = now
	if err := store.UpsertActive(context.Background(), rec); err != nil {
		t.Fatalf("UpsertActive(embedded) error = %v", err)
	}
	if !strings.Contains(capturedQuery, "ON CONFLICT (name) DO UPDATE") ||
		!strings.Contains(capturedQuery, "status            = 'active'") ||
		!strings.Contains(capturedQuery, "retired_at        = NULL") {
		t.Fatalf("UpsertActive SQL missing expected upsert clauses:\n%s", capturedQuery)
	}
	if len(capturedArgs) != 12 {
		t.Fatalf("UpsertActive arg count = %d, want 12", len(capturedArgs))
	}

	var granted GrantedOutputs
	if err := json.Unmarshal([]byte(capturedArgs[8].(string)), &granted); err != nil {
		t.Fatalf("unmarshal granted_outputs arg: %v", err)
	}
	if granted.Edges == nil || granted.Nodes == nil || len(granted.NodeProperties) != 1 {
		t.Fatalf("granted_outputs not normalized: %+v", granted)
	}
	if strings.Join(granted.NodeProperties[0].Properties, ",") != "a_prop,z_prop" {
		t.Fatalf("granted_outputs properties not sorted: %v", granted.NodeProperties[0].Properties)
	}

	var meta PackMetadata
	if err := json.Unmarshal([]byte(capturedArgs[9].(string)), &meta); err != nil {
		t.Fatalf("unmarshal pack_metadata arg: %v", err)
	}
	if meta.Description != "EC2 KMS posture" || meta.ReadinessPhase != "canonical_nodes_committed" {
		t.Fatalf("pack_metadata = %+v", meta)
	}

	// External source must also pass validation.
	if err := store.UpsertActive(context.Background(), validTestRecord(SourceExternal)); err != nil {
		t.Fatalf("UpsertActive(external) error = %v", err)
	}
}

func TestStoreMarkRetiredAndListActiveScopes(t *testing.T) {
	t.Parallel()

	var (
		execQuery string
		execArgs  []any
	)
	fake := &fakeDB{
		execFn: func(_ context.Context, query string, args ...any) (sql.Result, error) {
			execQuery = query
			execArgs = args
			return fakeResult{}, nil
		},
		queryFn: func(_ context.Context, query string, _ ...any) (db.Rows, error) {
			if !strings.Contains(query, "FROM ingestion_scopes") ||
				!strings.Contains(query, "active_generation_id IS NOT NULL") ||
				!strings.Contains(query, "ORDER BY scope_id ASC") {
				t.Fatalf("unexpected ListActiveScopes SQL:\n%s", query)
			}
			return &fakeRows{
				rows: [][]any{
					{"scope-a", "gen-1"},
					{"   ", "gen-empty-scope"},
					{"scope-empty-gen", "   "},
					{"scope-b", "gen-2"},
				},
			}, nil
		},
	}

	store := NewStore(fake)
	retiredAt := time.Date(2026, time.April, 16, 0, 0, 0, 0, time.UTC)
	if err := store.MarkRetired(context.Background(), "old_pack", retiredAt); err != nil {
		t.Fatalf("MarkRetired() error = %v", err)
	}
	if !strings.Contains(execQuery, "status     = 'retired'") || len(execArgs) != 2 || execArgs[0] != "old_pack" {
		t.Fatalf("MarkRetired query/args = %q / %v", execQuery, execArgs)
	}

	scopes, err := store.ListActiveScopes(context.Background())
	if err != nil {
		t.Fatalf("ListActiveScopes() error = %v", err)
	}
	if len(scopes) != 2 || scopes[0] != (ActiveScope{ScopeID: "scope-a", ActiveGenerationID: "gen-1"}) ||
		scopes[1] != (ActiveScope{ScopeID: "scope-b", ActiveGenerationID: "gen-2"}) {
		t.Fatalf("ListActiveScopes() = %+v", scopes)
	}
}

func TestStoreListActiveScopesForFactKinds(t *testing.T) {
	t.Parallel()

	var (
		queryCalled   bool
		capturedQuery string
		capturedArgs  []any
	)
	fake := &fakeDB{
		queryFn: func(_ context.Context, query string, args ...any) (db.Rows, error) {
			queryCalled = true
			capturedQuery = query
			capturedArgs = args
			return &fakeRows{
				rows: [][]any{
					{"scope-aws-1", "gen-1"},
					{"", "gen-blank-scope"},
					{"scope-blank-gen", ""},
					{"scope-aws-2", "gen-2"},
				},
			}, nil
		},
	}

	store := NewStore(fake)

	// Empty / whitespace-only factKinds short-circuit without querying Postgres.
	for _, empty := range [][]string{nil, {}, {"", "   "}} {
		got, err := store.ListActiveScopesForFactKinds(context.Background(), empty)
		if err != nil || got != nil {
			t.Fatalf("ListActiveScopesForFactKinds(%v) = (%v, %v), want (nil, nil)", empty, got, err)
		}
		if queryCalled {
			t.Fatalf("ListActiveScopesForFactKinds(%v) unexpectedly queried database", empty)
		}
	}

	scopes, err := store.ListActiveScopesForFactKinds(context.Background(), []string{
		"  s3_bucket_posture ", "", "aws_resource", "aws_resource",
	})
	if err != nil {
		t.Fatalf("ListActiveScopesForFactKinds() error = %v", err)
	}
	if !queryCalled {
		t.Fatal("ListActiveScopesForFactKinds() did not query database")
	}
	for _, wantClause := range []string{
		"SELECT s.scope_id, s.active_generation_id",
		"FROM ingestion_scopes AS s",
		"AND EXISTS (",
		"FROM public.fact_records AS f",
		"f.domain_family IN ('cloud_infra')",
		"f.is_tombstone = FALSE",
		"f.fact_kind = ANY($1::text[])",
		"ORDER BY s.scope_id ASC",
	} {
		if !strings.Contains(capturedQuery, wantClause) {
			t.Fatalf("ListActiveScopesForFactKinds SQL missing %q:\n%s", wantClause, capturedQuery)
		}
	}
	if len(capturedArgs) != 1 {
		t.Fatalf("args len = %d, want 1", len(capturedArgs))
	}
	gotKinds, ok := capturedArgs[0].(array.StringArray)
	if !ok || !slices.Equal([]string(gotKinds), []string{"aws_resource", "s3_bucket_posture"}) {
		t.Fatalf("factKinds arg = %#v, want array.StringArray{aws_resource, s3_bucket_posture}", capturedArgs[0])
	}
	wantScopes := []ActiveScope{
		{ScopeID: "scope-aws-1", ActiveGenerationID: "gen-1"},
		{ScopeID: "scope-aws-2", ActiveGenerationID: "gen-2"},
	}
	if !slices.Equal(scopes, wantScopes) {
		t.Fatalf("ListActiveScopesForFactKinds() = %+v, want %+v", scopes, wantScopes)
	}
}

func TestStoreValidationAndWrappedErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sentinel := errors.New("db down")
	iterErr := errors.New("row iteration failed")
	scanErr := errors.New("row scan failed")

	// Nil receiver AND non-nil store with nil database for every method.
	var nilStore *Store
	nilDBStore := NewStore(nil)
	for name, st := range map[string]*Store{"nilStore": nilStore, "nilDB": nilDBStore} {
		if _, err := st.List(ctx); err == nil {
			t.Fatalf("%s.List() = nil, want error", name)
		}
		if _, found, err := st.Get(ctx, "p"); err == nil || found {
			t.Fatalf("%s.Get() = (found=%v, err=%v), want (false, error)", name, found, err)
		}
		if err := st.UpsertActive(ctx, validTestRecord(SourceEmbedded)); err == nil {
			t.Fatalf("%s.UpsertActive() = nil, want error", name)
		}
		if err := st.MarkRetired(ctx, "p", time.Now()); err == nil {
			t.Fatalf("%s.MarkRetired() = nil, want error", name)
		}
		if _, err := st.ListActiveScopes(ctx); err == nil {
			t.Fatalf("%s.ListActiveScopes() = nil, want error", name)
		}
		if _, err := st.ListActiveScopesForFactKinds(ctx, []string{"aws_resource"}); err == nil {
			t.Fatalf("%s.ListActiveScopesForFactKinds() = nil, want error", name)
		}
	}

	errDB := &fakeDB{
		queryFn: func(context.Context, string, ...any) (db.Rows, error) { return nil, sentinel },
		execFn:  func(context.Context, string, ...any) (sql.Result, error) { return nil, sentinel },
	}
	store := NewStore(errDB)
	if _, err := store.List(ctx); !errors.Is(err, sentinel) {
		t.Fatalf("List() error = %v, want wrapped %v", err, sentinel)
	}
	if _, found, err := store.Get(ctx, "   "); err == nil || found {
		t.Fatalf("Get(empty) = (found=%v, err=%v), want (false, error)", found, err)
	}
	if _, found, err := store.Get(ctx, "p"); found || !errors.Is(err, sentinel) {
		t.Fatalf("Get(query err) = (found=%v, err=%v), want (false, wrapped %v)", found, err, sentinel)
	}
	if err := store.UpsertActive(ctx, validTestRecord(SourceEmbedded)); !errors.Is(err, sentinel) {
		t.Fatalf("UpsertActive(exec err) error = %v, want wrapped %v", err, sentinel)
	}
	if err := store.MarkRetired(ctx, "   ", time.Now()); err == nil {
		t.Fatal("MarkRetired(empty) = nil, want error")
	}
	if err := store.MarkRetired(ctx, "p", time.Now()); !errors.Is(err, sentinel) {
		t.Fatalf("MarkRetired(exec err) error = %v, want wrapped %v", err, sentinel)
	}
	if _, err := store.ListActiveScopes(ctx); !errors.Is(err, sentinel) {
		t.Fatalf("ListActiveScopes(query err) error = %v, want wrapped %v", err, sentinel)
	}
	if _, err := store.ListActiveScopesForFactKinds(ctx, []string{"aws_resource"}); !errors.Is(err, sentinel) {
		t.Fatalf("ListActiveScopesForFactKinds(query err) error = %v, want wrapped %v", err, sentinel)
	}

	// Row iteration errors (rows.Err()) wrapped across List, Get, ListActiveScopes, ListActiveScopesForFactKinds.
	iterStore := NewStore(&fakeDB{
		queryFn: func(context.Context, string, ...any) (db.Rows, error) {
			return &fakeRows{err: iterErr}, nil
		},
	})
	if _, err := iterStore.List(ctx); !errors.Is(err, iterErr) {
		t.Fatalf("List(rows.Err) error = %v, want wrapped %v", err, iterErr)
	}
	if _, found, err := iterStore.Get(ctx, "p"); found || !errors.Is(err, iterErr) {
		t.Fatalf("Get(rows.Err) = (found=%v, err=%v), want (false, wrapped %v)", found, err, iterErr)
	}
	if _, err := iterStore.ListActiveScopes(ctx); !errors.Is(err, iterErr) {
		t.Fatalf("ListActiveScopes(rows.Err) error = %v, want wrapped %v", err, iterErr)
	}
	if _, err := iterStore.ListActiveScopesForFactKinds(ctx, []string{"aws_resource"}); !errors.Is(err, iterErr) {
		t.Fatalf("ListActiveScopesForFactKinds(rows.Err) error = %v, want wrapped %v", err, iterErr)
	}

	// Row scan errors wrapped across List, Get, ListActiveScopes, ListActiveScopesForFactKinds.
	scanStore := NewStore(&fakeDB{
		queryFn: func(context.Context, string, ...any) (db.Rows, error) {
			return &fakeRows{
				rows:    [][]any{{"row"}},
				scanErr: scanErr,
			}, nil
		},
	})
	if _, err := scanStore.List(ctx); !errors.Is(err, scanErr) {
		t.Fatalf("List(scanErr) error = %v, want wrapped %v", err, scanErr)
	}
	if _, found, err := scanStore.Get(ctx, "p"); found || !errors.Is(err, scanErr) {
		t.Fatalf("Get(scanErr) = (found=%v, err=%v), want (false, wrapped %v)", found, err, scanErr)
	}
	if _, err := scanStore.ListActiveScopes(ctx); !errors.Is(err, scanErr) {
		t.Fatalf("ListActiveScopes(scanErr) error = %v, want wrapped %v", err, scanErr)
	}
	if _, err := scanStore.ListActiveScopesForFactKinds(ctx, []string{"aws_resource"}); !errors.Is(err, scanErr) {
		t.Fatalf("ListActiveScopesForFactKinds(scanErr) error = %v, want wrapped %v", err, scanErr)
	}

	// Invalid JSON in granted_outputs and pack_metadata wraps *json.SyntaxError.
	now := time.Date(2026, time.April, 15, 10, 0, 0, 0, time.UTC)
	badGrantedStore := NewStore(&fakeDB{
		queryFn: func(context.Context, string, ...any) (db.Rows, error) {
			return &fakeRows{
				rows: [][]any{{
					"p", "d", SourceEmbedded, "1.0.0", "sha256:1",
					"ev", "lane", "pref", "{bad-json", `{}`, StatusActive, now, now, nil,
				}},
			}, nil
		},
	})
	var syntaxErr *json.SyntaxError
	if _, err := badGrantedStore.List(ctx); !errors.As(err, &syntaxErr) {
		t.Fatalf("List(bad granted_outputs) error = %v, want wrapped *json.SyntaxError", err)
	}

	badMetaStore := NewStore(&fakeDB{
		queryFn: func(context.Context, string, ...any) (db.Rows, error) {
			return &fakeRows{
				rows: [][]any{{
					"p", "d", SourceEmbedded, "1.0.0", "sha256:1",
					"ev", "lane", "pref", `{}`, "{bad-meta", StatusActive, now, now, nil,
				}},
			}, nil
		},
	})
	syntaxErr = nil
	if _, err := badMetaStore.List(ctx); !errors.As(err, &syntaxErr) {
		t.Fatalf("List(bad pack_metadata) error = %v, want wrapped *json.SyntaxError", err)
	}

	// JSON marshal error wrapping helper.
	var unsupportedErr *json.UnsupportedTypeError
	if _, err := marshalRegistryJSON(func() {}, "granted_outputs", "p"); !errors.As(err, &unsupportedErr) {
		t.Fatalf("marshalRegistryJSON(func) error = %v, want wrapped *json.UnsupportedTypeError", err)
	}

	// validateActiveRecord rejects every invalid field independently against a
	// healthy DB so validation failures cannot be masked by ExecContext errors.
	healthyStore := NewStore(&fakeDB{})
	invalidCases := []struct {
		name   string
		mutate func(*Record)
	}{
		{"empty name", func(r *Record) { r.Name = " " }},
		{"empty domain", func(r *Record) { r.Domain = "" }},
		{"invalid source", func(r *Record) { r.Source = "unknown" }},
		{"empty version", func(r *Record) { r.Version = "" }},
		{"empty digest", func(r *Record) { r.PackDigest = "" }},
		{"empty evidence source", func(r *Record) { r.EvidenceSource = "" }},
		{"empty worker lane", func(r *Record) { r.WorkerLane = "" }},
	}
	for _, tc := range invalidCases {
		rec := validTestRecord(SourceEmbedded)
		tc.mutate(&rec)
		if err := healthyStore.UpsertActive(ctx, rec); err == nil {
			t.Fatalf("UpsertActive(%s) = nil, want validation error", tc.name)
		}
	}
}

func TestGrantedOutputsNormalizedHandlesNilAndNonNilIdentityKeys(t *testing.T) {
	t.Parallel()

	g := GrantedOutputs{
		NodeProperties: []GrantedNodeProperty{
			{Label: "CloudResource", IdentityKey: "uid", Properties: nil},
		},
		Nodes: []GrantedNode{
			{Label: "NilKeysNode", IdentityKeys: nil},
			{Label: "PopulatedKeysNode", IdentityKeys: []string{"uid", "arn"}},
		},
	}.Normalized()

	if g.NodeProperties[0].Properties == nil || len(g.NodeProperties[0].Properties) != 0 {
		t.Fatalf("normalized nil Properties = %#v, want non-nil empty slice", g.NodeProperties[0].Properties)
	}
	if g.Nodes[0].Label != "NilKeysNode" || g.Nodes[0].IdentityKeys == nil || len(g.Nodes[0].IdentityKeys) != 0 {
		t.Fatalf("normalized nil IdentityKeys = %#v, want non-nil empty slice", g.Nodes[0].IdentityKeys)
	}
	if g.Nodes[1].Label != "PopulatedKeysNode" || !slices.Equal(g.Nodes[1].IdentityKeys, []string{"uid", "arn"}) {
		t.Fatalf("normalized populated IdentityKeys = %#v, want [uid arn]", g.Nodes[1].IdentityKeys)
	}

	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatalf("json.Marshal(Normalized) error = %v", err)
	}
	if !strings.Contains(string(raw), `"identity_keys":[]`) || !strings.Contains(string(raw), `"properties":[]`) {
		t.Fatalf("expected non-null empty arrays in JSON, got %s", string(raw))
	}
}

func TestGrantedOutputsAndPackMetadataEquality(t *testing.T) {
	t.Parallel()

	base := GrantedOutputs{
		Edges: []GrantedEdge{
			{EdgeType: "B", SourceLabel: "S", TargetLabel: "T"},
			{EdgeType: "A", SourceLabel: "S", TargetLabel: "T"},
		},
		NodeProperties: []GrantedNodeProperty{
			{Label: "CloudResource", IdentityKey: "uid", Properties: []string{"b", "a"}},
		},
		Nodes:            []GrantedNode{{Label: "ExternalPrincipal", IdentityKeys: []string{"uid"}}},
		RetractNodes:     true,
		AdoptLegacyOwner: false,
	}
	reordered := GrantedOutputs{
		Edges: []GrantedEdge{
			{EdgeType: "A", SourceLabel: "S", TargetLabel: "T"},
			{EdgeType: "B", SourceLabel: "S", TargetLabel: "T"},
		},
		NodeProperties: []GrantedNodeProperty{
			{Label: "CloudResource", IdentityKey: "uid", Properties: []string{"a", "b"}},
		},
		Nodes:            []GrantedNode{{Label: "ExternalPrincipal", IdentityKeys: []string{"uid"}}},
		RetractNodes:     true,
		AdoptLegacyOwner: false,
	}
	if !base.Equal(reordered) {
		t.Fatal("expected canonically identical GrantedOutputs to be equal")
	}

	grantedDiffCases := []struct {
		name  string
		other func() GrantedOutputs
	}{
		{
			name: "RetractNodes differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.RetractNodes = false
				return o
			},
		},
		{
			name: "AdoptLegacyOwner differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.AdoptLegacyOwner = true
				return o
			},
		},
		{
			name: "Edges differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.Edges[0].TargetLabel = "OtherTarget"
				return o
			},
		},
		{
			name: "NodeProperties length differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.NodeProperties = append(o.NodeProperties, GrantedNodeProperty{
					Label: "Extra", IdentityKey: "uid", Properties: []string{"x"},
				})
				return o
			},
		},
		{
			name: "NodeProperties label differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.NodeProperties[0].Label = "OtherResource"
				return o
			},
		},
		{
			name: "NodeProperties identity key differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.NodeProperties[0].IdentityKey = "arn"
				return o
			},
		},
		{
			name: "NodeProperties properties differ",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.NodeProperties[0].Properties = []string{"a", "c"}
				return o
			},
		},
		{
			name: "Nodes length differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.Nodes = append(o.Nodes, GrantedNode{Label: "ExtraNode", IdentityKeys: []string{"uid"}})
				return o
			},
		},
		{
			name: "Nodes label differs",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.Nodes[0].Label = "OtherPrincipal"
				return o
			},
		},
		{
			name: "Nodes identity keys differ",
			other: func() GrantedOutputs {
				o := base.Normalized()
				o.Nodes[0].IdentityKeys = []string{"arn"}
				return o
			},
		},
	}
	for _, tc := range grantedDiffCases {
		if base.Equal(tc.other()) {
			t.Fatalf("GrantedOutputs.Equal() = true when %s, want false", tc.name)
		}
	}

	mBase := PackMetadata{
		Description:    "  desc ",
		ReadinessPhase: "canonical_nodes_committed",
		Inputs:         []PackInputMetadata{{Name: "in1", FactKind: "aws_resource"}},
		Rules:          []PackRuleMetadata{{Name: "r1", Kind: "admit"}},
	}
	mSame := PackMetadata{
		Description:    "desc",
		ReadinessPhase: " canonical_nodes_committed ",
		Inputs:         []PackInputMetadata{{Name: "in1", FactKind: "aws_resource"}},
		Rules:          []PackRuleMetadata{{Name: "r1", Kind: "admit"}},
	}
	if !mBase.Equal(mSame) {
		t.Fatal("expected normalized PackMetadata to be equal")
	}
	if !(PackMetadata{Description: "x"}).Equal(PackMetadata{Description: "x", Inputs: []PackInputMetadata{}, Rules: []PackRuleMetadata{}}) {
		t.Fatal("expected PackMetadata with nil vs empty slices to be equal")
	}

	metaDiffCases := []struct {
		name  string
		other func() PackMetadata
	}{
		{
			name: "Description differs",
			other: func() PackMetadata {
				o := mBase.Normalized()
				o.Description = "other"
				return o
			},
		},
		{
			name: "ReadinessPhase differs",
			other: func() PackMetadata {
				o := mBase.Normalized()
				o.ReadinessPhase = "other_phase"
				return o
			},
		},
		{
			name: "Inputs differs",
			other: func() PackMetadata {
				o := mBase.Normalized()
				o.Inputs = []PackInputMetadata{{Name: "in2", FactKind: "s3_bucket_posture"}}
				return o
			},
		},
		{
			name: "Rules differs",
			other: func() PackMetadata {
				o := mBase.Normalized()
				o.Rules = []PackRuleMetadata{{Name: "r2", Kind: "derive"}}
				return o
			},
		},
	}
	for _, tc := range metaDiffCases {
		if mBase.Equal(tc.other()) {
			t.Fatalf("PackMetadata.Equal() = true when %s, want false", tc.name)
		}
	}
}
