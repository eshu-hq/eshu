// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DefaultMaxOriginCandidateRows caps how many rows each targeted origin or
// security/listener query loads before failing closed with Truncated=true.
const DefaultMaxOriginCandidateRows = 50000

// DefaultOriginCandidateCacheTTL caches committed origin-candidate snapshots
// across repeated cross-scope AWS/GCP producer wakes within 30 seconds.
const DefaultOriginCandidateCacheTTL = 30 * time.Second

const maxOriginCandidateCacheLimits = 16

var awsOriginEndpointResourceTypes = []string{
	"aws_elbv2_load_balancer",
	"aws_elb_load_balancer",
	"aws_cloudfront_distribution",
}

var gcpOriginAssetTypes = []string{
	"compute.googleapis.com/ForwardingRule",
	"compute.googleapis.com/GlobalForwardingRule",
}

type originCandidateCacheEntry struct {
	loadedAt  time.Time
	watermark string
	result    OriginCandidateSet
}

type originCandidateCache struct {
	mu           sync.Mutex
	invalidation uint64
	entries      map[int]originCandidateCacheEntry
}

// OriginCandidateStore reads active-generation AWS and GCP origin candidate
// facts from Postgres whose canonical CloudResource nodes are committed.
type OriginCandidateStore struct {
	DB       db.Queryer
	MaxRows  int
	CacheTTL time.Duration

	now   func() time.Time
	cache originCandidateCache
}

// NewOriginCandidateStore returns an OriginCandidateStore backed by queryer
// with DefaultMaxOriginCandidateRows and DefaultOriginCandidateCacheTTL (30s).
func NewOriginCandidateStore(queryer db.Queryer) *OriginCandidateStore {
	return &OriginCandidateStore{
		DB:       queryer,
		MaxRows:  DefaultMaxOriginCandidateRows,
		CacheTTL: DefaultOriginCandidateCacheTTL,
	}
}

// InvalidateCache clears all cached origin-candidate snapshots immediately and
// prevents any in-flight load started before invalidation from populating the cache.
func (s *OriginCandidateStore) InvalidateCache() {
	if s == nil {
		return
	}
	s.cache.mu.Lock()
	s.cache.invalidation++
	clear(s.cache.entries)
	s.cache.mu.Unlock()
}

func (s *OriginCandidateStore) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *OriginCandidateStore) effectiveCacheTTL() (time.Duration, bool) {
	if s.CacheTTL < 0 {
		return 0, false
	}
	if s.CacheTTL > 0 {
		return s.CacheTTL, true
	}
	return DefaultOriginCandidateCacheTTL, true
}

func (s *OriginCandidateStore) loadCachedOriginCandidates(
	limit int,
	ttl time.Duration,
	now time.Time,
	watermark string,
) (OriginCandidateSet, uint64, bool) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()

	invGen := s.cache.invalidation
	if s.cache.entries == nil {
		return OriginCandidateSet{}, invGen, false
	}
	entry, ok := s.cache.entries[limit]
	if !ok {
		return OriginCandidateSet{}, invGen, false
	}
	elapsed := now.Sub(entry.loadedAt)
	if elapsed < 0 || elapsed >= ttl || entry.watermark != watermark {
		delete(s.cache.entries, limit)
		return OriginCandidateSet{}, invGen, false
	}
	return entry.result, invGen, true
}

func (s *OriginCandidateStore) storeCachedOriginCandidates(
	limit int,
	ttl time.Duration,
	startInvalidation uint64,
	startedAt time.Time,
	watermark string,
	res OriginCandidateSet,
) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()

	if s.cache.invalidation != startInvalidation {
		return
	}
	if s.cache.entries == nil {
		s.cache.entries = make(map[int]originCandidateCacheEntry, 4)
	}
	if existing, ok := s.cache.entries[limit]; ok && startedAt.Before(existing.loadedAt) {
		return
	}
	if _, exists := s.cache.entries[limit]; !exists && len(s.cache.entries) >= maxOriginCandidateCacheLimits {
		for k, e := range s.cache.entries {
			age := startedAt.Sub(e.loadedAt)
			if age < 0 || age >= ttl {
				delete(s.cache.entries, k)
			}
		}
		if len(s.cache.entries) >= maxOriginCandidateCacheLimits {
			clear(s.cache.entries)
		}
	}
	s.cache.entries[limit] = originCandidateCacheEntry{
		loadedAt:  startedAt,
		watermark: watermark,
		result:    res,
	}
}

