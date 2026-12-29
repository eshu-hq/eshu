// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"

	reducerderivedv1 "github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1"
)

// SupplyChainImpactRows is the row cursor the write transaction's reads return.
type SupplyChainImpactRows = contractsupply.SupplyChainImpactRows

// ContentDigestProvenanceKey is the open provenance key a finding row carries
// its content digest under. The digest lets the next pass tell a rewrite that
// changed nothing from one that did, without a column or a schema change.
const ContentDigestProvenanceKey = "content_digest"

// SelectedEPSSScoreDateProvenanceKey is the open provenance key carrying the
// selected EPSS observation's score date. The pinned SDK finding struct
// carries no typed score-date field (reducerderived/v1 findings.go names only
// epss_probability and epss_percentile), so this provenance entry is the only
// surface that marshals the date into the digest input.
const SelectedEPSSScoreDateProvenanceKey = "selected_epss_score_date"

// SupplyChainImpactContentDigest hashes everything a finding row asserts except
// what differs on every pass or every rescan without the finding changing: the
// intent id and cause, the generation id, the source fact ids the finding
// cites (a rescan mints new fact ids for identical records), and the selected
// EPSS score date (which differs on every rescan without the finding changing
// once the score is unchanged; the score itself stays covered through
// epss_probability and epss_percentile). The suppression
// state is inside it, so an operator copy flipping between accepted_risk and
// advisory_retracted is a change. An error while marshalling returns the empty
// digest, which the next pass reads as "changed".
func SupplyChainImpactContentDigest(write SupplyChainImpactWrite, finding scfinding.SupplyChainImpactFinding) string {
	return ContentDigestOf(SupplyChainImpactTypedPayload(write, finding))
}

