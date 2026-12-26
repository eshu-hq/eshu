// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingQueryer struct {
	queries []string
	args    [][]any
	step    int
	stepRow []db.Rows
	rows    db.Rows
	err     error
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	idx := q.step
	q.step++
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if q.err != nil {
		return nil, q.err
	}
	if idx < len(q.stepRow) && q.stepRow[idx] != nil {
		return q.stepRow[idx], nil
	}
	if q.rows != nil {
		return q.rows, nil
	}
	return &stubRows{}, nil
}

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
			// database/sql copies a []byte column (jsonb) into a string destination.
			if b, ok := row[i].([]byte); ok {
				*d = string(b)
				continue
			}
			*d = row[i].(string)
		case *[]byte:
			*d = row[i].([]byte)
		case *time.Time:
			*d = row[i].(time.Time)
		default:
			return errors.New("unsupported stub scan destination")
		}
	}
	return nil
}

func (r *stubRows) Err() error   { return nil }
func (r *stubRows) Close() error { return nil }

func TestOriginCandidateStoreRequiresDatabase(t *testing.T) {
	t.Parallel()

	var nilStore *OriginCandidateStore
	if _, err := nilStore.LoadOriginCandidates(context.Background()); err == nil {
		t.Fatal("nil OriginCandidateStore must error")
	}

	emptyStore := &OriginCandidateStore{}
	if _, err := emptyStore.LoadOriginCandidates(context.Background()); err == nil {
		t.Fatal("OriginCandidateStore with nil DB must error")
	}
}

func TestOriginCandidateStoreLoadsActiveOriginAndSecurityCandidates(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	q := &recordingQueryer{
		stepRow: []db.Rows{
			&stubRows{
				data: [][]any{
					{"2|aws:111122223333:us-east-1:elbv2=gen-aws-1@2026-12-07T12:00:00.000000Z/2026-12-07T12:00:00.000000Z"},
				},
			},
			&stubRows{
				data: [][]any{
					{
						"fact-alb-1",
						"aws:111122223333:us-east-1:elbv2",
						"gen-aws-1",
						"aws_resource",
						[]byte(`{"resource_type":"aws_elbv2_load_balancer","arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","resource_id":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","attributes":{"dns_name":"app.us-east-1.elb.amazonaws.com","security_groups":["sg-web-1"]}}`),
						observed,
					},
					{
						"fact-gcp-1",
						"gcp:demo-project:global:compute",
						"gen-gcp-1",
						"gcp_cloud_resource",
						[]byte(`{"asset_type":"compute.googleapis.com/ForwardingRule"}`),
						observed.Add(time.Minute),
					},
				},
			},
			&stubRows{
				data: [][]any{
					{
						"fact-listener-1",
						"aws:111122223333:us-east-1:elbv2",
						"gen-aws-1",
						"aws_resource",
						[]byte(`{"resource_type":"aws_elbv2_listener","arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/web/1/443","resource_id":"arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/web/1/443","attributes":{"load_balancer_arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","port":443}}`),
						observed,
					},
					{
						"fact-sgr-1",
						"aws:111122223333:us-east-1:ec2",
						"gen-ec2-1",
						"aws_security_group_rule",
						[]byte(`{"group_id":"sg-web-1","direction":"ingress","source_kind":"cidr_ipv4","source_value":"0.0.0.0/0","is_internet":true}`),
						observed,
					},
				},
			},
			&stubRows{
				data: [][]any{
					{
						"fact-rule-1",
						"aws:111122223333:us-east-1:elbv2",
						"gen-aws-1",
						"aws_resource",
						[]byte(`{"resource_type":"aws_elbv2_rule","attributes":{"listener_arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/web/1/443","priority":"1"}}`),
						observed,
					},
				},
			},
		},
	}

	store := NewOriginCandidateStore(q)
	result, err := store.LoadOriginCandidates(context.Background())
	if err != nil {
		t.Fatalf("LoadOriginCandidates() error = %v", err)
	}
	if result.Truncated {
		t.Fatal("unexpected Truncated=true on small result")
	}
	candidates := slices.Collect(result.Facts.All())
	if len(candidates) != 5 {
		t.Fatalf("len(candidates) = %d, want 5", len(candidates))
	}
	if candidates[0].FactID != "fact-alb-1" || candidates[0].FactKind != "aws_resource" {
		t.Fatalf("unexpected first candidate: %+v", candidates[0])
	}
	if candidates[1].FactID != "fact-gcp-1" || candidates[1].FactKind != "gcp_cloud_resource" {
		t.Fatalf("unexpected second candidate: %+v", candidates[1])
	}

	if len(q.queries) != 4 {
		t.Fatalf("executed %d queries, want 4 (watermark + step 1 endpoints + step 2a listeners/SGs + step 2b rules)", len(q.queries))
	}
	watermarkSQL := q.queries[0]
	for _, wantClause := range []string{
		"s.status = 'active'",
		"g.status = 'active'",
		"graph_projection_phase_state",
		"aws_resource_materialization:",
		"gcp_resource_materialization:",
		"canonical_nodes_committed",
		"AS watermark",
	} {
		if !strings.Contains(watermarkSQL, wantClause) {
			t.Fatalf("watermark query missing clause %q:\n%s", wantClause, watermarkSQL)
		}
	}
	if strings.Contains(strings.ToLower(watermarkSQL), "md5(") {
		t.Fatalf("watermark query must not use md5() (FIPS sweep):\n%s", watermarkSQL)
	}
	sqlText := q.queries[1]
	for _, wantClause := range []string{
		"s.status = 'active'",
		"g.status = 'active'",
		"fr.is_tombstone = FALSE",
		"fr.fact_kind = 'aws_resource'",
		"fr.fact_kind = 'gcp_cloud_resource'",
		"graph_projection_phase_state",
		"aws_resource_materialization:",
		"gcp_resource_materialization:",
		"canonical_nodes_committed",
		"LIMIT $3",
	} {
		if !strings.Contains(sqlText, wantClause) {
			t.Fatalf("step 1 query missing clause %q:\n%s", wantClause, sqlText)
		}
	}

	args := q.args[1]
	if len(args) != 3 {
		t.Fatalf("len(args) = %d, want 3", len(args))
	}
	awsTypes := args[0].(array.StringArray)
	if !containsString(awsTypes, "aws_elbv2_load_balancer") || !containsString(awsTypes, "aws_elb_load_balancer") || !containsString(awsTypes, "aws_cloudfront_distribution") || containsString(awsTypes, "aws_elbv2_rule") {
		t.Fatalf("step 1 aws endpoint resource types = %v, want only LB/CloudFront endpoint types", awsTypes)
	}
	gcpTypes := args[1].(array.StringArray)
	if !containsString(gcpTypes, "compute.googleapis.com/ForwardingRule") || !containsString(gcpTypes, "compute.googleapis.com/GlobalForwardingRule") || containsString(gcpTypes, "compute.googleapis.com/BackendService") {
		t.Fatalf("step 1 gcp asset types = %v, want bounded ForwardingRule/GlobalForwardingRule types", gcpTypes)
	}
	if gotLimit := args[2].(int); gotLimit != DefaultMaxOriginCandidateRows+1 {
		t.Fatalf("step 1 limit arg = %d, want %d (limit+1 truncation probe)", gotLimit, DefaultMaxOriginCandidateRows+1)
	}

	step2aSQL := q.queries[2]
	for _, wantClause := range []string{
		"aws_elbv2_listener",
		"fr.fact_kind = 'aws_security_group_rule'",
		"direction",
		"ingress",
		"aws_ec2_security_group_rule",
		"LOWER(COALESCE(fr.payload->'attributes'->>'is_egress', '')) <> 'true'",
		"LOWER(COALESCE(fr.payload->'attributes'->'attributes'->>'is_egress', '')) <> 'true'",
		"graph_projection_phase_state",
		"canonical_nodes_committed",
		"LIMIT $3",
	} {
		if !strings.Contains(step2aSQL, wantClause) {
			t.Fatalf("step 2a query missing clause %q:\n%s", wantClause, step2aSQL)
		}
	}
	if strings.Contains(step2aSQL, "::boolean") {
		t.Fatalf("step 2a query must avoid unsafe ::boolean cast on malformed is_egress text:\n%s", step2aSQL)
	}
	step2bSQL := q.queries[3]
	for _, wantClause := range []string{
		"aws_elbv2_rule",
		"graph_projection_phase_state",
		"canonical_nodes_committed",
		"LIMIT $2",
	} {
		if !strings.Contains(step2bSQL, wantClause) {
			t.Fatalf("step 2b query missing clause %q:\n%s", wantClause, step2bSQL)
		}
	}
}

