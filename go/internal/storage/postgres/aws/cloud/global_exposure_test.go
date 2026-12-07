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
	"sync"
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
		if _, err := (&RelationshipTargetStore{}).LoadGlobalExposureTargets(context.Background(), "123456789012", ""); err == nil {
			t.Fatal("expected error with nil DB")
		}
		if _, err := (&RelationshipTargetStore{DB: &globalExposureQueryStub{}}).LoadGlobalExposureTargets(context.Background(), "bad:acct", ""); err == nil {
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
		got, err := (&RelationshipTargetStore{DB: stub}).LoadGlobalExposureTargets(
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
			if _, err := (&RelationshipTargetStore{DB: gotErr}).LoadGlobalExposureTargets(context.Background(), "123456789012", ""); err == nil || !strings.Contains(err.Error(), "aws-global") {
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
		got, err := (&RelationshipTargetStore{DB: stub}).LoadGlobalExposureTargets(context.Background(), "123456789012", "")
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
		if _, err := (&RelationshipTargetStore{}).LoadCloudflareWAFRulesets(context.Background()); err == nil {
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
		got, err := (&RelationshipTargetStore{DB: stub}).LoadCloudflareWAFRulesets(context.Background())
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
		if _, err := (&RelationshipTargetStore{DB: errScopeStub}).LoadCloudflareWAFRulesets(context.Background()); err == nil {
			t.Fatal("expected SQL error from active Cloudflare scope query")
		}
		errStub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFErr:    fmt.Errorf("pg timeout"),
		}
		if _, err := (&RelationshipTargetStore{DB: errStub}).LoadCloudflareWAFRulesets(context.Background()); err == nil {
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

type concurrentCloudflareQueryStub struct {
	mu    sync.Mutex
	stub  *globalExposureQueryStub
	calls int
}

func (c *concurrentCloudflareQueryStub) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return c.stub.QueryContext(ctx, query, args...)
}

func TestRelationshipTargetStoreDefaultsAndCloudflareWAFCache(t *testing.T) {
	t.Parallel()

	t.Run("default limits match 100%-bound worst-case ceilings and 30s cache TTL", func(t *testing.T) {
		t.Parallel()
		if defaultGlobalExposureTargetLimit != 2000 {
			t.Fatalf("defaultGlobalExposureTargetLimit = %d, want 2000", defaultGlobalExposureTargetLimit)
		}
		if defaultCloudflareScopeLimit != 100 {
			t.Fatalf("defaultCloudflareScopeLimit = %d, want 100", defaultCloudflareScopeLimit)
		}
		if defaultCloudflareWAFRulesetLimit != 2000 {
			t.Fatalf("defaultCloudflareWAFRulesetLimit = %d, want 2000", defaultCloudflareWAFRulesetLimit)
		}
		if defaultCloudflareWAFCacheTTL != 30*time.Second {
			t.Fatalf("defaultCloudflareWAFCacheTTL = %s, want 30s", defaultCloudflareWAFCacheTTL)
		}
	})

	t.Run("caches within default 30s TTL, returns defensive copy, and expires at TTL boundary", func(t *testing.T) {
		t.Parallel()
		current := time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC)
		stub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFRows: [][]any{
				fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "edge.example.com"),
			},
		}
		store := &RelationshipTargetStore{
			DB:  stub,
			now: func() time.Time { return current },
		}

		res1, err := store.LoadCloudflareWAFRulesets(context.Background())
		if err != nil {
			t.Fatalf("call 1 error = %v", err)
		}
		if len(stub.calls) != 2 || len(res1.Envelopes) != 1 || res1.Truncated {
			t.Fatalf("call 1 calls=%d len=%d truncated=%v, want calls=2 len=1 truncated=false", len(stub.calls), len(res1.Envelopes), res1.Truncated)
		}
		// Mutate returned slice and payload to verify defensive copy isolation.
		res1.Envelopes[0].FactID = "mutated"
		res1.Envelopes[0].Payload["zone_name"] = "mutated.example.com"
		res1.Envelopes = nil

		current = current.Add(15 * time.Second)
		res2, err := store.LoadCloudflareWAFRulesets(context.Background())
		if err != nil {
			t.Fatalf("call 2 error = %v", err)
		}
		if len(stub.calls) != 2 {
			t.Fatalf("call 2 within TTL hit DB: calls=%d, want 2", len(stub.calls))
		}
		if len(res2.Envelopes) != 1 || res2.Envelopes[0].FactID != "fact-cf-1" || res2.Envelopes[0].Payload["zone_name"] != "edge.example.com" {
			t.Fatalf("call 2 cache corrupted by caller mutation: %+v", res2)
		}

		current = current.Add(14 * time.Second) // 29s total elapsed (< 30s)
		if _, err := store.LoadCloudflareWAFRulesets(context.Background()); err != nil {
			t.Fatalf("call 3 error = %v", err)
		}
		if len(stub.calls) != 2 {
			t.Fatalf("call 3 at 29s (< 30s) hit DB: calls=%d, want 2", len(stub.calls))
		}

		// Advance to exact 30s boundary -> cache expires and refreshes.
		current = current.Add(1 * time.Second)
		stub.cfWAFRows = [][]any{
			fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "refreshed.example.com"),
		}
		res4, err := store.LoadCloudflareWAFRulesets(context.Background())
		if err != nil {
			t.Fatalf("call 4 error = %v", err)
		}
		if len(stub.calls) != 4 {
			t.Fatalf("call 4 at 30s did not refresh cache: calls=%d, want 4", len(stub.calls))
		}
		if len(res4.Envelopes) != 1 || res4.Envelopes[0].Payload["zone_name"] != "refreshed.example.com" {
			t.Fatalf("call 4 got %+v, want refreshed.example.com", res4)
		}
	})

	t.Run("honors custom positive TTL, negative TTL bypass, custom limit bypass, empty results, truncation, ctx.Err, and errors", func(t *testing.T) {
		t.Parallel()
		current := time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC)
		stub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFRows:   [][]any{fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "edge.example.com")},
		}
		customTTLStore := &RelationshipTargetStore{
			DB:                    stub,
			CloudflareWAFCacheTTL: 5 * time.Second,
			now:                   func() time.Time { return current },
		}
		if _, err := customTTLStore.LoadCloudflareWAFRulesets(context.Background()); err != nil {
			t.Fatalf("customTTL call 1 error = %v", err)
		}
		current = current.Add(4 * time.Second)
		if _, err := customTTLStore.LoadCloudflareWAFRulesets(context.Background()); err != nil {
			t.Fatalf("customTTL call 2 error = %v", err)
		}
		if len(stub.calls) != 2 {
			t.Fatalf("customTTL 4s calls=%d, want 2", len(stub.calls))
		}
		current = current.Add(1 * time.Second)
		if _, err := customTTLStore.LoadCloudflareWAFRulesets(context.Background()); err != nil {
			t.Fatalf("customTTL call 3 error = %v", err)
		}
		if len(stub.calls) != 4 {
			t.Fatalf("customTTL 5s calls=%d, want 4", len(stub.calls))
		}

		// Cancelled context must fail closed even on a warm cache hit.
		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := customTTLStore.LoadCloudflareWAFRulesets(cancelledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled ctx error = %v, want context.Canceled", err)
		}
		if len(stub.calls) != 4 {
			t.Fatalf("cancelled ctx unexpectedly queried DB: calls=%d, want 4", len(stub.calls))
		}

		// Negative TTL disables cache completely.
		disabledStub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFRows:   [][]any{fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "edge.example.com")},
		}
		disabledStore := &RelationshipTargetStore{
			DB:                    disabledStub,
			CloudflareWAFCacheTTL: -1,
			now:                   func() time.Time { return current },
		}
		for i := 0; i < 2; i++ {
			if _, err := disabledStore.LoadCloudflareWAFRulesets(context.Background()); err != nil {
				t.Fatalf("disabled call %d error = %v", i+1, err)
			}
		}
		if len(disabledStub.calls) != 4 {
			t.Fatalf("disabled cache calls=%d, want 4", len(disabledStub.calls))
		}

		// Custom CloudflareScopeLimit or CloudflareWAFRulesetLimit bypasses cache.
		scopeLimitStub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFRows:   [][]any{fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "edge.example.com")},
		}
		scopeLimitStore := &RelationshipTargetStore{
			DB:                   scopeLimitStub,
			CloudflareScopeLimit: 10,
			now:                  func() time.Time { return current },
		}
		for i := 0; i < 2; i++ {
			if _, err := scopeLimitStore.LoadCloudflareWAFRulesets(context.Background()); err != nil {
				t.Fatalf("custom scope limit call %d error = %v", i+1, err)
			}
		}
		if len(scopeLimitStub.calls) != 4 {
			t.Fatalf("custom scope limit calls=%d, want 4", len(scopeLimitStub.calls))
		}

		rulesetLimitStub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFRows:   [][]any{fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "edge.example.com")},
		}
		rulesetLimitStore := &RelationshipTargetStore{
			DB:                        rulesetLimitStub,
			CloudflareWAFRulesetLimit: 10,
			now:                       func() time.Time { return current },
		}
		for i := 0; i < 2; i++ {
			if _, err := rulesetLimitStore.LoadCloudflareWAFRulesets(context.Background()); err != nil {
				t.Fatalf("custom ruleset limit call %d error = %v", i+1, err)
			}
		}
		if len(rulesetLimitStub.calls) != 4 {
			t.Fatalf("custom ruleset limit calls=%d, want 4", len(rulesetLimitStub.calls))
		}

		// Empty active Cloudflare scopes are also cached within TTL.
		emptyStub := &globalExposureQueryStub{}
		emptyStore := &RelationshipTargetStore{
			DB:  emptyStub,
			now: func() time.Time { return current },
		}
		for i := 0; i < 2; i++ {
			res, err := emptyStore.LoadCloudflareWAFRulesets(context.Background())
			if err != nil || len(res.Envelopes) != 0 || res.Truncated {
				t.Fatalf("empty call %d got (%+v, %v), want empty non-truncated", i+1, res, err)
			}
		}
		if len(emptyStub.calls) != 1 {
			t.Fatalf("empty cache calls=%d, want 1", len(emptyStub.calls))
		}

		// Default-limit truncation flag (Truncated=true) is preserved across cache hits.
		truncScopes := make([][]any, defaultCloudflareScopeLimit+1)
		for i := range truncScopes {
			truncScopes[i] = []any{fmt.Sprintf("cloudflare:cf-acc-%03d", i+1), fmt.Sprintf("gen-%d", i+1)}
		}
		truncStub := &globalExposureQueryStub{
			cfScopeRows: truncScopes,
			cfWAFRows:   [][]any{fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-001", "gen-1", "edge.example.com")},
		}
		truncStore := &RelationshipTargetStore{
			DB:  truncStub,
			now: func() time.Time { return current },
		}
		tRes1, err := truncStore.LoadCloudflareWAFRulesets(context.Background())
		if err != nil || !tRes1.Truncated || len(tRes1.Envelopes) != 1 {
			t.Fatalf("trunc call 1 got (%+v, %v), want Truncated=true len=1", tRes1, err)
		}
		tRes2, err := truncStore.LoadCloudflareWAFRulesets(context.Background())
		if err != nil || !tRes2.Truncated || len(tRes2.Envelopes) != 1 {
			t.Fatalf("trunc call 2 got (%+v, %v), want cached Truncated=true len=1", tRes2, err)
		}
		if len(truncStub.calls) != 2 {
			t.Fatalf("trunc cache calls=%d, want 2", len(truncStub.calls))
		}

		// Errors are never cached; subsequent call succeeds and then populates cache.
		errStub := &globalExposureQueryStub{
			cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
			cfWAFRows:   [][]any{fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "recovered.example.com")},
			cfWAFErr:    errors.New("transient pg error"),
		}
		errStore := &RelationshipTargetStore{
			DB:  errStub,
			now: func() time.Time { return current },
		}
		if _, err := errStore.LoadCloudflareWAFRulesets(context.Background()); err == nil {
			t.Fatal("expected SQL error on first call")
		}
		errStub.cfWAFErr = nil
		rec1, err := errStore.LoadCloudflareWAFRulesets(context.Background())
		if err != nil || len(rec1.Envelopes) != 1 {
			t.Fatalf("recovery call got (%+v, %v), want 1 envelope", rec1, err)
		}
		rec2, err := errStore.LoadCloudflareWAFRulesets(context.Background())
		if err != nil || len(rec2.Envelopes) != 1 {
			t.Fatalf("post-recovery cached call got (%+v, %v), want 1 envelope", rec2, err)
		}
		if len(errStub.calls) != 4 {
			t.Fatalf("recovery cache calls=%d, want 4 (2 from failed attempt + 2 from recovery, 0 from cached hit)", len(errStub.calls))
		}
	})

	t.Run("concurrent readers and TTL refresh are race-free", func(t *testing.T) {
		t.Parallel()
		var clockMu sync.Mutex
		current := time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC)
		stub := &concurrentCloudflareQueryStub{
			stub: &globalExposureQueryStub{
				cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
				cfWAFRows:   [][]any{fakeCloudflareWAFFactRow(t, "cloudflare:cf-acc-1", "gen-1", "edge.example.com")},
			},
		}
		store := &RelationshipTargetStore{
			DB: stub,
			now: func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return current
			},
		}

		var wg sync.WaitGroup
		errs := make(chan error, 64)
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 8; i++ {
					res, err := store.LoadCloudflareWAFRulesets(context.Background())
					if err != nil {
						errs <- err
						return
					}
					if len(res.Envelopes) != 1 {
						errs <- fmt.Errorf("got %d envelopes, want 1", len(res.Envelopes))
						return
					}
					// Mutate caller's result copy concurrently to stress defensive copy isolation.
					res.Envelopes[0].Payload["zone_name"] = "caller-mutated"
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent cache read error: %v", err)
		}
	})
}
