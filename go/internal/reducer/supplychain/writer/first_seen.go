// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// FirstSeenProvenanceKey defines a supply-chain domain constant in the writer package.
const

// firstSeenProvenanceKey is the RFC3339Nano UTC instant of the earliest
// durable reducer write of the finding's stable key.
FirstSeenProvenanceKey = "first_seen_at"

const

// publishSourceProvenanceKey names the collector source whose
// observation supplied AdvisoryPublishedAt (osv, nvd, ghsa, cve_list,
// ...): the cohort the lag sample belongs to.
publishSourceProvenanceKey = "selected_publish_source"

// FirstSeenStamp is the resolved durable stamp for one stable fact key: the
// earliest write instant and the publish-source credit beside it.
type FirstSeenStamp struct {
	FirstSeenAt   time.Time
	PublishSource string
}

// SupplyChainImpactFirstSeenClaim offers one stable key for stamping.
// OfferedAt carries a pre-stamped payload's instant (cassette replay on a
// fresh database): a valid offer (non-zero, not after now) is stored as the
// stamp instead of now, so a replay keeps its original first-seen. The
// normal build path offers nothing and stamps now on first write.
type SupplyChainImpactFirstSeenClaim struct {
	StableKey     string
	PublishSource string
	OfferedAt     time.Time
	// FallbackKeys carries the prior alias stable keys of a canonicalized
	// CVE finding (#13212): on the first canonical claim the store inherits
	// the earliest durable alias stamp (instant and publish source
	// together) when it beats the offered instant and now. Fallbacks never
	// overwrite an existing canonical row and are empty for non-canonical
	// and cassette claims.
	FallbackKeys []string
}

// SupplyChainImpactFirstSeenStore claims durable first-seen stamps. The
// production write transaction implements it; a transaction without it (all
// current test fakes) writes findings without stamps, which the cohort
// classifier then excludes with the no-stamp reason.
type SupplyChainImpactFirstSeenStore interface {
	ClaimSupplyChainImpactFirstSeen(ctx context.Context, claims []SupplyChainImpactFirstSeenClaim, now time.Time) (map[string]FirstSeenStamp, error)
}

// ResolveFirstSeenOffer returns the instant a new stamp row stores: a valid
// offered instant (a replayed payload's own first-seen, never in the future)
// wins over now so replays keep their original stamp; anything else stamps
// the write time. Pure, so the clamp is unit-provable without a database.
func ResolveFirstSeenOffer(offered, now time.Time) time.Time {
	if !offered.IsZero() && !offered.After(now) {
		return offered.UTC()
	}
	return now.UTC()
}

// PublishSourcesForWrite carries each finding's publish-source credit (the
// source of the provenance-selected observation that supplied
// AdvisoryPublishedAt) alongside its row, by index.
func PublishSourcesForWrite(findings []scfinding.SupplyChainImpactFinding) []string {
	sources := make([]string, len(findings))
	for i, finding := range findings {
		sources[i] = finding.AdvisoryPublishSource
	}
	return sources
}

// FirstSeenClaimsForRows builds one claim per row, keyed on the row's stable
// fact key. Sources override by index (the commit path credits the finding
// that built the row); a nil entry falls back to the row's pre-stamp
// payload selected_publish_source. A pre-stamped payload's own offered
// instant rides through (cassette admission): the raw offer passes and each
// store resolves it against now with ResolveFirstSeenOffer, so a future
// offer clamps to the write time.
func FirstSeenClaimsForRows(rows []factwrite.VersionedRow, sources []string) []SupplyChainImpactFirstSeenClaim {
	claims := make([]SupplyChainImpactFirstSeenClaim, 0, len(rows))
	for i := range rows {
		if rows[i].StableFactKey == "" {
			continue
		}
		claim := SupplyChainImpactFirstSeenClaim{StableKey: rows[i].StableFactKey}
		if i < len(sources) && sources[i] != "" {
			claim.PublishSource = sources[i]
		} else if source := ParseFirstSeenPayloadSource(rows[i].Payload); source != "" {
			claim.PublishSource = source
		}
		if offered, ok := ParseFirstSeenPayloadOffer(rows[i].Payload); ok {
			claim.OfferedAt = offered
		}
		claims = append(claims, claim)
	}
	return claims
}