// ContentDigestOf executes supply-chain reducer logic in the writer package.
func ContentDigestOf(payload reducerderivedv1.SupplyChainImpactFinding) string {
	payload.IntentID = ""
	payload.Cause = ""
	payload.GenerationID = ""
	payload.EvidenceFactIDs = nil
	_, hasScoreDate := payload.Provenance[SelectedEPSSScoreDateProvenanceKey]
	if hasDigestProvenanceKey(payload.Provenance) || hasScoreDate {
		trimmed := make(map[string]any, len(payload.Provenance))
		for key, value := range payload.Provenance {
			if !isDigestProvenanceKey(key) && key != SelectedEPSSScoreDateProvenanceKey {
				trimmed[key] = value
			}
		}
		payload.Provenance = trimmed
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// ChangedRow is what the writer remembers about a row it is about to upsert.
type ChangedRow struct {
	FactID    string
	StableKey string
	Digest    string // the full content digest; identityDigest leaves out EPSS and KEV (D7)
	CveID     string
	// advisoryID is the row's advisory id, carried so touchedGroupIDs can
	// name CVE-less groups (#10411). It never joins the CVE-keyed sets.
	AdvisoryID string
	// members is the advisory-group member id set of the finding (#10408):
	// the alias-connected component the finding's record belongs to. Nil on
	// ungrouped and quarantined findings, which keep per-record keys; the
	// set helpers fall back to the row's own id.
	Members []string
	// ident names the row's canonical key for the winners dirty log (#9805).
	Ident                            winners.WinnersDirtyIdentifier
	SuppressionState, identityDigest string // the written state (#10765); the D7 identity digest
	// evidenceFactIDs is the sorted evidence fact id set the row is written
	// with. Under the #11598 Option C amendment to #10880 Decision 4 it is no
	// longer secondary-compared in dirtyIdentifiersToCapture (daily EPSS
	// fact_id churn must not restage unchanged winners).
	EvidenceFactIDs []string
}

// PriorGenerationSupplyChainImpactSQL selects the scope's previous generation:
// the most recently activated generation other than the one being written that
// is or was active. A finding's fact id embeds its generation, so the first pass
// of a new generation finds none of its own rows; the previous generation, matched
// by stable key, is the baseline that tells a rescan which derived the same
// findings from one that changed something.
const PriorGenerationSupplyChainImpactSQL = `(
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.scope_id = $1
      AND generation.generation_id <> $2
      AND generation.status IN ('active', 'superseded')
    ORDER BY generation.activated_at DESC NULLS LAST, generation.ingested_at DESC
    LIMIT 1
)`

// ListSupplyChainImpactCVEIDsFactsLegQuery lists every CVE id the finding fact
// rows of the generation being written and of the previous generation name,
// tombstoned rows included, plus each row's advisory group member set (#10408).
// It is the transition leg of listSupplyChainImpactCVEIDsQuery (writer_retracted_keys.go):
// the facts a retraction tombstoned before the retracted-keys table existed.
// Arguments: $1 scope id, $2 generation id.
const ListSupplyChainImpactCVEIDsFactsLegQuery = `
SELECT DISTINCT COALESCE(payload ->> 'cve_id', ''),
       COALESCE(payload #>> '{provenance,advisory_group_members}', '[]')
FROM fact_records
WHERE fact_kind = '` + SupplyChainImpactFactKind + `'
  AND scope_id = $1
  AND generation_id IN ($2, ` + PriorGenerationSupplyChainImpactSQL + `)
`

// StoredFinding defines a supply-chain domain type in the writer package.
type StoredFinding struct {
	FactID       string
	GenerationID string
	StableKey    string
	Digest       string
	CveID        string
	// advisoryID is the stored row's advisory id, read so a retracted
	// CVE-less row still names the advisory group it touched (#10411).
	AdvisoryID   string
	FencingToken int64
	// members is the advisory-group member id set the stored row's
	// provenance carries (#10408). Nil when the finding was ungrouped.
	Members []string
	// suppressionState is the stored suppression_state, active if absent (#10765); identityDigest is provenance.identity_digest (D7), empty before it existed.
	SuppressionState, identityDigest string
	// evidenceFactIDs is the stored row's evidence fact id set, kept in the
	// stored-findings scan for parity with the frozen #10880 PR-C1b column
	// contract; #11598 Option C dropped its secondary comparison in
	// dirtyIdentifiersToCapture.
	EvidenceFactIDs []string
	// packageID, repositoryID and subjectDigest are the stored row's
	// canonical winners-key components: the pass's retraction stages the
	// keys it tombstones, so the upsert capture skips the keys the same
	// pass retires and one pass stages one dirty row per key (#11411).
	packageID, repositoryID, subjectDigest string
}

// makeScopedCVESet builds an O(1) lookup set for a scoped pass's stamped CVE
// ids (#9779, #11978). It returns nil for a full pass (len(scoped) == 0).
func makeScopedCVESet(scoped []string) map[string]struct{} {
	if len(scoped) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(scoped))
	for _, id := range scoped {
		set[id] = struct{}{}
	}
	return set
}

// inScopedCVESet reports whether a stored row's cveID falls within a pass's
// stamp. A full pass (scoped == nil) covers every row, including CVE-less
// advisory-only rows. A scoped pass covers only rows with a non-empty cveID
// present in scoped, matching retractSupersededSupplyChainImpactFindingsScopedQuery.
func inScopedCVESet(scoped map[string]struct{}, cveID string) bool {
	if scoped == nil {
		return true
	}
	if cveID == "" {
		return false
	}
	_, ok := scoped[cveID]
	return ok
}

// ChangedCVEIDs returns the sorted CVE ids a pass changed, unioned with the
// advisory-group member ids of the rows that changed (#10408): a merge or
// split must reopen the holders of every member, not only the surviving key.
//
// A rerun of a generation that already has rows of its own is judged against
// them, matched by fact id: a row is changed when it is new, revived, or differs
// in content, and a stored row the retraction will tombstone (not kept, not owned
// by a fresher fencing token, and inside scoped when non-empty) is changed. The
// first pass of a generation has no rows of its own, so it is judged against the
// previous generation's rows, matched by stable key: identical content is
// unchanged, and a finding the previous generation had and this one lacks (inside
// scoped when non-empty) is changed. retract is false for a partial-evidence
// pass, which retracts nothing and proves no removal.
func ChangedCVEIDs(rows []ChangedRow, stored []StoredFinding, generationID string, fencingToken int64, retract bool, scoped []string) []string {
	own := map[string]StoredFinding{}
	prior := map[string]StoredFinding{}
	for _, row := range stored {
		if row.GenerationID == generationID {
			own[row.FactID] = row
		} else {
			prior[row.StableKey] = row
		}
	}
	rerun := len(own) > 0
	changed := map[string]struct{}{}
	keepIDs := make(map[string]struct{}, len(rows))
	keepKeys := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		keepIDs[row.FactID] = struct{}{}
		keepKeys[row.StableKey] = struct{}{}
		var (
			base StoredFinding
			ok   bool
		)
		if rerun {
			base, ok = own[row.FactID]
		} else {
			base, ok = prior[row.StableKey]
		}
		if ok && base.Digest != "" && base.Digest == row.Digest {
			continue
		}
		addMemberIDs(changed, row.CveID, row.Members)
		if ok {
			// A rewritten row's old member set rides along: a holder
			// keyed by a departed member still needs reopening (#10408).
			addMemberIDs(changed, base.CveID, base.Members)
		}
	}
	if retract {
		scopedSet := makeScopedCVESet(scoped)
		if rerun {
			for factID, row := range own {
				if _, kept := keepIDs[factID]; kept || row.FencingToken > fencingToken || !inScopedCVESet(scopedSet, row.CveID) {
					continue
				}
				addMemberIDs(changed, row.CveID, row.Members)
			}
		} else {
			for key, row := range prior {
				if _, kept := keepKeys[key]; kept || !inScopedCVESet(scopedSet, row.CveID) {
					continue
				}
				addMemberIDs(changed, row.CveID, row.Members)
			}
		}
	}
	return sortedSetKeys(changed)
}

// DerivedCVEIDs returns the sorted CVE ids of every row a pass wrote plus
// every row its retraction will tombstone (#9740). The written set is the
// rows about to be upserted; the retracted set mirrors changedCVEIDs' keep
// logic AND the retraction statement's scope predicate, so the fan-out's
// disjoint compare sees exactly the rows the pass touched. It
// over-approximates only where the retraction itself is fenced: a stored row
// a fresher token protects is still reported, and the pass reruns instead of
// risking a missed reopen. That is the safe direction. A scoped pass reports
// inside its stamp only: rows outside it are never tombstoned.
func DerivedCVEIDs(rows []ChangedRow, stored []StoredFinding, generationID string, fencingToken int64, retract bool, scoped []string) []string {
	own := map[string]StoredFinding{}
	prior := map[string]StoredFinding{}
	for _, row := range stored {
		if row.GenerationID == generationID {
			own[row.FactID] = row
		} else {
			prior[row.StableKey] = row
		}
	}
	rerun := len(own) > 0
	derived := map[string]struct{}{}
	keepIDs := make(map[string]struct{}, len(rows))
	keepKeys := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		keepIDs[row.FactID] = struct{}{}
		keepKeys[row.StableKey] = struct{}{}
		if row.CveID != "" {
			derived[row.CveID] = struct{}{}
		}
	}
	if retract {
		scopedSet := makeScopedCVESet(scoped)
		if rerun {
			for factID, row := range own {
				if _, kept := keepIDs[factID]; kept || row.FencingToken > fencingToken || row.CveID == "" {
					continue
				}
				if inScopedCVESet(scopedSet, row.CveID) {
					derived[row.CveID] = struct{}{}
				}
			}
		} else {
			for key, row := range prior {
				if _, kept := keepKeys[key]; kept || row.CveID == "" {
					continue
				}
				if inScopedCVESet(scopedSet, row.CveID) {
					derived[row.CveID] = struct{}{}
				}
			}
		}
	}
	return sortedSetKeys(derived)
}

// TouchedGroupIDs returns the sorted advisory-group ids a pass changed
// (#10411), keyed by coalescedFindingGroupID so CVE-less groups are named
// by their advisory id. The change judgement mirrors changedCVEIDs exactly
// — new, revived, or content-different rows plus the stored rows the
// retraction tombstones (restricted to scoped when non-empty, #11978) — with
// one addition: a changed row that replaces a stored row of a different group
// touches the old group too, because the graph projection must also reconcile
// the group the row left. The CVE-keyed sets are untouched by this function.
func TouchedGroupIDs(rows []ChangedRow, stored []StoredFinding, generationID string, fencingToken int64, retract bool, scoped []string) []string {
	own := map[string]StoredFinding{}
	prior := map[string]StoredFinding{}
	for _, row := range stored {
		if row.GenerationID == generationID {
			own[row.FactID] = row
		} else {
			prior[row.StableKey] = row
		}
	}
	rerun := len(own) > 0
	touched := map[string]struct{}{}
	add := func(cveID string, advisoryID string) {
		if id := coalescedFindingGroupID(cveID, advisoryID); id != "" {
			touched[id] = struct{}{}
		}
	}
	keepIDs := make(map[string]struct{}, len(rows))
	keepKeys := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		keepIDs[row.FactID] = struct{}{}
		keepKeys[row.StableKey] = struct{}{}
		var (
			base StoredFinding
			ok   bool
		)
		if rerun {
			base, ok = own[row.FactID]
		} else {
			base, ok = prior[row.StableKey]
		}
		if ok && base.Digest != "" && base.Digest == row.Digest {
			continue
		}
		add(row.CveID, row.AdvisoryID)
		if ok {
			add(base.CveID, base.AdvisoryID)
			// Identity changed (D2, #10408): the row replaced a stored
			// row under a different group id or member set, so the old
			// and new member ids ride along as candidate prior groups.
			// A holder or projection keyed by a departed member still
			// re-derives; over-enqueue is a no-op reconcile. A digest
			// change with the same group and members (e.g. an
			// EPSS-only refresh) names nothing new.
			if coalescedFindingGroupID(row.CveID, row.AdvisoryID) != coalescedFindingGroupID(base.CveID, base.AdvisoryID) ||
				!memberSetsEqual(row.Members, base.Members) {
				addMemberIDs(touched, "", row.Members)
				addMemberIDs(touched, "", base.Members)
			}
		}
	}
	if retract {
		scopedSet := makeScopedCVESet(scoped)
		if rerun {
			for factID, row := range own {
				if _, kept := keepIDs[factID]; kept || row.FencingToken > fencingToken || !inScopedCVESet(scopedSet, row.CveID) {
					continue
				}
				add(row.CveID, row.AdvisoryID)
			}
		} else {
			for key, row := range prior {
				if _, kept := keepKeys[key]; kept || !inScopedCVESet(scopedSet, row.CveID) {
					continue
				}
				add(row.CveID, row.AdvisoryID)
			}
		}
	}
	return sortedSetKeys(touched)
}

