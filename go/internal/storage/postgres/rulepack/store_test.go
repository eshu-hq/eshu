// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

type fakeRows struct {
	rows [][]any
	idx  int
	err  error
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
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
	err := store.UpsertActive(context.Background(), Record{
		Name:             "ec2_kms",
		Domain:           "ec2_block_device_kms_posture_materialization",
		Source:           SourceEmbedded,
		Version:          "1.2.0",
		PackDigest:       "sha256:1234",
		EvidenceSource:   "reducer/ec2-block-device-kms-posture",
		WorkerLane:       "reducer-cloud-infra",
		ProvenancePrefix: "ec2_block_device_kms_",
		GrantedOutputs: GrantedOutputs{
			NodeProperties: []GrantedNodeProperty{
				{Label: "CloudResource", IdentityKey: "uid", Properties: []string{"z_prop", "a_prop"}},
			},
			RetractNodes:     true,
			AdoptLegacyOwner: true,
		},
		PackMetadata: PackMetadata{
			Description:    "EC2 KMS posture",
			ReadinessPhase: "canonical_nodes_committed",
			Inputs:         []PackInputMetadata{{Name: "ec2", FactKind: "aws_resource"}},
			Rules:          []PackRuleMetadata{{Name: "r1", Kind: "admit"}},
		},
		UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("UpsertActive() error = %v", err)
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

func TestStoreValidationAndWrappedErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("db down")
	errDB := &fakeDB{
		queryFn: func(context.Context, string, ...any) (db.Rows, error) { return nil, sentinel },
		execFn:  func(context.Context, string, ...any) (sql.Result, error) { return nil, sentinel },
	}

	var nilStore *Store
	if _, err := nilStore.List(context.Background()); err == nil {
		t.Fatal("nil Store.List() = nil, want error")
	}
	if err := NewStore(nil).MarkRetired(context.Background(), "p", time.Now()); err == nil {
		t.Fatal("nil DB MarkRetired() = nil, want error")
	}

	store := NewStore(errDB)
	if _, err := store.List(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("List() error = %v, want wrapped %v", err, sentinel)
	}
	if _, err := store.ListActiveScopes(context.Background()); !errors.Is(err, sentinel) {
		t.Fatalf("ListActiveScopes() error = %v, want wrapped %v", err, sentinel)
	}
	if err := store.MarkRetired(context.Background(), "p", time.Now()); !errors.Is(err, sentinel) {
		t.Fatalf("MarkRetired() error = %v, want wrapped %v", err, sentinel)
	}
	if err := store.UpsertActive(context.Background(), Record{Name: "bad", Domain: "d", Source: "unknown"}); err == nil {
		t.Fatal("UpsertActive(invalid source) = nil, want error")
	}
}

func TestGrantedOutputsAndPackMetadataEquality(t *testing.T) {
	t.Parallel()

	a := GrantedOutputs{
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
	b := GrantedOutputs{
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
	if !a.Equal(b) {
		t.Fatal("expected canonically identical GrantedOutputs to be equal")
	}
	b.RetractNodes = false
	if a.Equal(b) {
		t.Fatal("expected GrantedOutputs with different RetractNodes to differ")
	}

	m1 := PackMetadata{Description: "  desc ", ReadinessPhase: "canonical_nodes_committed"}
	m2 := PackMetadata{Description: "desc", ReadinessPhase: "canonical_nodes_committed", Inputs: []PackInputMetadata{}, Rules: []PackRuleMetadata{}}
	if !m1.Equal(m2) {
		t.Fatal("expected normalized PackMetadata with nil vs empty slices to be equal")
	}
	m2.Rules = []PackRuleMetadata{{Name: "r1", Kind: "admit"}}
	if m1.Equal(m2) {
		t.Fatal("expected PackMetadata with different Rules to differ")
	}
}
