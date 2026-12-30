// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	cloudjoin "github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordedCall struct {
	summary string
	query   string
	args    []any
}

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
		return fmt.Errorf("scan column count %d != row len %d", len(dest), len(row))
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
		case *json.RawMessage:
			*target = row[i].(json.RawMessage)
		case *[]byte:
			*target = row[i].([]byte)
		default:
			return fmt.Errorf("unsupported scan type %T", dest[i])
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.err }
func (r *fakeRows) Close() error { return nil }

type queryerStub struct {
	scopeRows   [][]any
	factRows    [][]any
	tfstateRows [][]any
	scopeErr    error
	factErr     error
	tfstateErr  error
	calls       []recordedCall
}

func (q *queryerStub) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	q.calls = append(q.calls, recordedCall{
		summary: db.QuerySummaryFromContext(ctx),
		query:   query,
		args:    slices.Clone(args),
	})
	switch query {
	case candidateSiblingScopesQuery:
		if q.scopeErr != nil {
			return nil, q.scopeErr
		}
		return &fakeRows{rows: q.scopeRows}, nil
	case batchedSiblingTargetFactsQuery:
		if q.factErr != nil {
			return nil, q.factErr
		}
		return &fakeRows{rows: q.factRows}, nil
	case ecsTfstateLookupSQL:
		if q.tfstateErr != nil {
			return nil, q.tfstateErr
		}
		return &fakeRows{rows: q.tfstateRows}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func fakeAWSFactRow(t *testing.T, scopeID, generationID, resourceID, arn string) []any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_kms_key",
		"resource_id":   resourceID,
		"arn":           arn,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	return []any{
		"fact-" + scopeID + "-" + resourceID,
		scopeID,
		generationID,
		cloud.AWSResourceFactKind,
		"stable-" + resourceID,
		"1.0.0",
		"aws",
		int64(1),
		"observed",
		"aws",
		resourceID,
		"",
		resourceID,
		now,
		false,
		raw,
	}
}

func TestRelationshipTargetStoreLoadSiblingTargets(t *testing.T) {
	t.Parallel()

	t.Run("empty target keys is a no-op", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{}
		got, err := (&RelationshipTargetStore{DB: stub}).LoadSiblingTargets(context.Background(), cloudjoin.SiblingTargetRequest{
			AccountID: "123456789012", Region: "us-east-1", ExcludeScopeID: "aws:123456789012:us-east-1:lambda",
		})
		if err != nil {
			t.Fatalf("LoadSiblingTargets() error = %v", err)
		}
		if len(stub.calls) != 0 || len(got.Scopes) != 0 {
			t.Fatalf("expected zero DB calls for empty keys, got %d calls", len(stub.calls))
		}
	})

	t.Run("fails closed on nil DB or invalid account/region", func(t *testing.T) {
		t.Parallel()
		req := cloudjoin.SiblingTargetRequest{AccountID: "123456789012", Region: "us-east-1", TargetKeys: []string{"subnet-1"}}
		if _, err := (&RelationshipTargetStore{}).LoadSiblingTargets(context.Background(), req); err == nil {
			t.Fatal("expected error when DB is nil")
		}
		if _, err := (&RelationshipTargetStore{DB: &queryerStub{}}).LoadSiblingTargets(context.Background(), cloudjoin.SiblingTargetRequest{
			AccountID: "123456789012:evil", Region: "us-east-1", TargetKeys: []string{"subnet-1"},
		}); err == nil {
			t.Fatal("expected error when account contains colon")
		}
	})

	t.Run("loads only active and node-committed sibling scopes", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{
			scopeRows: [][]any{
				{"aws:123456789012:us-east-1:kms", "gen-kms-1", true, true, false},
				{"aws:123456789012:us-east-1:ec2", "gen-ec2-1", true, false, true},
			},
			factRows: [][]any{
				fakeAWSFactRow(t, "aws:123456789012:us-east-1:kms", "gen-kms-1", "key-1", "arn:aws:kms:us-east-1:123456789012:key/k1"),
			},
		}
		snapshot, err := (&RelationshipTargetStore{DB: stub}).LoadSiblingTargets(context.Background(), cloudjoin.SiblingTargetRequest{
			AccountID:      "123456789012",
			Region:         "us-east-1",
			ExcludeScopeID: "aws:123456789012:us-east-1:lambda",
			TargetKeys:     []string{"subnet-1", "arn:aws:kms:us-east-1:123456789012:key/k1", "subnet-1"},
		})
		if err != nil {
			t.Fatalf("LoadSiblingTargets() error = %v", err)
		}
		if len(snapshot.Scopes) != 2 {
			t.Fatalf("Scopes len = %d, want 2", len(snapshot.Scopes))
		}
		if len(snapshot.Resources["aws:123456789012:us-east-1:kms"]) != 1 {
			t.Fatalf("expected 1 loaded resource in kms scope, got %+v", snapshot.Resources)
		}
		if len(stub.calls) != 2 {
			t.Fatalf("calls = %d, want 2", len(stub.calls))
		}
		if got := stub.calls[1].args[0]; !reflect.DeepEqual(got, array.StringArray([]string{"aws:123456789012:us-east-1:kms"})) {
			t.Fatalf("uncommitted ec2 scope should be excluded from fact query: args[0] = %v", got)
		}
		if got := stub.calls[1].args[3]; !reflect.DeepEqual(got, array.StringArray([]string{"arn:aws:kms:us-east-1:123456789012:key/k1", "subnet-1"})) {
			t.Fatalf("deduped sorted TargetKeys arg = %v", got)
		}
	})

	t.Run("propagates storage errors", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{scopeErr: errors.New("connection lost")}
		if _, err := (&RelationshipTargetStore{DB: stub}).LoadSiblingTargets(context.Background(), cloudjoin.SiblingTargetRequest{
			AccountID: "123456789012", Region: "us-east-1", TargetKeys: []string{"k1"},
		}); err == nil {
			t.Fatal("expected propagated query error")
		}
	})
}