// ParseFirstSeenPayloadSource reads a payload's own publish-source credit,
// for rows that carry their provenance already (cassette admission).
func ParseFirstSeenPayloadSource(payloadJSON string) string {
	payload, err := payloadstore.UnmarshalFactPayload([]byte(payloadJSON))
	if err != nil {
		return ""
	}
	provenance, ok := payload["provenance"].(map[string]any)
	if !ok {
		return ""
	}
	source, _ := provenance[publishSourceProvenanceKey].(string)
	return strings.TrimSpace(source)
}

// ParseFirstSeenPayloadOffer reads a pre-stamped payload's first_seen_at, if
// the row already carries a well-formed one (cassette replay). It reports
// false for absent or malformed offers; the store then resolves the claim to
// now (or clamps a future offer to now) through ResolveFirstSeenOffer.
func ParseFirstSeenPayloadOffer(payloadJSON string) (time.Time, bool) {
	payload, err := payloadstore.UnmarshalFactPayload([]byte(payloadJSON))
	if err != nil {
		return time.Time{}, false
	}
	provenance, ok := payload["provenance"].(map[string]any)
	if !ok {
		return time.Time{}, false
	}
	raw, ok := provenance[FirstSeenProvenanceKey].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return time.Time{}, false
	}
	offered, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, false
	}
	return offered.UTC(), true
}

// MarshalStampedPayloads remarshals each encoded payload map to its row with
// the resolved stamp block set on its provenance. Rows already carry the
// pre-stamp marshal for the pre-transaction publication set, so stamping
// passes pay a second marshal per row; the stamp itself costs two map
// inserts. Both stamp keys are set together, never one without the other.
// Rows whose key resolved no stamp (no store on the transaction, which unit
// tests exercise) marshal stamp-free, byte-identical to the unstamped build.
// Digests were computed from the typed struct before the stamp keys existed,
// so neither digest covers the stamp.
func MarshalStampedPayloads(rows []factwrite.VersionedRow, payloads []map[string]any, stamps map[string]FirstSeenStamp) error {
	if len(payloads) != len(rows) {
		return fmt.Errorf("stamp %d payloads onto %d rows: length mismatch", len(payloads), len(rows))
	}
	for i := range rows {
		stamp, ok := stamps[rows[i].StableFactKey]
		if ok && !stamp.FirstSeenAt.IsZero() {
			provenance, ok := payloads[i]["provenance"].(map[string]any)
			if !ok {
				provenance = map[string]any{}
			}
			provenance[FirstSeenProvenanceKey] = stamp.FirstSeenAt.UTC().Format(time.RFC3339Nano)
			provenance[publishSourceProvenanceKey] = stamp.PublishSource
			payloads[i]["provenance"] = provenance
		}
		encoded, err := json.Marshal(payloads[i])
		if err != nil {
			return fmt.Errorf("marshal stamped finding payload %q: %w", rows[i].FactID, err)
		}
		rows[i].Payload = string(encoded)
	}
	return nil
}

// claimSupplyChainImpactFirstSeen claims the #11031 first-seen stamps for
// the pass rows and remarshals stamped rows with their resolved stamps.
// Rows already carry the pre-stamp marshal, so the remarshal runs only when
// the claim resolved stamps; unstamped passes keep the single marshal.
func claimSupplyChainImpactFirstSeen(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	rows []factwrite.VersionedRow,
	payloads []map[string]any,
	now time.Time,
) error {
	stamps := map[string]FirstSeenStamp{}
	if store, ok := tx.(SupplyChainImpactFirstSeenStore); ok {
		var err error
		stamps, err = store.ClaimSupplyChainImpactFirstSeen(ctx, FirstSeenClaimsForWrite(write, rows), now)
		if err != nil {
			return fmt.Errorf("claim supply chain impact first seen: %w", err)
		}
	}
	if len(stamps) == 0 {
		return nil
	}
	if err := MarshalStampedPayloads(rows, payloads, stamps); err != nil {
		return fmt.Errorf("marshal stamped supply chain impact payloads: %w", err)
	}
	return nil
}

