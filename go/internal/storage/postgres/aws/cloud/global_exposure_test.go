// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type globalExposureQueryStub struct {
	queryerStub
	globalFactRows [][]any
	globalFactErr  error
	cfScopeRows    [][]any
	cfScopeErr     error
	cfWAFRows      [][]any
	cfWAFErr       error
}

func (q *globalExposureQueryStub) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case globalExposureTargetFactsQuery:
		q.calls = append(q.calls, recordedCall{
			summary: db.QuerySummaryFromContext(ctx),
			query:   query,
			args:    slices.Clone(args),
		})
		if q.globalFactErr != nil {
			return nil, q.globalFactErr
		}
		return &fakeRows{rows: q.globalFactRows}, nil
	case activeCloudflareScopesQuery:
		q.calls = append(q.calls, recordedCall{
			summary: db.QuerySummaryFromContext(ctx),
			query:   query,
			args:    slices.Clone(args),
		})
		if q.cfScopeErr != nil {
			return nil, q.cfScopeErr
		}
		return &fakeRows{rows: q.cfScopeRows}, nil
	case cloudflareWAFRulesetsQuery:
		q.calls = append(q.calls, recordedCall{
			summary: db.QuerySummaryFromContext(ctx),
			query:   query,
			args:    slices.Clone(args),
		})
		if q.cfWAFErr != nil {
			return nil, q.cfWAFErr
		}
		return &fakeRows{rows: q.cfWAFRows}, nil
	default:
		return q.queryerStub.QueryContext(ctx, query, args...)
	}
}

func fakeCloudFrontFactRow(t *testing.T, scopeID, generationID, cfARN string) []any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"account_id":    "123456789012",
		"region":        "aws-global",
		"resource_type": "aws_cloudfront_distribution",
		"resource_id":   cfARN,
		"arn":           cfARN,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	return []any{
		"fact-" + scopeID + "-cf",
		scopeID,
		generationID,
		cloud.AWSResourceFactKind,
		"stable-cf",
		"1.0.0",
		"aws",
		int64(1),
		"observed",
		"aws",
		cfARN,
		"",
		cfARN,
		now,
		false,
		raw,
	}
}

func fakeCloudflareWAFFactRow(t *testing.T, scopeID, generationID, zoneName string) []any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"account_id":           "cf-acc-1",
		"ruleset_id":           "rs-1",
		"name":                 "Managed WAF",
		"kind":                 "zone",
		"phase":                "http_request_firewall_managed",
		"zone_name":            zoneName,
		"enabled":              true,
		"managed_ruleset_refs": []string{"cf_managed"},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	return []any{
		"fact-cf-1",
		scopeID,
		generationID,
		factschema.FactKindCloudflareWAFRuleset,
		"stable-cf-waf",
		"1.0.0",
		"cloudflare",
		int64(1),
		"observed",
		"cloudflare",
		"rs-1",
		"",
		"rs-1",
		now,
		false,
		raw,
	}
}

