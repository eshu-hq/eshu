// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// Failing-first proof for eshu-hq/eshu#11031 criterion 6: the durable finding
// first-seen stamp and the steady-state cohort classifier, under the arbiter
// fork ruling (EPSS/KEV excluded from criterion 6; osv/nvd/ghsa/cve_list
// publish instants; set-once stamp; backfill-cohort exclusion).
//
// The stamp is the earliest durable reducer write of a finding identity,
// keyed on the stable fact key (no scope, no generation), server clock at
// write time, never refreshed by rewrite, EPSS/KEV rescore, advisory-group
// re-key, or retraction revival. The cohort classifier turns a
// (published_at, first_seen, T0) triple into an in-cohort sample with its lag
// or a counted exclusion.

// TestFirstSeenCohortClassification11031 pins the steady-state cohort rule:
// a sample enters the cohort only if published_at >= T0 AND the finding
// carries a real stamp. Every other shape is a counted exclusion with a
// named reason, never a zero-valued lag.
func TestFirstSeenCohortClassification11031(t *testing.T) {
	t.Parallel()

	published := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	firstSeen := published.Add(90 * time.Minute)
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	included := writer.ClassifyPublishCohortSample("2026-11-20T10:00:00Z", firstSeen, t0)
	if !included.InCohort {
		t.Fatalf("steady-state sample InCohort = false, reason %q, want included", included.ExclusionReason)
	}
	if included.Lag != 90*time.Minute {
		t.Fatalf("lag = %v, want 90m (first-seen minus publish)", included.Lag)
	}

	// A backfilled historical advisory (published long before T0) is
	// excluded from the steady-state cohort even with a real stamp: it
	// measures fleet age, not publish-to-finding latency.
	backfilled := writer.ClassifyPublishCohortSample("2023-04-11T09:00:00Z", firstSeen, t0)
	if backfilled.InCohort {
		t.Fatalf("backfilled advisory InCohort = true, want excluded")
	}
	if backfilled.ExclusionReason != writer.PublishCohortExclusionBackfill {
		t.Fatalf("backfilled reason = %q, want %q", backfilled.ExclusionReason, writer.PublishCohortExclusionBackfill)
	}

	// A finding with no stamp (written before stamp deployment) is
	// excluded: first-seen is never back-estimated from last-rewrite times.
	unstamped := writer.ClassifyPublishCohortSample("2026-11-20T10:00:00Z", time.Time{}, t0)
	if unstamped.InCohort {
		t.Fatalf("unstamped finding InCohort = true, want excluded")
	}
	if unstamped.ExclusionReason != writer.PublishCohortExclusionNoStamp {
		t.Fatalf("unstamped reason = %q, want %q", unstamped.ExclusionReason, writer.PublishCohortExclusionNoStamp)
	}

	// An empty published_at (real for converted OSV records) excludes the
	// finding from its cohort with a counted reason; it must never be
	// zero-valued into a lag.
	emptyPublish := writer.ClassifyPublishCohortSample("", firstSeen, t0)
	if emptyPublish.InCohort {
		t.Fatalf("empty published_at InCohort = true, want excluded")
	}
	if emptyPublish.ExclusionReason != writer.PublishCohortExclusionUnparseablePublish {
		t.Fatalf("empty publish reason = %q, want %q", emptyPublish.ExclusionReason, writer.PublishCohortExclusionUnparseablePublish)
	}

	// A published_at after first-seen (clock skew, future-dated correction)
	// would poison budget stats with a negative lag: excluded, counted.
	futurePublish := writer.ClassifyPublishCohortSample("2026-11-20T12:00:00Z", firstSeen, t0)
	if futurePublish.InCohort {
		t.Fatalf("publish-after-first-seen InCohort = true, want excluded")
	}
	if futurePublish.ExclusionReason != writer.PublishCohortExclusionPublishAfterFirstSeen {
		t.Fatalf("future publish reason = %q, want %q", futurePublish.ExclusionReason, writer.PublishCohortExclusionPublishAfterFirstSeen)
	}
}

// TestFirstSeenStampSetOnce11031 proves the stamp never moves: a rewrite, an
// EPSS rescore, and an advisory-group re-key of the same stable key all
// resolve to the first claim. The store is a stub; the durable SQL proof
// lives in the disposable-Postgres live test.
func TestFirstSeenStampSetOnce11031(t *testing.T) {
	t.Parallel()

	store := newStubFirstSeenStore()
	firstWrite := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	rewrite := firstWrite.Add(30 * time.Minute)

	claims := []writer.SupplyChainImpactFirstSeenClaim{{StableKey: "supply_chain_impact:CVE-2026-11031:k", PublishSource: "nvd"}}
	first, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), claims, firstWrite)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if got := first["supply_chain_impact:CVE-2026-11031:k"].FirstSeenAt; !got.Equal(firstWrite) {
		t.Fatalf("first stamp = %v, want write-time %v", got, firstWrite)
	}

	// Rewrite, EPSS rescore, and re-key resolve the same key: the stamp
	// stays at the first write.
	for _, when := range []time.Time{rewrite, rewrite.Add(time.Hour), rewrite.Add(2 * time.Hour)} {
		got, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), claims, when)
		if err != nil {
			t.Fatalf("re-claim at %v: %v", when, err)
		}
		if stamp := got["supply_chain_impact:CVE-2026-11031:k"].FirstSeenAt; !stamp.Equal(firstWrite) {
			t.Fatalf("stamp moved to %v on re-claim at %v, want set-once %v", stamp, when, firstWrite)
		}
	}
}

// TestFirstSeenOfferPreserved11031 proves a replayed payload keeps its
// original stamp: a claim that offers an earlier valid stamp (cassette
// admission on a fresh database) stores the offered instant, not the replay
// time. An offered instant after now is clock skew and resolves to now.
func TestFirstSeenOfferPreserved11031(t *testing.T) {
	t.Parallel()

	store := newStubFirstSeenStore()
	original := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	replay := original.Add(96 * time.Hour)

	got, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), []writer.SupplyChainImpactFirstSeenClaim{
		{StableKey: "k-replay", PublishSource: "osv", OfferedAt: original},
	}, replay)
	if err != nil {
		t.Fatalf("replay claim: %v", err)
	}
	if stamp := got["k-replay"].FirstSeenAt; !stamp.Equal(original) {
		t.Fatalf("replay stamp = %v, want offered original %v", stamp, original)
	}

	future, err := store.ClaimSupplyChainImpactFirstSeen(context.Background(), []writer.SupplyChainImpactFirstSeenClaim{
		{StableKey: "k-future", PublishSource: "nvd", OfferedAt: replay.Add(time.Hour)},
	}, replay)
	if err != nil {
		t.Fatalf("future-offer claim: %v", err)
	}
	if stamp := future["k-future"].FirstSeenAt; !stamp.Equal(replay) {
		t.Fatalf("future-offer stamp = %v, want clamped to now %v", stamp, replay)
	}
}

// TestFirstSeenNvdPublishedNotModified11031 is the NVD differential the
// ruling requires: on one NVD record the criterion lag anchors on published,
// never on lastModified. lastModified advances on every NVD edit and would
// understate publish lag; NVD collection windows already key on lastModified,
// so a lastModified-based lag would re-measure the planner's own cadence.
func TestFirstSeenNvdPublishedNotModified11031(t *testing.T) {
	t.Parallel()

	published := "2026-11-20T10:00:00Z"
	modified := "2026-11-22T15:30:00Z"
	finding := mustFirstSeenNvdFinding(t, published, modified)

	if finding.AdvisoryPublishedAt != published {
		t.Fatalf("AdvisoryPublishedAt = %q, want NVD published %q (never lastModified %q)",
			finding.AdvisoryPublishedAt, published, modified)
	}
	if finding.AdvisoryUpdatedAt != modified {
		t.Fatalf("AdvisoryUpdatedAt = %q, want NVD lastModified %q", finding.AdvisoryUpdatedAt, modified)
	}
	if finding.AdvisoryPublishSource != "nvd" {
		t.Fatalf("AdvisoryPublishSource = %q, want nvd (the observation that supplied the publish instant)", finding.AdvisoryPublishSource)
	}

	publishInstant, ok := scadvisory.ParsePublishInstant(finding.AdvisoryPublishedAt)
	if !ok {
		t.Fatalf("ParsePublishInstant(%q) failed", finding.AdvisoryPublishedAt)
	}
	modifiedInstant, ok := scadvisory.ParsePublishInstant(finding.AdvisoryUpdatedAt)
	if !ok {
		t.Fatalf("ParsePublishInstant(%q) failed", finding.AdvisoryUpdatedAt)
	}
	firstSeen := publishInstant.Add(90 * time.Minute)
	if lag := firstSeen.Sub(publishInstant); lag != 90*time.Minute {
		t.Fatalf("published-based lag = %v, want 90m", lag)
	}
	if lag := firstSeen.Sub(modifiedInstant); lag == 90*time.Minute {
		t.Fatalf("lastModified-based lag also 90m: the differential collapsed, published=%q modified=%q",
			published, modified)
	}
}

// TestPublishCohortRetroactiveEdit13186 pins the #13186 retroactive-edit
// exclusion: a sample whose upstream edit lands more than 24h after publish
// (modified_at - published_at > 24h) leaves the judged cohort, while the
// exact 24h boundary, an earlier modified_at, and a missing or unparseable
// modified_at all stay judged. The four earlier exclusions keep precedence.
func TestPublishCohortRetroactiveEdit13186(t *testing.T) {
	t.Parallel()

	if writer.PublishCohortExclusionRetroactiveEdit != "retroactive-edit-gt-24h" {
		t.Fatalf("PublishCohortExclusionRetroactiveEdit = %q, want %q", writer.PublishCohortExclusionRetroactiveEdit, "retroactive-edit-gt-24h")
	}
	if writer.PublishCohortRetroactiveEditWindow != 24*time.Hour {
		t.Fatalf("PublishCohortRetroactiveEditWindow = %v, want 24h", writer.PublishCohortRetroactiveEditWindow)
	}

	published := "2026-12-10T10:00:00Z"
	firstSeen := time.Date(2026, 12, 10, 11, 30, 0, 0, time.UTC)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name      string
		published string
		modified  string
		firstSeen time.Time
		inCohort  bool
		exclusion string
	}{
		{name: "24h plus 1ns excluded", published: published, modified: "2026-12-11T10:00:00.000000001Z", firstSeen: firstSeen, exclusion: writer.PublishCohortExclusionRetroactiveEdit},
		{name: "24h plus 1s excluded", published: published, modified: "2026-12-11T10:00:01Z", firstSeen: firstSeen, exclusion: writer.PublishCohortExclusionRetroactiveEdit},
		{name: "18 days excluded", published: published, modified: "2026-12-28T10:00:00Z", firstSeen: firstSeen, exclusion: writer.PublishCohortExclusionRetroactiveEdit},
		{name: "18 days unzoned modified excluded", published: published, modified: "2026-12-28T10:00:00", firstSeen: firstSeen, exclusion: writer.PublishCohortExclusionRetroactiveEdit},
		{name: "exactly 24h stays judged", published: published, modified: "2026-12-11T10:00:00Z", firstSeen: firstSeen, inCohort: true},
		{name: "modified before published stays judged", published: published, modified: "2026-12-09T10:00:00Z", firstSeen: firstSeen, inCohort: true},
		{name: "empty modified stays judged", published: published, modified: "", firstSeen: firstSeen, inCohort: true},
		{name: "unparseable modified stays judged", published: published, modified: "next thursday", firstSeen: firstSeen, inCohort: true},
		{name: "no-stamp beats retroactive edit", published: published, modified: "2026-12-28T10:00:00Z", firstSeen: time.Time{}, exclusion: writer.PublishCohortExclusionNoStamp},
		{name: "unparseable-publish beats retroactive edit", published: "", modified: "2026-12-28T10:00:00Z", firstSeen: firstSeen, exclusion: writer.PublishCohortExclusionUnparseablePublish},
		{name: "publish-after-first-seen beats retroactive edit", published: "2026-12-10T12:00:00Z", modified: "2026-12-28T12:00:00Z", firstSeen: firstSeen, exclusion: writer.PublishCohortExclusionPublishAfterFirstSeen},
		{name: "backfill-before-t0 beats retroactive edit", published: "2023-04-11T09:00:00Z", modified: "2023-04-29T09:00:00Z", firstSeen: firstSeen, exclusion: writer.PublishCohortExclusionBackfill},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := writer.ClassifyPublishCohortSampleWithModified(tc.published, tc.modified, tc.firstSeen, t0)
			if got.InCohort != tc.inCohort {
				t.Fatalf("InCohort = %v, want %v (reason %q)", got.InCohort, tc.inCohort, got.ExclusionReason)
			}
			if !tc.inCohort && got.ExclusionReason != tc.exclusion {
				t.Fatalf("ExclusionReason = %q, want %q", got.ExclusionReason, tc.exclusion)
			}
			if tc.inCohort && got.Lag != 90*time.Minute {
				t.Fatalf("Lag = %v, want 90m (first-seen minus publish)", got.Lag)
			}
		})
	}

	// ClassifyPublishCohortSample stays compatible: it judges without a
	// modified_at, so its verdict matches the empty-modified call.
	plain := writer.ClassifyPublishCohortSample(published, firstSeen, t0)
	withEmpty := writer.ClassifyPublishCohortSampleWithModified(published, "", firstSeen, t0)
	if plain != withEmpty {
		t.Fatalf("ClassifyPublishCohortSample = %+v, want %+v (empty modified_at)", plain, withEmpty)
	}
	if !plain.InCohort {
		t.Fatalf("ClassifyPublishCohortSample InCohort = false, reason %q, want included", plain.ExclusionReason)
	}
}

// stubFirstSeenStore is the in-memory SupplyChainImpactFirstSeenStore the
// set-once and offer-preservation proofs run against: it resolves claims the
// way the production SQL does (first writer wins, valid offers preserved)
// without a database.
type stubFirstSeenStore struct {
	stamps map[string]writer.FirstSeenStamp
}

// BenchmarkFirstSeenApply11031 measures the per-row marginal cost of
// stamping. The stamped arm runs the pre-claim marshal plus the
// in-transaction remarshal with stamp keys set (the production stamping
// path); the unstamped arm runs the pre-claim marshal alone (the pre-#11031
// writer path). The delta is the second marshal, over realistic payloads
// built by the production encoder (advisory sources, severity and range
// provenance). The SQL claim itself is two set-based statements per pass
// (one INSERT ... SELECT unnest, one SELECT ... ANY) no matter how many
// findings the pass carries, so the remarshal is the only
// finding-count-scaled cost of the stamp.
func BenchmarkFirstSeenApply11031(b *testing.B) {
	const rows = 200
	write := writer.SupplyChainImpactWrite{
		IntentID: "intent:11031:bench", ScopeID: "scope:bench", GenerationID: "gen:bench",
		SourceSystem: "vulnerability_intelligence", Cause: "synthetic #11031 bench",
	}
	finding := scfinding.SupplyChainImpactFinding{
		CVEID: "CVE-2026-11031", AdvisoryID: "CVE-2026-11031",
		PackageID: testutil.PackageID, Ecosystem: "npm", PackageName: "example",
		ObservedVersion: "1.2.3", FixedVersion: "1.3.0", Status: scfinding.SupplyChainImpactAffectedExact,
		CVSSScore: 7.5, SeveritySource: "nvd",
		AdvisoryPublishedAt: "2026-11-20T10:00:00Z", AdvisoryUpdatedAt: "2026-11-21T15:30:00Z",
		AdvisoryPublishSource: "nvd",
		AdvisorySources: []scfinding.AdvisorySourceObservation{
			{Source: "nvd", AdvisoryID: "CVE-2026-11031", SourceUpdatedAt: "2026-11-21T15:30:00Z"},
			{Source: "ghsa", AdvisoryID: "GHSA-xxxx-yyyy-zzzz"},
		},
	}
	versioned := make([]factwrite.VersionedRow, rows)
	payloads := make([]map[string]any, rows)
	stamps := make(map[string]writer.FirstSeenStamp, rows)
	now := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	for i := range versioned {
		key := "supply_chain_impact:CVE-2026-11031:k" + string(rune('a'+i%26)) + string(rune('0'+i%10))
		versioned[i] = factwrite.VersionedRow{FactID: "fact-" + key, StableFactKey: key}
		payloads[i] = writer.SupplyChainImpactPayload(write, finding)
		stamps[key] = writer.FirstSeenStamp{FirstSeenAt: now, PublishSource: "nvd"}
	}
	sized, err := json.Marshal(payloads[0])
	if err != nil {
		b.Fatalf("measure fixture payload: %v", err)
	}
	b.Logf("fixture payload bytes = %d", len(sized))
	clonePayloads := func() []map[string]any {
		maps := make([]map[string]any, rows)
		for j := range payloads {
			clone := make(map[string]any, len(payloads[j]))
			for k, v := range payloads[j] {
				clone[k] = v
			}
			maps[j] = clone
		}
		return maps
	}
	b.Run("stamped", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			cp := make([]factwrite.VersionedRow, rows)
			copy(cp, versioned)
			maps := clonePayloads()
			for _, m := range maps {
				encoded, err := json.Marshal(m)
				if err != nil {
					b.Fatalf("pre-claim marshal: %v", err)
				}
				benchmarkFirstSeenSink += len(encoded)
			}
			if err := writer.MarshalStampedPayloads(cp, maps, stamps); err != nil {
				b.Fatalf("remarshal: %v", err)
			}
		}
	})
	// Unstamped is the pre-#11031 writer path: the single pre-claim marshal
	// with no stamp keys and no remarshal. The sub-benchmark delta is the
	// stamp's marginal cost (one remarshal per row on stamping passes).
	b.Run("unstamped", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			maps := clonePayloads()
			for _, m := range maps {
				encoded, err := json.Marshal(m)
				if err != nil {
					b.Fatalf("pre-claim marshal: %v", err)
				}
				benchmarkFirstSeenSink += len(encoded)
			}
		}
	})
}

// benchmarkFirstSeenSink keeps benchmark marshal output live so the
// compiler cannot eliminate the measured serializations.
var benchmarkFirstSeenSink int

func newStubFirstSeenStore() *stubFirstSeenStore {
	return &stubFirstSeenStore{stamps: map[string]writer.FirstSeenStamp{}}
}

// ClaimSupplyChainImpactFirstSeen resolves claims the way the production SQL
// does: the first writer of a key wins (its offer resolved against its now),
// every later claim of the same key resolves to the stored stamp. A first
// claim carrying #13212 alias fallbacks inherits the earliest stored alias
// stamp atomically when it beats the offer and now, exactly as the
// production store resolves FallbackKeys.
func (s *stubFirstSeenStore) ClaimSupplyChainImpactFirstSeen(_ context.Context, claims []writer.SupplyChainImpactFirstSeenClaim, now time.Time) (map[string]writer.FirstSeenStamp, error) {
	out := make(map[string]writer.FirstSeenStamp, len(claims))
	for _, claim := range claims {
		if stamp, ok := s.stamps[claim.StableKey]; ok {
			out[claim.StableKey] = stamp
			continue
		}
		stamp := writer.FirstSeenStamp{
			FirstSeenAt:   writer.ResolveFirstSeenOffer(claim.OfferedAt, now),
			PublishSource: claim.PublishSource,
		}
		if fallback, key, ok := s.earliestFallback(claim, now); ok {
			_ = key
			offerValid := !claim.OfferedAt.IsZero() && !claim.OfferedAt.After(now)
			if !offerValid && !fallback.FirstSeenAt.After(stamp.FirstSeenAt) {
				stamp = fallback
			} else if offerValid && fallback.FirstSeenAt.Before(stamp.FirstSeenAt) {
				stamp = fallback
			}
		}
		s.stamps[claim.StableKey] = stamp
		out[claim.StableKey] = stamp
	}
	return out, nil
}

// earliestFallback returns the earliest stored fallback stamp for one claim,
// clamped against now and tiebroken on stable key ascending (matches the
// production store's storage-key ordering for non-hashed keys).
func (s *stubFirstSeenStore) earliestFallback(claim writer.SupplyChainImpactFirstSeenClaim, now time.Time) (writer.FirstSeenStamp, string, bool) {
	var best writer.FirstSeenStamp
	bestKey := ""
	found := false
	for _, key := range claim.FallbackKeys {
		stamp, ok := s.stamps[key]
		if !ok || stamp.FirstSeenAt.IsZero() {
			continue
		}
		candidate := writer.FirstSeenStamp{FirstSeenAt: writer.ResolveFirstSeenOffer(stamp.FirstSeenAt, now), PublishSource: stamp.PublishSource}
		if !found || candidate.FirstSeenAt.Before(best.FirstSeenAt) ||
			(candidate.FirstSeenAt.Equal(best.FirstSeenAt) && key < bestKey) {
			best, bestKey, found = candidate, key, true
		}
	}
	return best, bestKey, found
}

// TestFirstSeenClaimHelpers11031 pins the claim inputs: sources override by
// index, a nil entry falls back to the row's pre-stamp payload source, an
// empty stable key yields no claim, and a pre-stamped payload's offer rides
// through.
func TestFirstSeenClaimHelpers11031(t *testing.T) {
	t.Parallel()

	rows := []factwrite.VersionedRow{
		{FactID: "fact-index", StableFactKey: "key-index", Payload: `{"provenance":{"selected_publish_source":"ghsa"}}`},
		{FactID: "fact-fallback", StableFactKey: "key-fallback", Payload: `{"provenance":{"selected_publish_source":"osv","first_seen_at":"2026-11-20T10:00:00Z"}}`},
		{FactID: "fact-empty", StableFactKey: "key-empty", Payload: `{}`},
		{FactID: "fact-nokey", Payload: `{"provenance":{"selected_publish_source":"nvd"}}`},
		{FactID: "fact-bad", StableFactKey: "key-bad", Payload: `not json`},
	}
	claims := writer.FirstSeenClaimsForRows(rows, []string{"nvd", "", "", "", ""})
	if len(claims) != 4 {
		t.Fatalf("len(claims) = %d, want 4 (empty stable key skipped)", len(claims))
	}
	if claims[0].PublishSource != "nvd" {
		t.Fatalf("index source = %q, want nvd (sources override payload)", claims[0].PublishSource)
	}
	if claims[1].PublishSource != "osv" {
		t.Fatalf("fallback source = %q, want osv", claims[1].PublishSource)
	}
	if !claims[1].OfferedAt.Equal(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("offered at = %v, want the pre-stamped instant", claims[1].OfferedAt)
	}
	if claims[2].PublishSource != "" || !claims[2].OfferedAt.IsZero() {
		t.Fatalf("empty payload claim = %+v, want no source and no offer", claims[2])
	}
	if claims[3].PublishSource != "" || !claims[3].OfferedAt.IsZero() {
		t.Fatalf("corrupt payload claim = %+v, want no source and no offer", claims[3])
	}
	if got := writer.PublishSourcesForWrite([]scfinding.SupplyChainImpactFinding{{AdvisoryPublishSource: "cve_list"}, {}}); got[0] != "cve_list" || got[1] != "" {
		t.Fatalf("publish sources = %q, want [cve_list \"\"]", got)
	}
}

// TestFirstSeenPayloadParsers11031 pins the cassette-admission readers:
// malformed JSON, missing provenance, and malformed instants all report
// absent so the store resolves the claim to now.
func TestFirstSeenPayloadParsers11031(t *testing.T) {
	t.Parallel()

	if got := writer.ParseFirstSeenPayloadSource(`{"provenance":{"selected_publish_source":"  ghsa "}}`); got != "ghsa" {
		t.Fatalf("source = %q, want trimmed ghsa", got)
	}
	for _, payload := range []string{`not json`, `{}`, `{"provenance":{}}`, `{"provenance":{"selected_publish_source":42}}`} {
		if got := writer.ParseFirstSeenPayloadSource(payload); got != "" {
			t.Fatalf("source(%q) = %q, want absent", payload, got)
		}
		if _, ok := writer.ParseFirstSeenPayloadOffer(payload); ok {
			t.Fatalf("offer(%q) reported present, want absent", payload)
		}
	}
	if _, ok := writer.ParseFirstSeenPayloadOffer(`{"provenance":{"first_seen_at":"next thursday"}}`); ok {
		t.Fatalf("malformed instant reported present, want absent")
	}
	if offered, ok := writer.ParseFirstSeenPayloadOffer(`{"provenance":{"first_seen_at":"2026-11-24T08:00:00Z"}}`); !ok || !offered.Equal(time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("offer = %v, %v; want the instant and true", offered, ok)
	}
}

// TestMarshalStampedPayloads11031 pins the remarshal contract: stamps land
// on provenance, unstamped rows marshal byte-identical to the pre-stamp
// input, and a payload/row count mismatch fails instead of mis-stamping.
func TestMarshalStampedPayloads11031(t *testing.T) {
	t.Parallel()

	mkRow := func(key string) factwrite.VersionedRow {
		return factwrite.VersionedRow{FactID: "fact-" + key, StableFactKey: key}
	}
	mkPayload := func() map[string]any {
		return map[string]any{"provenance": map[string]any{"selected_publish_source": "nvd"}}
	}
	rows := []factwrite.VersionedRow{mkRow("a"), mkRow("b")}
	payloads := []map[string]any{mkPayload(), mkPayload()}
	stamps := map[string]writer.FirstSeenStamp{"a": {FirstSeenAt: time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC), PublishSource: "osv"}}
	if err := writer.MarshalStampedPayloads(rows, payloads, stamps); err != nil {
		t.Fatalf("marshalStampedPayloads() error = %v", err)
	}
	var stamped map[string]any
	if err := json.Unmarshal([]byte(rows[0].Payload), &stamped); err != nil {
		t.Fatalf("unmarshal stamped payload: %v", err)
	}
	provenance, _ := stamped["provenance"].(map[string]any)
	if provenance["first_seen_at"] != "2026-11-24T08:00:00Z" || provenance["selected_publish_source"] != "osv" {
		t.Fatalf("stamped provenance = %v, want stamp instant plus resolved source", provenance)
	}
	var plain map[string]any
	if err := json.Unmarshal([]byte(rows[1].Payload), &plain); err != nil {
		t.Fatalf("unmarshal unstamped payload: %v", err)
	}
	unstamped, _ := plain["provenance"].(map[string]any)
	if _, ok := unstamped[writer.FirstSeenProvenanceKey]; ok {
		t.Fatalf("unstamped payload carries a stamp key: %v", unstamped)
	}
	if err := writer.MarshalStampedPayloads(rows[:1], payloads, stamps); err == nil {
		t.Fatal("length mismatch error = nil, want a failure")
	}
}

