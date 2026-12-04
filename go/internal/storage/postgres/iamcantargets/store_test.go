// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iamcantargets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordedQueryCall struct {
	query string
	args  []any
}

// crossScopeTargetQueryerStub answers candidateScopesQuery and
// batchedTargetFactsQuery and records every call's SQL and bound arguments.
type crossScopeTargetQueryerStub struct {
	scopeRows [][]any
	factRows  [][]any
	scopeErr  error
	factErr   error
	calls     []recordedQueryCall
}

func (q *crossScopeTargetQueryerStub) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.calls = append(q.calls, recordedQueryCall{query: query, args: slices.Clone(args)})
	switch query {
	case candidateScopesQuery:
		if q.scopeErr != nil {
			return nil, q.scopeErr
		}
		return &fakeRows{rows: q.scopeRows}, nil
	case batchedTargetFactsQuery:
		if q.factErr != nil {
			return nil, q.factErr
		}
		return &fakeRows{rows: q.factRows}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func fakeFactRow(t *testing.T, scopeID, generationID, arn string) []any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_s3_bucket",
		"resource_id":   arn,
		"arn":           arn,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return []any{
		"fact-" + scopeID + "-" + arn,
		scopeID,
		generationID,
		cloud.AWSResourceFactKind,
		"stable-" + arn,
		"1.0.0",
		"aws",
		int64(1),
		"observed",
		"aws",
		"src-" + arn,
		"",
		"",
		time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC),
		false,
		raw,
	}
}

// TestStoreLoadsPinnedActiveGenerationsInSingleBatch proves #12027:
// the store matches candidate scopes by (account_id, region / anyRegion) across
// both 3-part regional and 4-part service-slice scopes without coupling to
// parts[3] == service_kind, then executes ONE batched active-generation ARN
// lookup pinned to the sampled (scope_id, active_generation_id) pairs.
func TestStoreLoadsPinnedActiveGenerationsInSingleBatch(t *testing.T) {
	t.Parallel()

	s3ARN := "arn:aws:s3:::receipts"
	kmsARN := "arn:aws:kms:us-west-2:123456789012:key/abc"
	queryer := &crossScopeTargetQueryerStub{
		scopeRows: [][]any{
			{"aws:123456789012:us-east-1", "reg-gen-2", true, true, false},
			{"aws:123456789012:us-east-1:storage", "storage-gen-4", true, true, false},
			{"aws:123456789012:us-west-2:security", "", false, false, true},
		},
		factRows: [][]any{
			fakeFactRow(t, "aws:123456789012:us-east-1", "reg-gen-2", s3ARN),
			fakeFactRow(t, "aws:123456789012:us-east-1:storage", "storage-gen-4", kmsARN),
		},
	}
	store := Store{DB: queryer}
	snapshot, err := store.LoadCrossScopeTargets(context.Background(), iamcan.CrossScopeTargetRequest{
		AccountID:      "123456789012",
		ExcludeScopeID: "aws:123456789012:us-east-1:core",
		Targets: []iamcan.CrossScopeTarget{
			{ServiceKind: "kms", Region: "us-west-2", ARN: kmsARN},
			{ServiceKind: "s3", Region: "", ARN: s3ARN},
			{ServiceKind: "s3", Region: "", ARN: s3ARN}, // duplicate ARN must be deduplicated
		},
	})
	if err != nil {
		t.Fatalf("LoadCrossScopeTargets() error = %v", err)
	}

	if got, want := len(queryer.calls), 2; got != want {
		t.Fatalf("query round trips = %d, want %d (1 candidate probe + 1 batched fact lookup)", got, want)
	}

	// Verify candidateScopesQuery bound args: account, regions, anyRegion, excludeScopeID.
	candArgs := queryer.calls[0].args
	if got := candArgs[0]; got != "123456789012" {
		t.Fatalf("account arg = %v, want 123456789012", got)
	}
	if got, want := []string(candArgs[1].(array.StringArray)), []string{"us-west-2"}; !slices.Equal(got, want) {
		t.Fatalf("regions arg = %v, want %v", got, want)
	}
	if got := candArgs[2]; got != true {
		t.Fatalf("anyRegion arg = %v, want true for S3 target", got)
	}
	if got := candArgs[3]; got != "aws:123456789012:us-east-1:core" {
		t.Fatalf("excludeScope arg = %v", got)
	}

	// Verify batchedTargetFactsQuery bound args: active scope_ids, generation_ids, fact_kind, arns.
	factArgs := queryer.calls[1].args
	if got, want := []string(factArgs[0].(array.StringArray)), []string{"aws:123456789012:us-east-1", "aws:123456789012:us-east-1:storage"}; !slices.Equal(got, want) {
		t.Fatalf("active scope_ids = %v, want %v", got, want)
	}
	if got, want := []string(factArgs[1].(array.StringArray)), []string{"reg-gen-2", "storage-gen-4"}; !slices.Equal(got, want) {
		t.Fatalf("active generation_ids = %v, want %v", got, want)
	}
	if got := factArgs[2]; got != cloud.AWSResourceFactKind {
		t.Fatalf("fact_kind = %v, want %v", got, cloud.AWSResourceFactKind)
	}
	if got, want := []string(factArgs[3].(array.StringArray)), []string{kmsARN, s3ARN}; !slices.Equal(got, want) {
		t.Fatalf("arns = %v, want %v", got, want)
	}

	wantScopes := []iamcan.CrossScopeTargetScope{
		{ScopeID: "aws:123456789012:us-east-1", ActiveGenerationID: "reg-gen-2", GenerationActive: true, NodesCommitted: true},
		{ScopeID: "aws:123456789012:us-east-1:storage", ActiveGenerationID: "storage-gen-4", GenerationActive: true, NodesCommitted: true},
		{ScopeID: "aws:123456789012:us-west-2:security", GenerationPending: true},
	}
	if !slices.Equal(snapshot.Scopes, wantScopes) {
		t.Fatalf("scopes = %+v, want %+v", snapshot.Scopes, wantScopes)
	}
	if got := len(snapshot.Resources["aws:123456789012:us-east-1"]); got != 1 {
		t.Fatalf("3-part scope resources = %d, want 1", got)
	}
	if got := len(snapshot.Resources["aws:123456789012:us-east-1:storage"]); got != 1 {
		t.Fatalf("4-part storage slice resources = %d, want 1", got)
	}
}

