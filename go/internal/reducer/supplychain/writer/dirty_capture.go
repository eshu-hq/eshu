// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
)

// DirtyIdentifiersToCapture returns the distinct identifiers of the rows a pass
// is about to write that are new or changed, in row order. A rerun of a
// generation that already has rows of its own is judged against them, matched
// by fact id: a row is skipped when the pass's own generation already holds
// that fact id with an equal, non-empty content digest. A rewrite of identical
// content leaves every semantic input of the winners select unchanged (fact id,
// scope, generation and tombstone state are fixed by the fact id; every
// semantic payload field is inside the digest). Under the #11598 Option C
// arbiter amendment to #10880 Decision 4, evidence_fact_ids is no longer
// secondary-compared here: daily enrichment rescans mint new fact_ids for
// unchanged scores, and staging winner recaptures on evidence_fact_ids alone
// amplified re-marks across duplicate copies. supports.payload stays fresh for
// Explain while winners.payload accepts staleness on evidence_fact_ids and
// provenance.selected_epss_score_date until the next semantic change;
// AuditWinners masks those two provenance fields so steady-state Audits keep
// Repairs=0. The first pass of a generation has no rows of its own, so it is
// judged against the scope's previous generation, matched by stable key
// (#11414): identical content re-proves an already-computed winner and stages
// nothing, instead of re-staging the whole window on every re-match. The
// baseline switch mirrors changedCVEIDs: once the generation has rows of its
// own they are the baseline and the previous generation is not consulted.
func DirtyIdentifiersToCapture(rows []ChangedRow, stored []StoredFinding, generationID string) []winners.WinnersDirtyIdentifier {
	own := make(map[string]StoredFinding, len(stored))
	prior := make(map[string]StoredFinding, len(stored))
	for _, row := range stored {
		if row.GenerationID == generationID {
			own[row.FactID] = row
		} else {
			prior[row.StableKey] = row
		}
	}
	rerun := len(own) > 0
	seen := make(map[winners.WinnersDirtyIdentifier]struct{}, len(rows))
	var out []winners.WinnersDirtyIdentifier
	for _, row := range rows {
		if rerun {
			if base, ok := own[row.FactID]; ok && base.Digest != "" && base.Digest == row.Digest {
				continue
			}
		} else if base, ok := prior[row.StableKey]; ok && base.Digest != "" && base.Digest == row.Digest {
			continue
		}
		if _, dup := seen[row.Ident]; dup {
			continue
		}
		seen[row.Ident] = struct{}{}
		out = append(out, row.Ident)
	}
	return out
}

// excludeRetiredWinnersDirtyIdentifiers drops the identifiers this pass's own
// retraction stages (#11411): one pass stages one dirty row per key. The
// retired set mirrors the retraction's tombstone predicate exactly
// (retractSupersededSupplyChainImpactFindingsQuery and its scoped twin: same
// generation, fact id outside the pass's keep set, stored fencing token at or
// below the pass's, and, on a scoped pass, a cve id inside the stamp), so a
// key the capture drops is always staged by the retraction in the same
// transaction. A partial-evidence pass retracts nothing, so it excludes
// nothing: the flag must match the retraction gate in
// commitSupplyChainImpactRows.
func excludeRetiredWinnersDirtyIdentifiers(idents []winners.WinnersDirtyIdentifier, stored []StoredFinding, keep []string, generationID string, fencingToken int64, partialEvidence bool, scopedCVEIDs []string) []winners.WinnersDirtyIdentifier {
	if len(idents) == 0 || partialEvidence {
		return idents
	}
	kept := make(map[string]struct{}, len(keep))
	for _, id := range keep {
		kept[id] = struct{}{}
	}
	var scoped map[string]struct{}
	if len(scopedCVEIDs) > 0 {
		scoped = make(map[string]struct{}, len(scopedCVEIDs))
		for _, id := range scopedCVEIDs {
			scoped[id] = struct{}{}
		}
	}
	retired := make(map[winners.WinnersDirtyIdentifier]struct{})
	for _, row := range stored {
		if row.GenerationID != generationID {
			continue
		}
		if _, ok := kept[row.FactID]; ok {
			continue
		}
		if row.FencingToken > fencingToken {
			continue
		}
		if scoped != nil {
			if _, ok := scoped[row.CveID]; !ok {
				continue
			}
		}
		retired[storedWinnersDirtyIdentifier(row)] = struct{}{}
	}
	if len(retired) == 0 {
		return idents
	}
	out := make([]winners.WinnersDirtyIdentifier, 0, len(idents))
	for _, ident := range idents {
		if _, ok := retired[ident]; ok {
			continue
		}
		out = append(out, ident)
	}
	return out
}

// storedWinnersDirtyIdentifier names the canonical winners key of a stored
// finding row with the same empty-string and first-component rules as
// dirtyIdentifierOf, so the upsert capture and the retraction stage the same
// key for the same row (#11411).
func storedWinnersDirtyIdentifier(row StoredFinding) winners.WinnersDirtyIdentifier {
	c0 := row.CveID
	if c0 == "" {
		c0 = row.AdvisoryID
	}
	return winners.WinnersDirtyIdentifier{
		PackageID:     row.packageID,
		RepositoryID:  row.repositoryID,
		SubjectDigest: row.subjectDigest,
		C0:            c0,
		AdvisoryID:    row.AdvisoryID,
	}
}