// TestStampPrebuiltFindingPayloads11031 pins the cassette cell's stamping:
// resolved stamps win (offer preservation happens at claim time through
// ResolveFirstSeenOffer, not here), unstamped rows take the resolved stamp,
// rows without payloads or stamps are untouched, and corrupt JSON fails
// instead of stamping garbage.
func TestStampPrebuiltFindingPayloads11031(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	rows := []factwrite.VersionedRow{
		{FactID: "fact-keep", StableFactKey: "keep", Payload: `{"provenance":{"first_seen_at":"2026-11-20T10:00:00Z","selected_publish_source":"osv"}}`},
		{FactID: "fact-new", StableFactKey: "new", Payload: `{"provenance":{}}`},
		{FactID: "fact-nopayload", StableFactKey: "nopayload"},
		{FactID: "fact-nostamp", StableFactKey: "nostamp", Payload: `{"provenance":{}}`},
	}
	stamps := map[string]writer.FirstSeenStamp{
		"keep": {FirstSeenAt: time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC), PublishSource: "osv"},
		"new":  {FirstSeenAt: now, PublishSource: "nvd"},
	}
	if err := writer.StampPrebuiltFindingPayloads(rows, stamps); err != nil {
		t.Fatalf("StampPrebuiltFindingPayloads() error = %v", err)
	}
	var keep map[string]any
	if err := json.Unmarshal([]byte(rows[0].Payload), &keep); err != nil {
		t.Fatalf("unmarshal kept payload: %v", err)
	}
	if keep["provenance"].(map[string]any)["first_seen_at"] != "2026-11-21T00:00:00Z" {
		t.Fatalf("resolved stamp not applied: %v", keep["provenance"])
	}
	var fresh map[string]any
	if err := json.Unmarshal([]byte(rows[1].Payload), &fresh); err != nil {
		t.Fatalf("unmarshal fresh payload: %v", err)
	}
	if fresh["provenance"].(map[string]any)["first_seen_at"] != "2026-11-24T08:00:00Z" {
		t.Fatalf("unstamped row not stamped: %v", fresh["provenance"])
	}
	if rows[2].Payload != "" {
		t.Fatalf("payload-less row gained bytes: %q", rows[2].Payload)
	}
	var untouched map[string]any
	if err := json.Unmarshal([]byte(rows[3].Payload), &untouched); err != nil {
		t.Fatalf("unmarshal untouched payload: %v", err)
	}
	if _, ok := untouched["provenance"].(map[string]any)[writer.FirstSeenProvenanceKey]; ok {
		t.Fatalf("stampless row gained a stamp: %v", untouched)
	}
	bad := []factwrite.VersionedRow{{FactID: "fact-bad", StableFactKey: "bad", Payload: `not json`}}
	if err := writer.StampPrebuiltFindingPayloads(bad, map[string]writer.FirstSeenStamp{"bad": {FirstSeenAt: now}}); err == nil {
		t.Fatal("corrupt payload error = nil, want a failure")
	}
}

// mustFirstSeenNvdFinding builds one package-path finding from a single NVD
// observation with distinct published and lastModified instants.
func mustFirstSeenNvdFinding(t *testing.T, published, modified string) scfinding.SupplyChainImpactFinding {
	t.Helper()

	const cveID = "CVE-2026-11031"
	cve := testutil.VulnerabilityCVEFactWithDates("cve-first-seen-11031", cveID, 7.5, "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", published, modified)
	cve.Payload["source"] = "nvd"
	envelopes := []facts.Envelope{
		cve,
		testutil.VulnerabilityAffectedPackageFact("affected-first-seen-11031", cveID, testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithRange("consume-first-seen-11031", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
	}
	findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	return findings[0]
}