// TestStoreRegionalRequestSetsAnyRegionFalseAndSkipsFactBatchWhenNoActiveScopes
// verifies regional requests keep anyRegion=false and skip the fact batch when
// no candidate scope has an active generation.
func TestStoreRegionalRequestSetsAnyRegionFalseAndSkipsFactBatchWhenNoActiveScopes(t *testing.T) {
	t.Parallel()

	queryer := &crossScopeTargetQueryerStub{
		scopeRows: [][]any{
			{"aws:123456789012:us-west-2:security", "", false, false, true},
		},
	}
	store := Store{DB: queryer}
	snapshot, err := store.LoadCrossScopeTargets(context.Background(), iamcan.CrossScopeTargetRequest{
		AccountID:      "123456789012",
		ExcludeScopeID: "aws:123456789012:us-east-1:core",
		Targets: []iamcan.CrossScopeTarget{
			{ServiceKind: "kms", Region: "us-west-2", ARN: "arn:aws:kms:us-west-2:123456789012:key/abc"},
		},
	})
	if err != nil {
		t.Fatalf("LoadCrossScopeTargets() error = %v", err)
	}
	if got := len(queryer.calls); got != 1 {
		t.Fatalf("query calls = %d, want 1 (no fact batch when zero scopes active)", got)
	}
	if got := queryer.calls[0].args[2]; got != false {
		t.Fatalf("anyRegion = %v, want false for regional-only targets", got)
	}
	if len(snapshot.Resources) != 0 {
		t.Fatalf("resources = %+v, want empty", snapshot.Resources)
	}
}

// TestStoreSurfacesErrors proves a store that cannot answer on either the
// candidate-scope probe or the batched fact query returns an error, never an
// empty snapshot the handler would read as "settled, unresolved".
func TestStoreSurfacesErrors(t *testing.T) {
	t.Parallel()

	t.Run("candidate scope query error", func(t *testing.T) {
		t.Parallel()
		store := Store{DB: &crossScopeTargetQueryerStub{scopeErr: errors.New("connection reset")}}
		_, err := store.LoadCrossScopeTargets(context.Background(), iamcan.CrossScopeTargetRequest{
			AccountID: "123456789012",
			Targets:   []iamcan.CrossScopeTarget{{ServiceKind: "s3", ARN: "arn:aws:s3:::receipts"}},
		})
		if err == nil {
			t.Fatal("LoadCrossScopeTargets() error = nil, want the scope query error")
		}
	})

	t.Run("batched fact query error", func(t *testing.T) {
		t.Parallel()
		store := Store{DB: &crossScopeTargetQueryerStub{
			scopeRows: [][]any{{"aws:123456789012:us-east-1:storage", "gen-1", true, true, false}},
			factErr:   errors.New("timeout reading fact_records"),
		}}
		_, err := store.LoadCrossScopeTargets(context.Background(), iamcan.CrossScopeTargetRequest{
			AccountID: "123456789012",
			Targets:   []iamcan.CrossScopeTarget{{ServiceKind: "s3", ARN: "arn:aws:s3:::receipts"}},
		})
		if err == nil {
			t.Fatal("LoadCrossScopeTargets() error = nil, want the batched fact query error")
		}
	})
}

// TestStoreEmptyRequestIsFree proves an intent with no exact cross-scope target
// costs no query.
func TestStoreEmptyRequestIsFree(t *testing.T) {
	t.Parallel()
	queryer := &crossScopeTargetQueryerStub{scopeErr: errors.New("must not be called")}
	store := Store{DB: queryer}
	if _, err := store.LoadCrossScopeTargets(context.Background(), iamcan.CrossScopeTargetRequest{AccountID: "123456789012"}); err != nil {
		t.Fatalf("LoadCrossScopeTargets() error = %v", err)
	}
}

// fakeRows replays fixed rows of typed columns for candidate and fact queries.
type fakeRows struct {
	rows  [][]any
	index int
}

func (r *fakeRows) Next() bool { return r.index < len(r.rows) }

func (r *fakeRows) Scan(dest ...any) error {
	row := r.rows[r.index]
	r.index++
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			*target = row[i].(string)
		case *bool:
			*target = row[i].(bool)
		case *int64:
			*target = row[i].(int64)
		case *time.Time:
			*target = row[i].(time.Time)
		case *[]byte:
			*target = row[i].([]byte)
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }
