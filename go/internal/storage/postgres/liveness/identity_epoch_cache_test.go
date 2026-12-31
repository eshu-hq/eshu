// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// testInstruments creates a test-only telemetry.Instruments for cache tests.
func testInstruments() *telemetry.Instruments {
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider().Meter("identity-cache-test"))
	if err != nil {
		panic("telemetry.NewInstruments in test: " + err.Error())
	}
	return inst
}

// probeQueryRow returns a single-row fake response for the epoch probe:
// count, max(observed_at) (NULL on an empty set), active_fingerprint.
// fingerprint is a string (SHA-256 hex digest in production; tests use short
// literals for clarity).
func probeQueryRow(count int, maxObservedAt time.Time, fingerprint string) queueFakeRows {
	return queueFakeRows{
		rows: [][]any{{
			int64(count),
			sql.NullTime{Time: maxObservedAt, Valid: true},
			fingerprint,
		}},
	}
}

// isIdentityLoadQuery reports whether query is the streaming identity load
// or its OCI-only kubernetes-correlation derivation (#13184). Test doubles
// dispatch on it to tell load rows (16 fact columns) apart from epoch-probe
// rows (3 aggregate columns); the retired keyset page queries were recognized
// by their LIMIT, which the streaming queries no longer have.
func isIdentityLoadQuery(query string) bool {
	return query == listActiveContainerImageIdentityFactsQuery ||
		query == listActiveKubernetesCorrelationOCISourceFactsQuery
}

// newFactStoreWithCache creates a FactStore with a wired identity cache for testing.
func newFactStoreWithCache(database db.ExecQueryer, maxBytes int64) *testFactStore {
	cache, err := NewIdentityEpochCache(testInstruments(), maxBytes)
	if err != nil {
		panic("NewIdentityEpochCache in test: " + err.Error())
	}
	return &testFactStore{
		database:      database,
		identityCache: cache,
	}
}

func TestIdentityEpochCacheHit(t *testing.T) {
	t.Parallel()

	factRow := []any{
		"fact-1", "scope-1", "gen-1",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{}`),
	}

	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow}},
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
		},
	}

	store := newFactStoreWithCache(database, 0)

	loaded1, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("first ListActiveContainerImageIdentityFacts: %v", err)
	}
	if len(loaded1) != 1 {
		t.Fatalf("first call len = %d, want 1", len(loaded1))
	}

	loaded2, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("second ListActiveContainerImageIdentityFacts: %v", err)
	}
	if len(loaded2) != 1 {
		t.Fatalf("second call len = %d, want 1", len(loaded2))
	}

	var loadQueries int
	for _, q := range database.queries {
		if isIdentityLoadQuery(q.query) {
			loadQueries++
		}
	}
	if loadQueries != 1 {
		t.Fatalf("load queries = %d, want 1 (cache served second call)", loadQueries)
	}
}

func TestIdentityEpochCacheMissChangedCount(t *testing.T) {
	t.Parallel()

	factRow := []any{
		"fact-1", "scope-1", "gen-1",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{}`),
	}

	factRow2 := []any{
		"fact-2", "scope-2", "gen-2",
		"aws_image_reference", "stable-key-2", "1.0.0",
		"aws_cloud", int64(0), "reported", "aws",
		"source-key-2", "arn:aws:...", "rec-2",
		time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{}`),
	}

	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow}},
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			probeQueryRow(2, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow, factRow2}},
			probeQueryRow(2, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), ""),
		},
	}

	store := newFactStoreWithCache(database, 0)

	loaded1, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if len(loaded1) != 1 {
		t.Fatalf("first call len = %d, want 1", len(loaded1))
	}

	loaded2, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if len(loaded2) != 2 {
		t.Fatalf("second call len = %d, want 2 (epoch changed → reload)", len(loaded2))
	}

	var loadQueries int
	for _, q := range database.queries {
		if isIdentityLoadQuery(q.query) {
			loadQueries++
		}
	}
	if loadQueries != 2 {
		t.Fatalf("load queries = %d, want 2 (both calls loaded)", loadQueries)
	}
}

// TestIdentityEpochCacheConcurrentSingleflight and its supporting
// concurrentSingleflightQueryer fake live in
// identity_epoch_cache_concurrency_test.go, which groups the concurrency
// surface of this cache separately from the sequential-access tests below.

func TestIdentityEpochCacheCommitMidLoad(t *testing.T) {
	t.Parallel()

	factRow := []any{
		"fact-1", "scope-1", "gen-1",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{}`),
	}

	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// First call: probe, load, post-load probe sees a commit, so the
			// flight loads again from the moved epoch (#7805) and the second
			// load validates against a steady epoch and is cached.
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow}},
			probeQueryRow(2, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow, factRow}},
			probeQueryRow(2, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), ""),
			// Second call: probe matches the cached epoch.
			probeQueryRow(2, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), ""),
		},
	}

	// Non-beginner fallback path: fakeExecQueryer implements
	// ReadOnlyRepeatableReadBeginner, so wrap it in
	// execQueryerWithoutReadSnapshot to exercise the READ COMMITTED fallback's
	// mid-load commit detection and single-flight retry (#7805, #12035).
	store := newFactStoreWithCache(execQueryerWithoutReadSnapshot{ExecQueryer: database}, 0)

	loaded1, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if len(loaded1) != 2 {
		t.Fatalf("first call len = %d, want 2 (the torn first set is retried inside the flight)", len(loaded1))
	}

	loaded2, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if len(loaded2) != 2 {
		t.Fatalf("second call len = %d, want 2 (served from the cache the retry filled)", len(loaded2))
	}

	var loadQueries int
	for _, q := range database.queries {
		if isIdentityLoadQuery(q.query) {
			loadQueries++
		}
	}
	if loadQueries != 2 {
		t.Fatalf("load queries = %d, want 2 (first load discarded, retry cached)", loadQueries)
	}
}

func TestIdentityEpochCacheCapExceeded(t *testing.T) {
	t.Parallel()

	largePayload := make([]byte, 0, 5100)
	largePayload = append(largePayload, []byte(`{"data":"`)...)
	for i := 0; i < 5000; i++ {
		largePayload = append(largePayload, 'a')
	}
	largePayload = append(largePayload, []byte(`"}`)...)
	factRow := []any{
		"fact-1", "scope-1", "gen-1",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		largePayload,
	}

	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow}},
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow}},
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
		},
	}

	store := newFactStoreWithCache(database, 100)

	loaded1, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if len(loaded1) != 1 {
		t.Fatalf("first call len = %d, want 1", len(loaded1))
	}

	loaded2, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if len(loaded2) != 1 {
		t.Fatalf("second call len = %d, want 1", len(loaded2))
	}

	var loadQueries int
	for _, q := range database.queries {
		if isIdentityLoadQuery(q.query) {
			loadQueries++
		}
	}
	if loadQueries != 2 {
		t.Fatalf("load queries = %d, want 2 (cap exceeded → passthrough each time)", loadQueries)
	}
}

func TestIdentityEpochProbeFilterDrift(t *testing.T) {
	t.Parallel()

	probeFilter := extractIdentityFilter(probeIdentityEpochQuery)
	loadFilter := extractIdentityFilter(listActiveContainerImageIdentityFactsQuery)

	if probeFilter != loadFilter {
		t.Fatalf("probe filter != load filter:\nprobe: %s\nload: %s", probeFilter, loadFilter)
	}

	for _, want := range []string{
		"oci_registry.image_tag_observation",
		"oci_registry.image_manifest",
		"oci_registry.image_index",
		"aws_image_reference",
		"azure_image_reference",
		"gcp_image_reference",
		"aws_relationship",
		"content_entity",
	} {
		if !strings.Contains(probeFilter, want) {
			t.Fatalf("filter missing %q", want)
		}
	}
}

func TestIdentityEpochCacheDefensiveCopy(t *testing.T) {
	t.Parallel()

	factRow := []any{
		"fact-1", "scope-1", "gen-1",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{"key":"value"}`),
	}

	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			{rows: [][]any{factRow}},
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
			probeQueryRow(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""),
		},
	}

	store := newFactStoreWithCache(database, 0)

	loaded1, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if loaded1[0].Payload == nil {
		t.Fatal("Payload is nil after first call")
	}

	loaded2, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("second call: %v", err)
	}

	if loaded1[0].Payload == nil || loaded2[0].Payload == nil {
		t.Fatal("Payload is nil")
	}
	if _, ok := loaded1[0].Payload["mutated"]; ok {
		t.Fatal("Payload already has 'mutated' key — test precondition violated")
	}
	loaded1[0].Payload["mutated"] = true
	if _, ok := loaded2[0].Payload["mutated"]; ok {
		t.Fatal("Second call's payload was mutated (defensive copy failed)")
	}
}