func TestOriginCandidateStoreMarksTruncatedOnLimitOverflow(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	t.Run("step1_candidates_truncated", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{
			stepRow: []db.Rows{
				&stubRows{data: [][]any{{"1|aws:1:us-east-1:cloudfront=g1@2026-12-07T12:00:00.000000Z"}}},
				&stubRows{
					data: [][]any{
						{"f1", "aws:1:us-east-1:cloudfront", "g1", "aws_resource", []byte(`{"resource_type":"aws_cloudfront_distribution"}`), observed},
						{"f2", "aws:1:us-east-1:cloudfront", "g1", "aws_resource", []byte(`{"resource_type":"aws_cloudfront_distribution"}`), observed},
					},
				},
			},
		}
		store := NewOriginCandidateStore(q)
		store.MaxRows = 1
		res, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("LoadOriginCandidates() error = %v", err)
		}
		if !res.Truncated || !res.CandidatesTruncated || res.SecurityEvidenceTruncated {
			t.Fatalf("got Truncated=%v CandidatesTruncated=%v SecurityEvidenceTruncated=%v, want true/true/false",
				res.Truncated, res.CandidatesTruncated, res.SecurityEvidenceTruncated)
		}
		if res.Facts.Len() != 1 {
			t.Fatalf("res.Facts.Len() = %d, want capped at 1", res.Facts.Len())
		}
	})

	t.Run("step2_security_evidence_truncated", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{
			stepRow: []db.Rows{
				&stubRows{data: [][]any{{"1|aws:1:us-east-1:elbv2=g1@2026-12-07T12:00:00.000000Z"}}},
				&stubRows{
					data: [][]any{
						{"f-alb", "aws:1:us-east-1:elbv2", "g1", "aws_resource", []byte(`{"resource_type":"aws_elbv2_load_balancer","arn":"arn:aws:elasticloadbalancing:us-east-1:1:loadbalancer/app/a/1","attributes":{"security_groups":["sg-1"]}}`), observed},
					},
				},
				&stubRows{
					data: [][]any{
						{"f-sg1", "aws:1:us-east-1:ec2", "g1", "aws_security_group_rule", []byte(`{"group_id":"sg-1"}`), observed},
						{"f-sg2", "aws:1:us-east-1:ec2", "g1", "aws_security_group_rule", []byte(`{"group_id":"sg-1"}`), observed},
					},
				},
			},
		}
		store := NewOriginCandidateStore(q)
		store.MaxRows = 1
		res, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("LoadOriginCandidates() error = %v", err)
		}
		if !res.Truncated || res.CandidatesTruncated || !res.SecurityEvidenceTruncated {
			t.Fatalf("got Truncated=%v CandidatesTruncated=%v SecurityEvidenceTruncated=%v, want true/false/true",
				res.Truncated, res.CandidatesTruncated, res.SecurityEvidenceTruncated)
		}
	})
}

func TestOriginCandidateStorePropagatesQueryErrors(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("boom")
	store := NewOriginCandidateStore(&recordingQueryer{err: wantErr})
	_, err := store.LoadOriginCandidates(context.Background())
	if !errors.Is(err, wantErr) {
		t.Fatalf("LoadOriginCandidates() err = %v, want wrapped %v", err, wantErr)
	}
	// Errors must never populate cache.
	q2 := &recordingQueryer{
		err: wantErr,
	}
	store2 := NewOriginCandidateStore(q2)
	_, _ = store2.LoadOriginCandidates(context.Background())
	_, _ = store2.LoadOriginCandidates(context.Background())
	if len(q2.queries) != 2 {
		t.Fatalf("failed calls were cached: query count = %d, want 2", len(q2.queries))
	}
}

type blockingFirstQueryer struct {
	started    chan struct{}
	release    chan struct{}
	once       sync.Once
	mu         sync.Mutex
	calls      int
	payloadSeq atomic.Int64
}

func (q *blockingFirstQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "AS watermark") {
		return &stubRows{data: [][]any{{"1|aws:1:us-east-1:cloudfront=gen-1@2026-12-07T12:00:00.000000Z"}}}, nil
	}
	q.mu.Lock()
	q.calls++
	call := q.calls
	q.mu.Unlock()
	if call == 1 {
		q.once.Do(func() { close(q.started) })
		<-q.release
	}
	seq := q.payloadSeq.Add(1)
	observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	return &stubRows{
		data: [][]any{
			{
				"fact-cf-1",
				"aws:1:us-east-1:cloudfront",
				"gen-1",
				"aws_resource",
				[]byte(`{"resource_type":"aws_cloudfront_distribution","seq":` + strconv.FormatInt(seq, 10) + `}`),
				observed,
			},
		},
	}, nil
}

func TestOriginCandidateStoreShortTTLCache(t *testing.T) {
	t.Parallel()

	t.Run("default_30s_ttl_hits_then_refreshes_and_isolates_payloads", func(t *testing.T) {
		t.Parallel()
		observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
		current := observed
		var mu sync.Mutex
		payloadBytes := []byte(`{"resource_type":"aws_cloudfront_distribution","tag":"v1"}`)
		calls := 0
		watermarkCalls := 0
		stubQ := &queryDispatchStub{
			fn: func(query string) db.Rows {
				mu.Lock()
				defer mu.Unlock()
				if strings.Contains(query, "AS watermark") {
					watermarkCalls++
					return &stubRows{data: [][]any{{"1|aws:1:us-east-1:cloudfront=g-1@2026-12-07T12:00:00.000000Z"}}}
				}
				calls++
				return &stubRows{
					data: [][]any{
						{"f-1", "aws:1:us-east-1:cloudfront", "g-1", "aws_resource", append([]byte(nil), payloadBytes...), observed},
					},
				}
			},
		}
		store := NewOriginCandidateStore(stubQ)
		if store.CacheTTL != DefaultOriginCandidateCacheTTL {
			t.Fatalf("NewOriginCandidateStore().CacheTTL = %s, want %s", store.CacheTTL, DefaultOriginCandidateCacheTTL)
		}
		store.now = func() time.Time { return current }

		res1, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("call 1 error = %v", err)
		}
		if res1.Facts.Len() != 1 || calls != 1 || watermarkCalls != 1 {
			t.Fatalf("call 1 facts=%d calls=%d watermarkCalls=%d, want 1/1/1", res1.Facts.Len(), calls, watermarkCalls)
		}

		// Callers only get copies: mutating them cannot reach the cached snapshot.
		mine := slices.Collect(res1.Facts.All())
		mine[0].Payload = "X"
		mine[0].FactID = "mutated"
		res1.Facts = NewOriginCandidateFacts()

		current = current.Add(29 * time.Second)
		mu.Lock()
		payloadBytes = []byte(`{"resource_type":"aws_cloudfront_distribution","tag":"v2"}`)
		mu.Unlock()
		res2, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("call 2 error = %v", err)
		}
		if calls != 1 || watermarkCalls != 2 {
			t.Fatalf("call 2 within 30s with unchanged watermark: calls=%d watermarkCalls=%d, want 1/2", calls, watermarkCalls)
		}
		second := slices.Collect(res2.Facts.All())
		if second[0].FactID != "f-1" || second[0].Payload[0] != '{' {
			t.Fatalf("caller mutation leaked into cache: %+v", second[0])
		}

		// Exact 30s boundary expires and reloads v2 even with unchanged watermark.
		current = current.Add(1 * time.Second)
		res3, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("call 3 error = %v", err)
		}
		third := slices.Collect(res3.Facts.All())
		if calls != 2 || !strings.Contains(third[0].Payload, `"v2"`) {
			t.Fatalf("call 3 at 30s boundary failed to refresh: calls=%d payload=%s", calls, third[0].Payload)
		}
	})

	t.Run("watermark_change_invalidates_cache_within_ttl_without_manual_invalidation", func(t *testing.T) {
		t.Parallel()
		observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
		current := observed
		var mu sync.Mutex
		watermark := "0|"
		endpointFactID := ""
		endpointQueries := 0
		stubQ := &queryDispatchStub{
			fn: func(query string) db.Rows {
				mu.Lock()
				defer mu.Unlock()
				if strings.Contains(query, "AS watermark") {
					return &stubRows{data: [][]any{{watermark}}}
				}
				endpointQueries++
				if endpointFactID == "" {
					return &stubRows{}
				}
				return &stubRows{
					data: [][]any{
						{endpointFactID, "aws:1:us-east-1:cloudfront", "gen-1", "aws_resource", []byte(`{"resource_type":"aws_cloudfront_distribution"}`), observed},
					},
				}
			},
		}
		store := NewOriginCandidateStore(stubQ)
		store.now = func() time.Time { return current }

		// T=0s: empty snapshot cached.
		res1, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("call 1 error = %v", err)
		}
		if res1.Facts.Len() != 0 {
			t.Fatalf("call 1 len(Facts) = %d, want 0", res1.Facts.Len())
		}

		// T=2s: AWS commits on another pod; NO InvalidateCache() is called.
		current = current.Add(2 * time.Second)
		mu.Lock()
		watermark = "1|aws:1:us-east-1:cloudfront=gen-1@2026-12-07T12:00:02.000000Z"
		endpointFactID = "f-aws-committed-at-2s"
		mu.Unlock()

		// T=3s: Cloudflare wakes up and must observe the committed AWS origin immediately.
		current = current.Add(1 * time.Second)
		res2, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("call 2 error = %v", err)
		}
		second := slices.Collect(res2.Facts.All())
		if len(second) != 1 || second[0].FactID != "f-aws-committed-at-2s" {
			t.Fatalf("stale cache returned after cross-scope commit without InvalidateCache: got %+v", second)
		}
		if endpointQueries != 2 {
			t.Fatalf("endpointQueries = %d, want 2", endpointQueries)
		}

		// T=4s: Watermark unchanged -> steady-state cache hit (endpointQueries stays 2).
		current = current.Add(1 * time.Second)
		res3, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("call 3 error = %v", err)
		}
		third := slices.Collect(res3.Facts.All())
		if len(third) != 1 || third[0].FactID != "f-aws-committed-at-2s" || endpointQueries != 2 {
			t.Fatalf("steady-state watermark hit failed: facts=%+v endpointQueries=%d", third, endpointQueries)
		}

		// Empty watermark result must fail closed instead of silently returning stale cache.
		emptyWMStore := NewOriginCandidateStore(&queryDispatchStub{
			fn: func(_ string) db.Rows { return &stubRows{} },
		})
		if _, err := emptyWMStore.LoadOriginCandidates(context.Background()); err == nil {
			t.Fatal("empty watermark row must return an error")
		}
	})

	t.Run("custom_ttl_negative_bypass_limit_keying_invalidation_and_canceled_ctx", func(t *testing.T) {
		t.Parallel()
		observed := time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)
		current := observed
		calls := 0
		watermarkCalls := 0
		stubQ := &queryDispatchStub{
			fn: func(query string) db.Rows {
				if strings.Contains(query, "AS watermark") {
					watermarkCalls++
					return &stubRows{data: [][]any{{"1|aws:1:us-east-1:cloudfront=g-1@2026-12-07T13:00:00.000000Z"}}}
				}
				calls++
				return &stubRows{
					data: [][]any{
						{"f-cf", "aws:1:us-east-1:cloudfront", "g-1", "aws_resource", []byte(`{"resource_type":"aws_cloudfront_distribution"}`), observed},
					},
				}
			},
		}
		// Zero CacheTTL struct literal defaults to DefaultOriginCandidateCacheTTL, custom 5s overrides.
		store := &OriginCandidateStore{
			DB:       stubQ,
			CacheTTL: 5 * time.Second,
			now:      func() time.Time { return current },
		}
		if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
			t.Fatalf("call 1 error = %v", err)
		}
		current = current.Add(4 * time.Second)
		if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
			t.Fatalf("call 2 error = %v", err)
		}
		if calls != 1 {
			t.Fatalf("4s cache hit check: calls=%d, want 1", calls)
		}

		// Distinct MaxRows must use separate cache keys, never returning stale limit snapshots.
		store.MaxRows = 1
		if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
			t.Fatalf("distinct MaxRows=1 error = %v", err)
		}
		if calls != 2 {
			t.Fatalf("distinct MaxRows=1 shared MaxRows=Default cache: calls=%d, want 2", calls)
		}

		// InvalidateCache forces immediate miss even within TTL.
		store.InvalidateCache()
		if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
			t.Fatalf("post-InvalidateCache error = %v", err)
		}
		if calls != 3 {
			t.Fatalf("post-InvalidateCache did not requery DB: calls=%d, want 3", calls)
		}

		// Canceled context must fail closed BEFORE reading cache or querying DB.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := store.LoadOriginCandidates(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
		}
		if calls != 3 {
			t.Fatalf("canceled ctx queried DB: calls=%d, want 3", calls)
		}

		// CacheTTL < 0 bypasses cache AND skips the watermark query completely.
		watermarkBeforeBypass := watermarkCalls
		store.CacheTTL = -1
		for i := 0; i < 3; i++ {
			if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
				t.Fatalf("uncached iter %d error = %v", i, err)
			}
		}
		if calls != 6 || watermarkCalls != watermarkBeforeBypass {
			t.Fatalf("CacheTTL=-1 calls=%d watermarkCalls=%d, want 6/%d", calls, watermarkCalls, watermarkBeforeBypass)
		}
	})

	t.Run("invalidate_blocks_inflight_store_and_concurrent_access_is_race_clean", func(t *testing.T) {
		t.Parallel()
		bq := &blockingFirstQueryer{
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		store := NewOriginCandidateStore(bq)
		errCh := make(chan error, 1)
		go func() {
			_, err := store.LoadOriginCandidates(context.Background())
			errCh <- err
		}()
		<-bq.started
		store.InvalidateCache()
		close(bq.release)
		if err := <-errCh; err != nil {
			t.Fatalf("inflight load error = %v", err)
		}

		// Because InvalidateCache ran while call 1 was in flight, call 2 must query fresh.
		if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
			t.Fatalf("post-inflight-invalidation call error = %v", err)
		}
		bq.mu.Lock()
		gotCalls := bq.calls
		bq.mu.Unlock()
		if gotCalls != 2 {
			t.Fatalf("inflight call repopulated invalidated cache: calls=%d, want 2", gotCalls)
		}

		// Exercise concurrent readers + invalidation under -race.
		var wg sync.WaitGroup
		for w := 0; w < 8; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 10; i++ {
					res, err := store.LoadOriginCandidates(context.Background())
					if err != nil {
						t.Errorf("concurrent reader %d error = %v", worker, err)
						return
					}
					if mine := slices.Collect(res.Facts.All()); len(mine) > 0 {
						mine[0].Payload = "Z"
					}
					if worker == 0 && i%3 == 0 {
						store.InvalidateCache()
					}
				}
			}(w)
		}
		wg.Wait()
	})
}