func TestECSTfstateStoreListClaims(t *testing.T) {
	t.Parallel()

	t.Run("empty service names returns empty complete result without querying", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{}
		res, err := NewECSTfstateStore(stub, 0).ListECSTfstateClaims(context.Background(), []string{"", "  "})
		if err != nil {
			t.Fatalf("ListECSTfstateClaims() error = %v", err)
		}
		if !res.Complete || len(res.Claims) != 0 || len(stub.calls) != 0 {
			t.Fatalf("unexpected result %+v calls=%d", res, len(stub.calls))
		}
	})

	t.Run("returns bounded complete claims", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{
			tfstateRows: [][]any{
				{"state_snapshot:s3:hash-orders", "orders", "arn:aws:ecs:us-east-1:123456789012:cluster/prod", "module.ecs.aws_ecs_service.orders", "arn:aws:ecs:us-east-1:123456789012:service/prod/orders"},
			},
		}
		res, err := NewECSTfstateStore(stub, 10).ListECSTfstateClaims(context.Background(), []string{"orders", "orders"})
		if err != nil {
			t.Fatalf("ListECSTfstateClaims() error = %v", err)
		}
		if !res.Complete || len(res.Claims) != 1 {
			t.Fatalf("res = %+v, want 1 complete claim", res)
		}
		if res.Claims[0].ScopeID != "state_snapshot:s3:hash-orders" || res.Claims[0].Name != "orders" || res.Claims[0].ServiceARN == "" {
			t.Fatalf("unexpected claim: %+v", res.Claims[0])
		}
		if gotLimit := stub.calls[0].args[1]; gotLimit != 11 {
			t.Fatalf("limit arg = %v, want limit+1 (11)", gotLimit)
		}
	})

	t.Run("resolves owning repository via BackendResolver and flags ambiguous owner", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{
			tfstateRows: [][]any{
				{"state_snapshot:s3:hash-owned", "orders", "arn:aws:ecs:us-east-1:123456789012:cluster/prod", "aws_ecs_service.orders", "arn:aws:ecs:us-east-1:123456789012:service/prod/orders"},
				{"state_snapshot:s3:hash-ambig", "billing", "arn:aws:ecs:us-east-1:123456789012:cluster/prod", "aws_ecs_service.billing", "arn:aws:ecs:us-east-1:123456789012:service/prod/billing"},
			},
		}
		store := NewECSTfstateStore(stub, 10)
		store.BackendResolver = tfstatebackend.NewResolver(&stubBatchBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "hash-owned"}: {
					{RepoID: "repo:orders", BackendKind: "s3", LocatorHash: "hash-owned"},
				},
				{BackendKind: "s3", LocatorHash: "hash-ambig"}: {
					{RepoID: "repo:billing-a", BackendKind: "s3", LocatorHash: "hash-ambig"},
					{RepoID: "repo:billing-b", BackendKind: "s3", LocatorHash: "hash-ambig"},
				},
			},
		})
		res, err := store.ListECSTfstateClaims(context.Background(), []string{"orders", "billing"})
		if err != nil {
			t.Fatalf("ListECSTfstateClaims() error = %v", err)
		}
		if !res.Complete || len(res.Claims) != 2 {
			t.Fatalf("res = %+v, want 2 complete claims", res)
		}
		if res.Claims[0].RepoID != "repo:orders" || res.Claims[0].RepoAmbiguous {
			t.Fatalf("owned claim = %+v, want RepoID=repo:orders RepoAmbiguous=false", res.Claims[0])
		}
		if res.Claims[1].RepoID != "" || !res.Claims[1].RepoAmbiguous {
			t.Fatalf("ambiguous claim = %+v, want empty RepoID RepoAmbiguous=true", res.Claims[1])
		}
	})

	t.Run("marks incomplete and discards truncated prefix when limit exceeded", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{
			tfstateRows: [][]any{
				{"state_snapshot:s3:h1", "orders", "prod", "aws_ecs_service.a", ""},
				{"state_snapshot:s3:h2", "orders", "prod", "aws_ecs_service.b", ""},
			},
		}
		res, err := NewECSTfstateStore(stub, 1).ListECSTfstateClaims(context.Background(), []string{"orders"})
		if err != nil {
			t.Fatalf("ListECSTfstateClaims() error = %v", err)
		}
		if res.Complete || len(res.Claims) != 0 {
			t.Fatalf("expected Complete=false and nil Claims on overflow, got %+v", res)
		}
	})

	t.Run("query SQL keeps required active-generation and type filters", func(t *testing.T) {
		t.Parallel()
		compact := strings.Join(strings.Fields(batchedSiblingTargetFactsQuery), " ")
		for _, want := range []string{
			"fact.fact_kind = 'aws_resource'",
			"eshu_aws_resource_target_keys_v1(fact.payload)",
		} {
			if !strings.Contains(compact, want) {
				t.Errorf("batchedSiblingTargetFactsQuery missing %q", want)
			}
		}
		compactScopes := strings.Join(strings.Fields(candidateSiblingScopesQuery), " ")
		for _, want := range []string{
			"split_part(scope.scope_id, ':', 2) = $1",
			"split_part(scope.scope_id, ':', 3) = $2",
			"scope.scope_id <> $3",
		} {
			if !strings.Contains(compactScopes, want) {
				t.Errorf("candidateSiblingScopesQuery missing %q", want)
			}
		}
		compactState := strings.Join(strings.Fields(ecsTfstateLookupSQL), " ")
		if strings.Contains(compactState, "matched_state_facts") {
			t.Errorf("ecsTfstateLookupSQL must filter active generations inside LATERAL without materializing matched_state_facts CTE")
		}
		if strings.Count(compactState, "LIMIT $2") < 2 {
			t.Errorf("ecsTfstateLookupSQL must bound work inside LATERAL and on outer query with LIMIT $2, got %d", strings.Count(compactState, "LIMIT $2"))
		}
		for _, want := range []string{
			"CROSS JOIN LATERAL (",
			"matched.scope_id",
			"scope.scope_kind = 'state_snapshot'",
			"scope.active_generation_id = fact.generation_id",
			"generation.status = 'active'",
			"fact.fact_kind = 'terraform_state_resource'",
			"'aws_ecs_service'",
			"payload->'attributes'->>'id'",
			"LIMIT $2",
		} {
			if !strings.Contains(compactState, want) {
				t.Errorf("ecsTfstateLookupSQL missing %q", want)
			}
		}
		for _, forbidden := range []string{"fact.payload->>'repo_id'", "fact.payload->>'path'"} {
			if strings.Contains(compactState, forbidden) {
				t.Errorf("ecsTfstateLookupSQL must not select nonexistent key %q", forbidden)
			}
		}
	})
}