// readSupplyChainImpactCVEIDs returns every CVE id the (scope, generation)'s
// finding rows name, sorted, unioned with the rows' advisory-group member
// sets (#10408).
func readSupplyChainImpactCVEIDs(ctx context.Context, tx SupplyChainImpactTx, scopeID, generationID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, ListSupplyChainImpactCVEIDsQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("read supply chain impact recovery cve ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := map[string]struct{}{}
	for rows.Next() {
		var id, membersRaw string
		if err := rows.Scan(&id, &membersRaw); err != nil {
			return nil, fmt.Errorf("scan supply chain impact recovery cve id: %w", err)
		}
		if id != "" {
			ids[id] = struct{}{}
		}
		members, err := ParseAdvisoryGroupMembers(membersRaw)
		if err != nil {
			return nil, fmt.Errorf("decode supply chain impact recovery members: %w", err)
		}
		for _, member := range members {
			ids[member] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate supply chain impact recovery cve ids: %w", err)
	}
	return sortedSetKeys(ids), nil
}

// ListSupplyChainImpactGroupIDsFactsLegQuery lists the (cve_id, advisory_id)
// pair of every finding fact row of the generation being written and of the
// previous generation, tombstoned rows included. It is the transition leg of
// listSupplyChainImpactGroupIDsQuery (writer_retracted_keys.go), the recovery
// companion of the CVE read for the advisory-group projection (#10411): a retry
// whose fan-out died with the previous attempt owes a projection for every group
// the scope's rows name, including CVE-less groups the CVE-only recovery read
// cannot name. Arguments: $1 scope id, $2 generation id.
const ListSupplyChainImpactGroupIDsFactsLegQuery = `
SELECT DISTINCT COALESCE(payload ->> 'cve_id', ''), COALESCE(payload ->> 'advisory_id', '')
FROM fact_records
WHERE fact_kind = '` + SupplyChainImpactFactKind + `'
  AND scope_id = $1
  AND generation_id IN ($2, ` + PriorGenerationSupplyChainImpactSQL + `)
`

// readSupplyChainImpactGroupIDs returns every coalesced advisory-group id
// the (scope, generation)'s finding rows name, sorted.
func readSupplyChainImpactGroupIDs(ctx context.Context, tx SupplyChainImpactTx, scopeID, generationID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, ListSupplyChainImpactGroupIDsQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("read supply chain impact recovery group ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := map[string]struct{}{}
	for rows.Next() {
		var cveID, advisoryID string
		if err := rows.Scan(&cveID, &advisoryID); err != nil {
			return nil, fmt.Errorf("scan supply chain impact recovery group id: %w", err)
		}
		if id := coalescedFindingGroupID(cveID, advisoryID); id != "" {
			ids[id] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate supply chain impact recovery group ids: %w", err)
	}
	return sortedSetKeys(ids), nil
}

// Member-set helpers (#10408) live in writer_group_members.go. The
// touched set stays keyed by
// coalesced group id per the #10411 contract; member ids ride changedCVEIDs
// and the recovery set (D2, see touchedGroupIDs above).