func TestRelationshipTargetStoreGlobalExposureAndCloudflareWAF(t *testing.T) {
	t.Parallel()

	t.Run("LoadGlobalExposureTargets fails closed on invalid account or nil DB", func(t *testing.T) {
		t.Parallel()
		if _, err := (RelationshipTargetStore{}).LoadGlobalExposureTargets(context.Background(), "123456789012", ""); err == nil {
			t.Fatal("expected error with nil DB")
		}
		if _, err := (RelationshipTargetStore{DB: &globalExposureQueryStub{}}).LoadGlobalExposureTargets(context.Background(), "bad:acct", ""); err == nil {
			t.Fatal("expected error with malformed account id")
		}
	})

	t.Run("LoadGlobalExposureTargets queries aws-global committed scopes and stamps query summary", func(t *testing.T) {
		t.Parallel()
		const cfARN = "arn:aws:cloudfront::123456789012:distribution/E1GLOBAL"
		stub := &globalExposureQueryStub{
			queryerStub: queryerStub{
				scopeRows: [][]any{
					{"aws:123456789012:aws-global:cloudfront", "gen-cf-1", true, true, false},
					{"aws:123456789012:aws-global:pending", "gen-cf-2", true, false, false},
				},
			},
			globalFactRows: [][]any{
				fakeCloudFrontFactRow(t, "aws:123456789012:aws-global:cloudfront", "gen-cf-1", cfARN),
			},
		}
		got, err := (RelationshipTargetStore{DB: stub}).LoadGlobalExposureTargets(
			context.Background(), "123456789012", "aws:123456789012:us-east-1:elbv2",
		)
		if err != nil {
			t.Fatalf("LoadGlobalExposureTargets() error = %v", err)
		}
		if got.Truncated || len(got.Envelopes) != 1 || got.Envelopes[0].FactID != "fact-aws:123456789012:aws-global:cloudfront-cf" {
			t.Fatalf("got = %+v, want 1 non-truncated CloudFront envelope", got)
		}
		if len(stub.calls) != 2 {
			t.Fatalf("calls = %d, want 2", len(stub.calls))
		}
		if stub.calls[0].args[1] != "aws-global" {
			t.Fatalf("scope region arg = %v, want aws-global", stub.calls[0].args[1])
		}
		if stub.calls[1].summary != querySummaryLoadGlobalExposureTargets {
			t.Fatalf("global exposure query summary = %q, want %q", stub.calls[1].summary, querySummaryLoadGlobalExposureTargets)
		}
		if gotErr := (&globalExposureQueryStub{globalFactErr: errors.New("db down"), queryerStub: queryerStub{scopeRows: [][]any{{"aws:123456789012:aws-global", "g1", true, true, false}}}}); true {
			if _, err := (RelationshipTargetStore{DB: gotErr}).LoadGlobalExposureTargets(context.Background(), "123456789012", ""); err == nil || !strings.Contains(err.Error(), "aws-global") {
				t.Fatalf("expected wrapped SQL error, got %v", err)
			}
		}
	})

	t.Run("LoadGlobalExposureTargets skips fact query when no aws-global scope is committed", func(t *testing.T) {
		t.Parallel()
		stub := &globalExposureQueryStub{
			queryerStub: queryerStub{
				scopeRows: [][]any{
					{"aws:123456789012:aws-global:cloudfront", "gen-cf-1", true, false, true},
				},
			},
		}
		got, err := (RelationshipTargetStore{DB: stub}).LoadGlobalExposureTargets(context.Background(), "123456789012", "")
		if err != nil {
			t.Fatalf("LoadGlobalExposureTargets() error = %v", err)
		}
		if got.Truncated || len(got.Envelopes) != 0 || len(stub.calls) != 1 {
			t.Fatalf("expected 0 facts, Truncated=false and 1 scope query, got %+v calls=%d", got, len(stub.calls))
		}
	})

	t.Run("LoadGlobalExposureTargets fetches limit+1 and trims with Truncated=true on overflow", func(t *testing.T) {
		t.Parallel()
		const cfARN1 = "arn:aws:cloudfront::123456789012:distribution/E1"
		const cfARN2 = "arn:aws:cloudfront::123456789012:distribution/E2"
		const cfARN3 = "arn:aws:cloudfront::123456789012:distribution/E3"
		stub := &globalExposureQueryStub{
			queryerStub: queryerStub{
				scopeRows: [][]any{
					{"aws:123456789012:aws-global:cloudfront", "gen-cf-1", true, true, false},
				},
			},
			globalFactRows: [][]any{
				fakeCloudFrontFactRow(t, "aws:123456789012:aws-global:cloudfront", "gen-cf-1", cfARN1),
				fakeCloudFrontFactRow(t, "aws:123456789012:aws-global:cloudfront", "gen-cf-1", cfARN2),
				fakeCloudFrontFactRow(t, "aws:123456789012:aws-global:cloudfront", "gen-cf-1", cfARN3),
			},
		}
		store := RelationshipTargetStore{DB: stub, GlobalExposureTargetLimit: 2}
		got, err := store.LoadGlobalExposureTargets(context.Background(), "123456789012", "")
		if err != nil {
			t.Fatalf("LoadGlobalExposureTargets() error = %v", err)
		}
		if gotLimit := stub.calls[1].args[4]; gotLimit != 3 {
			t.Fatalf("SQL limit arg = %v, want limit+1 (3)", gotLimit)
		}
		if !got.Truncated || len(got.Envelopes) != 2 {
			t.Fatalf("got Truncated=%v len=%d, want Truncated=true len=2", got.Truncated, len(got.Envelopes))
		}
	})

	t.Run("LoadCloudflareWAFRulesets queries active scopes and stamps summary", func(t *testing.T) {
		t.Parallel()
		if _, err := (RelationshipTargetStore{}).LoadCloudflareWAFRulesets(context.Background()); err == nil {
			t.Fatal("expected error with nil DB")
		}
		stub := &globalExposureQueryStub{
			cfScopeRows: [][]any{
				{"cloudflare:cf-acc-1", "gen-1"},
			},
			cfWAFRows: [][]any{
				fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "edge.example.com"),
			},
		}
		got, err := (RelationshipTargetStore{DB: stub}).LoadCloudflareWAFRulesets(context.Background())
		if err != nil {
			t.Fatalf("LoadCloudflareWAFRulesets() error = %v", err)
		}
		if got.Truncated || len(got.Envelopes) != 1 || got.Envelopes[0].FactKind != factschema.FactKindCloudflareWAFRuleset {
			t.Fatalf("got = %+v, want 1 non-truncated cloudflare_waf_ruleset", got)
		}
		if len(stub.calls) != 2 ||
			stub.calls[0].summary != querySummaryLoadCloudflareWAFScopes ||
			stub.calls[1].summary != querySummaryLoadCloudflareWAFRulesets {
			t.Fatalf("calls = %+v, want [%s %s]", stub.calls, querySummaryLoadCloudflareWAFScopes, querySummaryLoadCloudflareWAFRulesets)
		}
		errScopeStub := &globalExposureQueryStub{cfScopeErr: fmt.Errorf("scope query failed")}
		if _, err := (RelationshipTargetStore{DB: errScopeStub}).LoadCloudflareWAFRulesets(context.Background()); err == nil {
			t.Fatal("expected SQL error from active Cloudflare scope query")
		}
		errStub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFErr:    fmt.Errorf("pg timeout"),
		}
		if _, err := (RelationshipTargetStore{DB: errStub}).LoadCloudflareWAFRulesets(context.Background()); err == nil {
			t.Fatal("expected SQL error from LoadCloudflareWAFRulesets")
		}
	})

	t.Run("LoadCloudflareWAFRulesets fetches limit+1 and sets Truncated=true on ruleset or scope overflow", func(t *testing.T) {
		t.Parallel()
		stub := &globalExposureQueryStub{
			cfScopeRows: [][]any{
				{"cloudflare:cf-acc-1", "gen-1"},
			},
			cfWAFRows: [][]any{
				fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "a.example.com"),
				fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "b.example.com"),
				fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "c.example.com"),
			},
		}
		store := RelationshipTargetStore{DB: stub, CloudflareScopeLimit: 10, CloudflareWAFRulesetLimit: 2}
		got, err := store.LoadCloudflareWAFRulesets(context.Background())
		if err != nil {
			t.Fatalf("LoadCloudflareWAFRulesets() error = %v", err)
		}
		if gotScopeLimit := stub.calls[0].args[0]; gotScopeLimit != 11 {
			t.Fatalf("scope SQL limit arg = %v, want scopeLimit+1 (11)", gotScopeLimit)
		}
		if gotRulesetLimit := stub.calls[1].args[3]; gotRulesetLimit != 3 {
			t.Fatalf("ruleset SQL limit arg = %v, want rulesetLimit+1 (3)", gotRulesetLimit)
		}
		if !got.Truncated || len(got.Envelopes) != 2 {
			t.Fatalf("got Truncated=%v len=%d, want Truncated=true len=2", got.Truncated, len(got.Envelopes))
		}

		// Scope-level overflow must also mark Truncated=true even when rulesets fit under rulesetLimit.
		scopeOverflowStub := &globalExposureQueryStub{
			cfScopeRows: [][]any{
				{"cloudflare:cf-acc-1", "gen-1"},
				{"cloudflare:cf-acc-2", "gen-2"},
			},
			cfWAFRows: [][]any{
				fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "a.example.com"),
			},
		}
		scopeOverflowStore := RelationshipTargetStore{DB: scopeOverflowStub, CloudflareScopeLimit: 1, CloudflareWAFRulesetLimit: 10}
		gotScopeOverflow, err := scopeOverflowStore.LoadCloudflareWAFRulesets(context.Background())
		if err != nil {
			t.Fatalf("LoadCloudflareWAFRulesets(scope overflow) error = %v", err)
		}
		if !gotScopeOverflow.Truncated || len(gotScopeOverflow.Envelopes) != 1 {
			t.Fatalf("expected Truncated=true len=1 on scope overflow, got Truncated=%v len=%d", gotScopeOverflow.Truncated, len(gotScopeOverflow.Envelopes))
		}
	})
}