// StampPrebuiltFindingPayloads patches prebuilt rows' payload JSON with
// their resolved stamps. Only the cassette admission cell uses it: its rows
// arrive with payload bytes already encoded, so unlike the writer (which
// marshals pre-claim and remarshals only when stamps resolve) the cell must
// unmarshal, stamp, and remarshal.
// Cassette admissions are rare and small beside reducer passes, and a row
// whose key resolved no stamp keeps its payload byte-identical.
func StampPrebuiltFindingPayloads(rows []factwrite.VersionedRow, stamps map[string]FirstSeenStamp) error {
	for i := range rows {
		stamp, ok := stamps[rows[i].StableFactKey]
		if !ok || stamp.FirstSeenAt.IsZero() || rows[i].Payload == "" {
			continue
		}
		payload, err := payloadstore.UnmarshalFactPayload([]byte(rows[i].Payload))
		if err != nil {
			return fmt.Errorf("decode prebuilt finding payload %q: %w", rows[i].FactID, err)
		}
		if payload == nil {
			payload = map[string]any{}
		}
		provenance, ok := payload["provenance"].(map[string]any)
		if !ok {
			provenance = map[string]any{}
		}
		provenance[FirstSeenProvenanceKey] = stamp.FirstSeenAt.UTC().Format(time.RFC3339Nano)
		provenance[publishSourceProvenanceKey] = stamp.PublishSource
		payload["provenance"] = provenance
		patched, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encode stamped prebuilt finding payload %q: %w", rows[i].FactID, err)
		}
		rows[i].Payload = string(patched)
	}
	return nil
}

// PublishCohortExclusionBackfill defines a supply-chain domain constant in the writer package.
const

// PublishCohortExclusionBackfill marks a sample published before T0: it
// measures fleet age, not publish-to-finding latency.
PublishCohortExclusionBackfill = "backfill-before-t0"

// PublishCohortExclusionNoStamp defines a supply-chain domain constant in the writer package.
const

// PublishCohortExclusionNoStamp marks a finding with no durable stamp
// (written before stamp deployment): first-seen is never back-estimated.
PublishCohortExclusionNoStamp = "no-stamp"

// PublishCohortExclusionUnparseablePublish defines a supply-chain domain constant in the writer package.
const

// PublishCohortExclusionUnparseablePublish marks an empty or
// unparseable published_at (real for converted OSV records).
PublishCohortExclusionUnparseablePublish = "unparseable-publish"

// PublishCohortExclusionPublishAfterFirstSeen defines a supply-chain domain constant in the writer package.
const

// PublishCohortExclusionPublishAfterFirstSeen marks a publish instant
// after first-seen (clock skew, future-dated correction), which would
// otherwise poison budget stats with a negative lag.
PublishCohortExclusionPublishAfterFirstSeen = "publish-after-first-seen"

// PublishCohortExclusionRetroactiveEdit defines a supply-chain domain constant in the writer package.
const

// PublishCohortExclusionRetroactiveEdit marks an upstream retroactive
// edit: modified_at lands more than PublishCohortRetroactiveEditWindow
// after published_at, so the sample measures the publisher's edit, not
// publish-to-finding latency (#13186).
PublishCohortExclusionRetroactiveEdit = "retroactive-edit-gt-24h"

// PublishCohortExclusionKnownFixed defines a supply-chain domain constant in the writer package.
const

// PublishCohortExclusionKnownFixed marks a not_affected_known_fixed
// finding: it is remediation truth, not a publish-to-finding sample, so
// it leaves every source cohort as a counted exclusion while its stamp
// stays durable (#13212).
PublishCohortExclusionKnownFixed = "known-fixed"

// PublishCohortRetroactiveEditWindow is the retroactive-edit threshold: a
// parseable modified_at strictly more than this after published_at excludes
// the sample. Exactly this window stays judged (#13186).
const PublishCohortRetroactiveEditWindow = 24 * time.Hour

// PublishCohortVerdict is the steady-state cohort decision for one finding:
// either an in-cohort sample with its lag (first-seen minus publish), or an
// exclusion with its counted reason.
type PublishCohortVerdict struct {
	InCohort        bool
	ExclusionReason string
	Lag             time.Duration
	PublishInstant  time.Time
}

// ClassifyPublishCohortSampleWithModified decides whether one finding
// enters the steady-state publish-to-finding cohort. A sample enters only
// if published_at parses, firstSeen is real, published_at is not after
// firstSeen, and published_at >= t0 (per-source T0: the later of stamp
// deployment and that source's landing/freshness precondition; #9432 gates
// the osv T0). Those four exclusions judge first, in that precedence. Only
// then does the retroactive-edit rule apply (#13186): a parseable
// modified_at more than PublishCohortRetroactiveEditWindow after
// published_at excludes the sample, while exactly the window, an earlier
// modified_at, and an empty or unparseable modified_at all stay judged
// (fail closed: a sample is never excluded on a modified_at that does not
// parse). Pure: the QA harness supplies T0, this function only judges.
func ClassifyPublishCohortSampleWithModified(publishedAt string, modifiedAt string, firstSeen time.Time, t0 time.Time) PublishCohortVerdict {
	return ClassifyPublishCohortSampleWithImpactStatus("", publishedAt, modifiedAt, firstSeen, t0)
}

// ClassifyPublishCohortSampleWithImpactStatus is the cohort classifier with
// the finding's impact status on hand. A not_affected_known_fixed finding
// is excluded first, as the counted known-fixed exclusion, before every
// other rule: the exclusion defines the judged population (remediation
// findings measure fix coverage, not publish-to-finding latency), applies
// across all sources, and never stops the writer stamping such findings
// (#13212). Every other status follows the ClassifyPublishCohortSampleWithModified
// rules unchanged.
func ClassifyPublishCohortSampleWithImpactStatus(impactStatus string, publishedAt string, modifiedAt string, firstSeen time.Time, t0 time.Time) PublishCohortVerdict {
	if strings.EqualFold(strings.TrimSpace(impactStatus), string(scfinding.SupplyChainImpactNotAffectedKnownFixed)) {
		return PublishCohortVerdict{ExclusionReason: PublishCohortExclusionKnownFixed}
	}
	if firstSeen.IsZero() {
		return PublishCohortVerdict{ExclusionReason: PublishCohortExclusionNoStamp}
	}
	published, ok := advisory.ParsePublishInstant(publishedAt)
	if !ok {
		return PublishCohortVerdict{ExclusionReason: PublishCohortExclusionUnparseablePublish}
	}
	if published.After(firstSeen) {
		return PublishCohortVerdict{ExclusionReason: PublishCohortExclusionPublishAfterFirstSeen}
	}
	if published.Before(t0) {
		return PublishCohortVerdict{ExclusionReason: PublishCohortExclusionBackfill}
	}
	if modified, ok := advisory.ParsePublishInstant(modifiedAt); ok && modified.Sub(published) > PublishCohortRetroactiveEditWindow {
		return PublishCohortVerdict{ExclusionReason: PublishCohortExclusionRetroactiveEdit}
	}
	return PublishCohortVerdict{InCohort: true, Lag: firstSeen.Sub(published), PublishInstant: published}
}

// ClassifyPublishCohortSample decides whether one finding enters the
// steady-state publish-to-finding cohort when no modified_at is on hand: it
// delegates to ClassifyPublishCohortSampleWithModified with an empty
// modified_at, which never retroactive-edit-excludes, so its verdicts match
// the pre-#13186 classifier exactly.
func ClassifyPublishCohortSample(publishedAt string, firstSeen time.Time, t0 time.Time) PublishCohortVerdict {
	return ClassifyPublishCohortSampleWithModified(publishedAt, "", firstSeen, t0)
}