func TestAWSCloudStoreQuerySummaries(t *testing.T) {
	t.Parallel()

	t.Run("ListSiblingScopes stamps candidate sibling scopes summary", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{
			scopeRows: [][]any{
				{"aws:123456789012:us-east-1:kms", "gen-kms-1", true, true, false},
			},
		}
		if _, err := (&RelationshipTargetStore{DB: stub}).ListSiblingScopes(
			context.Background(),
			"123456789012",
			"us-east-1",
			"aws:123456789012:us-east-1:lambda",
		); err != nil {
			t.Fatalf("ListSiblingScopes() error = %v", err)
		}
		if len(stub.calls) != 1 || stub.calls[0].summary != "aws_relationship_candidate_sibling_scopes" {
			t.Fatalf("ListSiblingScopes summaries = %+v, want [aws_relationship_candidate_sibling_scopes]", stub.calls)
		}
	})

	t.Run("LoadSiblingTargets stamps distinct summaries for candidate and target queries", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{
			scopeRows: [][]any{
				{"aws:123456789012:us-east-1:kms", "gen-kms-1", true, true, false},
			},
			factRows: [][]any{
				fakeAWSFactRow(t, "aws:123456789012:us-east-1:kms", "gen-kms-1", "key-1", "arn:aws:kms:us-east-1:123456789012:key/k1"),
			},
		}
		if _, err := (&RelationshipTargetStore{DB: stub}).LoadSiblingTargets(context.Background(), cloudjoin.SiblingTargetRequest{
			AccountID:      "123456789012",
			Region:         "us-east-1",
			ExcludeScopeID: "aws:123456789012:us-east-1:lambda",
			TargetKeys:     []string{"key-1"},
		}); err != nil {
			t.Fatalf("LoadSiblingTargets() error = %v", err)
		}
		if len(stub.calls) != 2 {
			t.Fatalf("calls = %d, want 2", len(stub.calls))
		}
		got := []string{stub.calls[0].summary, stub.calls[1].summary}
		want := []string{"aws_relationship_candidate_sibling_scopes", "aws_relationship_load_sibling_targets"}
		if !slices.Equal(got, want) {
			t.Fatalf("LoadSiblingTargets query summaries = %q, want %q", got, want)
		}
	})

	t.Run("ListECSTfstateClaims stamps aws_ecs_list_tfstate_claims without leaking to BackendResolver", func(t *testing.T) {
		t.Parallel()
		stub := &queryerStub{
			tfstateRows: [][]any{
				{"state_snapshot:s3:hash-owned", "orders", "arn:aws:ecs:us-east-1:123456789012:cluster/prod", "aws_ecs_service.orders", "arn:aws:ecs:us-east-1:123456789012:service/prod/orders"},
			},
		}
		backend := &stubBatchBackendQuery{
			rows: map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{
				{BackendKind: "s3", LocatorHash: "hash-owned"}: {
					{RepoID: "repo:orders", BackendKind: "s3", LocatorHash: "hash-owned"},
				},
			},
		}
		store := NewECSTfstateStore(stub, 10)
		store.BackendResolver = tfstatebackend.NewResolver(backend)
		if _, err := store.ListECSTfstateClaims(context.Background(), []string{"orders"}); err != nil {
			t.Fatalf("ListECSTfstateClaims() error = %v", err)
		}
		if len(stub.calls) != 1 || stub.calls[0].summary != "aws_ecs_list_tfstate_claims" {
			t.Fatalf("ListECSTfstateClaims query summaries = %+v, want [aws_ecs_list_tfstate_claims]", stub.calls)
		}
		if !slices.Equal(backend.summaries, []string{""}) {
			t.Fatalf("BackendResolver summaries = %q, want [\"\"] (must not leak ECS query summary)", backend.summaries)
		}
	})
}