func (s *OriginCandidateStore) loadOriginCandidateWatermark(ctx context.Context) (string, error) {
	rows, err := s.DB.QueryContext(
		db.WithQuerySummary(ctx, "cloudflare.load_origin_candidates_watermark"),
		loadOriginCandidateWatermarkSQL,
	)
	if err != nil {
		return "", fmt.Errorf("load active cloudflare origin candidate watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate cloudflare origin candidate watermark: %w", err)
		}
		return "", fmt.Errorf("load active cloudflare origin candidate watermark: empty result")
	}
	var watermark string
	if err := rows.Scan(&watermark); err != nil {
		return "", fmt.Errorf("scan cloudflare origin candidate watermark: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate cloudflare origin candidate watermark: %w", err)
	}
	return watermark, nil
}

// LoadOriginCandidates loads active-generation AWS (ALB/ELB/CloudFront) and
// GCP forwarding-rule origins whose canonical nodes are committed in
// graph_projection_phase_state, followed by targeted listeners, ingress-only
// security-group rules, and ALB rules attached to those matched load balancers.
// Results are cached per effective MaxRows limit for CacheTTL (default 30s;
// set CacheTTL < 0 to bypass caching). A hit returns the cached immutable
// snapshot without copying it, and is validated before every use against a
// lightweight Postgres committed-origin watermark over ingestion_scopes,
// scope_generations, and graph_projection_phase_state so any cross-pod AWS/GCP
// commit, generation rollover, retirement, or phase re-commit invalidates
// immediately without waiting for TTL expiry.
// When any query overflows MaxRows (probed via LIMIT+1), Truncated is true so
// callers fail closed on bypass posture assertions instead of emitting a false
// safe state.
func (s *OriginCandidateStore) LoadOriginCandidates(ctx context.Context) (OriginCandidateSet, error) {
	if s == nil || s.DB == nil {
		return OriginCandidateSet{}, fmt.Errorf("cloudflare: origin candidate database is required")
	}
	if err := ctx.Err(); err != nil {
		return OriginCandidateSet{}, err
	}
	limit := s.MaxRows
	if limit <= 0 {
		limit = DefaultMaxOriginCandidateRows
	}
	ttl, cacheEnabled := s.effectiveCacheTTL()
	startedAt := s.currentTime()
	var (
		startWatermark    string
		startInvalidation uint64
	)
	if cacheEnabled {
		var err error
		startWatermark, err = s.loadOriginCandidateWatermark(ctx)
		if err != nil {
			return OriginCandidateSet{}, err
		}
		cached, invGen, hit := s.loadCachedOriginCandidates(limit, ttl, startedAt, startWatermark)
		if hit {
			return cached, nil
		}
		startInvalidation = invGen
	}

	out, err := s.loadOriginCandidatesUncached(ctx, limit)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	if cacheEnabled {
		s.storeCachedOriginCandidates(limit, ttl, startInvalidation, startedAt, startWatermark, out)
	}
	return out, nil
}

func (s *OriginCandidateStore) loadOriginCandidatesUncached(ctx context.Context, limit int) (OriginCandidateSet, error) {
	endpoints, step1Truncated, err := s.queryCandidateFacts(
		db.WithQuerySummary(ctx, "cloudflare.load_origin_candidates"),
		"load active cloudflare origin endpoints",
		loadOriginEndpointCandidatesSQL,
		limit,
		array.StringArray(awsOriginEndpointResourceTypes),
		array.StringArray(gcpOriginAssetTypes),
		limit+1,
	)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	out := OriginCandidateSet{
		Truncated:           step1Truncated,
		CandidatesTruncated: step1Truncated,
	}
	facts := endpoints
	// snapshot copies the rows into the immutable list the cache and callers share.
	snapshot := func() OriginCandidateSet {
		out.Facts = NewOriginCandidateFacts(facts...)
		return out
	}

	albIDs, sgIDs, err := extractMatchedLBKeysAndSGs(endpoints)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	if len(albIDs) == 0 && len(sgIDs) == 0 {
		return snapshot(), nil
	}

	attached, step2aTruncated, err := s.queryCandidateFacts(
		db.WithQuerySummary(ctx, "cloudflare.load_origin_listeners_and_sgs"),
		"load matched cloudflare origin listeners and ingress security rules",
		loadMatchedOriginListenersAndSGSQL,
		limit,
		array.StringArray(albIDs),
		array.StringArray(sgIDs),
		limit+1,
	)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	if step2aTruncated {
		out.SecurityEvidenceTruncated = true
		out.Truncated = true
	}
	facts = append(facts, attached...)

	listenerIDs, err := extractMatchedListenerARNs(attached)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	if len(listenerIDs) == 0 {
		return snapshot(), nil
	}

	rules, step2bTruncated, err := s.queryCandidateFacts(
		db.WithQuerySummary(ctx, "cloudflare.load_origin_listener_rules"),
		"load matched cloudflare ALB listener rules",
		loadMatchedALBListenerRulesSQL,
		limit,
		array.StringArray(listenerIDs),
		limit+1,
	)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	if step2bTruncated {
		out.SecurityEvidenceTruncated = true
		out.Truncated = true
	}
	facts = append(facts, rules...)
	return snapshot(), nil
}