type queryDispatchStub struct {
	fn func(query string) db.Rows
}

func (q *queryDispatchStub) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return q.fn(query), nil
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func TestOriginCandidateStoreRejectsMalformedAWSResourcePayload(t *testing.T) {
	t.Parallel()
	observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	t.Run("malformed endpoint payload", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{
			stepRow: []db.Rows{
				&stubRows{
					data: [][]any{
						{
							"fact-bad-alb",
							"aws:111122223333:us-east-1:elbv2",
							"gen-aws-1",
							"aws_resource",
							[]byte(`{"resource_type":`),
							observed,
						},
					},
				},
			},
		}
		store := &OriginCandidateStore{DB: q, CacheTTL: -1}
		_, err := store.LoadOriginCandidates(context.Background())
		if err == nil {
			t.Fatal("LoadOriginCandidates() error = nil, want wrapped JSON syntax error")
		}
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) {
			t.Fatalf("LoadOriginCandidates() error = %v, want *json.SyntaxError", err)
		}
	})

	t.Run("malformed attached listener payload", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{
			stepRow: []db.Rows{
				&stubRows{
					data: [][]any{
						{
							"fact-alb-1",
							"aws:111122223333:us-east-1:elbv2",
							"gen-aws-1",
							"aws_resource",
							[]byte(`{"resource_type":"aws_elbv2_load_balancer","arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","resource_id":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","attributes":{"security_groups":["sg-web-1"]}}`),
							observed,
						},
					},
				},
				&stubRows{
					data: [][]any{
						{
							"fact-bad-listener",
							"aws:111122223333:us-east-1:elbv2",
							"gen-aws-1",
							"aws_resource",
							[]byte(`{not-json`),
							observed,
						},
					},
				},
			},
		}
		store := &OriginCandidateStore{DB: q, CacheTTL: -1}
		_, err := store.LoadOriginCandidates(context.Background())
		if err == nil {
			t.Fatal("LoadOriginCandidates() error = nil, want wrapped JSON syntax error")
		}
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) {
			t.Fatalf("LoadOriginCandidates() error = %v, want *json.SyntaxError", err)
		}
	})
}