type stubBatchBackendQuery struct {
	rows      map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow
	summaries []string
}

func (s *stubBatchBackendQuery) ListTerraformBackendsByLocator(
	ctx context.Context,
	backendKind string,
	locatorHash string,
) ([]tfstatebackend.TerraformBackendRow, error) {
	s.summaries = append(s.summaries, db.QuerySummaryFromContext(ctx))
	return s.rows[tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}], nil
}

func (s *stubBatchBackendQuery) ListTerraformBackendsByLocators(
	ctx context.Context,
	keys []tfstatebackend.BackendLocatorKey,
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	s.summaries = append(s.summaries, db.QuerySummaryFromContext(ctx))
	out := make(map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, len(keys))
	for _, key := range keys {
		out[key] = s.rows[key]
	}
	return out, nil
}

// TestBatchedSiblingTargetFactsQueryPrunesByDomainFamily is the #11944 drift
// guard for the cross-scope sibling target read: aws_resource maps to
// cloud_infra, and the shipped query carries that pruning predicate next to
// its fact_kind clause so every other LIST partition is skipped. The family
// is derived from facts.DomainFamilyForFactKind so the guard fails if the
// mapping ever changes.
func TestBatchedSiblingTargetFactsQueryPrunesByDomainFamily(t *testing.T) {
	t.Parallel()

	family, err := facts.DomainFamilyForFactKind(cloud.AWSResourceFactKind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(%q): %v", cloud.AWSResourceFactKind, err)
	}
	predicate := "fact.domain_family = '" + family + "'"
	if !strings.Contains(batchedSiblingTargetFactsQuery, predicate) {
		t.Fatalf("batchedSiblingTargetFactsQuery lacks pruning predicate %q", predicate)
	}
}