func (s *OriginCandidateStore) queryCandidateFacts(
	ctx context.Context,
	opDesc string,
	query string,
	limit int,
	args ...any,
) ([]OriginCandidateFact, bool, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", opDesc, err)
	}
	defer func() { _ = rows.Close() }()

	var out []OriginCandidateFact
	for rows.Next() {
		var row OriginCandidateFact
		if err := rows.Scan(
			&row.FactID,
			&row.ScopeID,
			&row.GenerationID,
			&row.FactKind,
			&row.Payload,
			&row.ObservedAt,
		); err != nil {
			return nil, false, fmt.Errorf("scan cloudflare origin candidate row: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate cloudflare origin candidate rows: %w", err)
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

type awsLBAttributes struct {
	SecurityGroups   []string         `json:"security_groups"`
	SecurityGroupIDs []string         `json:"security_group_ids"`
	Nested           *awsLBAttributes `json:"attributes"`
}

type awsResourceKeyPayload struct {
	ResourceType string          `json:"resource_type"`
	ResourceID   string          `json:"resource_id"`
	ARN          string          `json:"arn"`
	Attributes   awsLBAttributes `json:"attributes"`
}

func extractMatchedLBKeysAndSGs(facts []OriginCandidateFact) (albIDs, sgIDs []string, err error) {
	albIDs = make([]string, 0)
	sgIDs = make([]string, 0)
	albSeen := make(map[string]struct{})
	sgSeen := make(map[string]struct{})

	for _, f := range facts {
		if f.FactKind != "aws_resource" {
			continue
		}
		var doc awsResourceKeyPayload
		if err := json.Unmarshal([]byte(f.Payload), &doc); err != nil {
			return nil, nil, fmt.Errorf("decode cloudflare origin aws_resource fact %q: %w", f.FactID, err)
		}
		switch doc.ResourceType {
		case "aws_elbv2_load_balancer":
			addCleanUnique(&albIDs, albSeen, doc.ARN, doc.ResourceID)
			collectAttrSGs(&sgIDs, sgSeen, &doc.Attributes)
		case "aws_elb_load_balancer":
			collectAttrSGs(&sgIDs, sgSeen, &doc.Attributes)
		}
	}
	slices.Sort(albIDs)
	slices.Sort(sgIDs)
	return albIDs, sgIDs, nil
}

func collectAttrSGs(dst *[]string, seen map[string]struct{}, attrs *awsLBAttributes) {
	if attrs == nil {
		return
	}
	addCleanUnique(dst, seen, attrs.SecurityGroups...)
	addCleanUnique(dst, seen, attrs.SecurityGroupIDs...)
	if attrs.Nested != nil {
		addCleanUnique(dst, seen, attrs.Nested.SecurityGroups...)
		addCleanUnique(dst, seen, attrs.Nested.SecurityGroupIDs...)
	}
}

func extractMatchedListenerARNs(facts []OriginCandidateFact) ([]string, error) {
	listenerIDs := make([]string, 0)
	seen := make(map[string]struct{})
	for _, f := range facts {
		if f.FactKind != "aws_resource" {
			continue
		}
		var doc awsResourceKeyPayload
		if err := json.Unmarshal([]byte(f.Payload), &doc); err != nil {
			return nil, fmt.Errorf("decode cloudflare listener aws_resource fact %q: %w", f.FactID, err)
		}
		if doc.ResourceType != "aws_elbv2_listener" {
			continue
		}
		addCleanUnique(&listenerIDs, seen, doc.ARN, doc.ResourceID)
	}
	slices.Sort(listenerIDs)
	return listenerIDs, nil
}

func addCleanUnique(dst *[]string, seen map[string]struct{}, values ...string) {
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		*dst = append(*dst, trimmed)
	}
}
