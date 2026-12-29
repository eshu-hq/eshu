// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// AdvisoryRetractionRejected defines a supply-chain domain constant in the advisory package.
const

// AdvisoryRetractionRejected means every retracting source rejected the
// record (NVD vulnStatus Rejected, CVE Record Format REJECTED).
AdvisoryRetractionRejected = "rejected"

// AdvisoryRetractionWithdrawn defines a supply-chain domain constant in the advisory package.
const

// AdvisoryRetractionWithdrawn means every retracting source withdrew the
// record (an OSV record with a withdrawn timestamp).
AdvisoryRetractionWithdrawn = "withdrawn"

// AdvisoryRetractionRejectedAndWithdrawn defines a supply-chain domain constant in the advisory package.
const

// AdvisoryRetractionRejectedAndWithdrawn means the group mixes both.
AdvisoryRetractionRejectedAndWithdrawn = "rejected_and_withdrawn"

// advisoryRetractionCode reports whether a source retracted its advisory and
// how. Only two things retract: a status of "rejected" or "withdrawn"
// (case-insensitive, trimmed), or a non-empty OSV withdrawn timestamp. Any other
// status, including one this code has never seen, retracts nothing, so a new
// upstream status can hide no finding (#9695).
func advisoryRetractionCode(status string, withdrawnAt string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "rejected":
		return AdvisoryRetractionRejected
	case "withdrawn":
		return AdvisoryRetractionWithdrawn
	}
	if strings.TrimSpace(withdrawnAt) != "" {
		return AdvisoryRetractionWithdrawn
	}
	return ""
}

// retracted reports whether the observation's source retracted its advisory.
func (o AdvisoryProvenanceObservation) retracted() bool {
	return advisoryRetractionCode(o.Status, o.WithdrawnAt) != ""
}

// cleanReplacementIDs trims, drops blanks, and de-duplicates replacement ids,
// keeping source order.
func cleanReplacementIDs(ids []string) []string {
	var out []string
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// RecordsListingThePackage keeps the observations of the records that supplied an
// affected_package fact for this package. An OS-class finding judges retraction
// over them alone (#9914): a record that lists another package, or a cve-only NVD
// or GHSA record, supplies severity and sources but never said this package is
// affected, so it cannot keep a withdrawn assertion alive. The rule is per record:
// a second cve fact of the same AdvisoryID counts with no package fact of its own,
// as liveAdvisoryPackages reads it, so the answer does not depend on which of the
// two the package fact paired with. A group with nothing retracted returns without
// allocating: the answer is nil either way, and this runs once per finding.
func RecordsListingThePackage(observations []AdvisoryProvenanceObservation) []AdvisoryProvenanceObservation {
	if !slices.ContainsFunc(observations, AdvisoryProvenanceObservation.retracted) {
		return observations
	}
	listed := make([]AdvisoryProvenanceObservation, 0, len(observations))
	for _, observation := range observations {
		if slices.ContainsFunc(observations, func(other AdvisoryProvenanceObservation) bool {
			return other.AffectedFactID != "" && other.AdvisoryID == observation.AdvisoryID
		}) {
			listed = append(listed, observation)
		}
	}
	return listed
}

// RetractionFromObservations returns the retraction for one finding, or nil
// unless EVERY contributing source observation retracted. The list is the one
// selectAdvisoryProvenance consumes, so a source that supplied an
// affected_package with no usable vulnerability.cve fact (missing, or
// quarantined by a failed decode) is an observation with no status and counts
// as live: a rejection or withdrawal by one source must not hide a
// vulnerability another source still asserts, whatever the state of that
// source's CVE fact. A second affected_package of a source whose record retracted
// as a whole carries that lifecycle (retractedRecordOf), so it does not count as a
// live source here. The all-retracted check runs first and allocates nothing,
// because almost every finding is live and this runs once per finding.
func RetractionFromObservations(observations []AdvisoryProvenanceObservation) *finding.AdvisoryRetraction {
	if len(observations) == 0 {
		return nil
	}
	var rejected, withdrawn bool
	for _, observation := range observations {
		switch advisoryRetractionCode(observation.Status, observation.WithdrawnAt) {
		case AdvisoryRetractionRejected:
			rejected = true
		case AdvisoryRetractionWithdrawn:
			withdrawn = true
		default:
			return nil
		}
	}
	retraction := &finding.AdvisoryRetraction{
		Sources: make([]finding.AdvisoryRetractionSource, 0, len(observations)),
	}
	seen := make(map[string]struct{}, len(observations))
	var replaced []string
	for _, observation := range observations {
		source := finding.AdvisoryRetractionSource{
			Source:      observation.Source,
			AdvisoryID:  observation.AdvisoryID,
			Code:        advisoryRetractionCode(observation.Status, observation.WithdrawnAt),
			Status:      strings.TrimSpace(observation.Status),
			WithdrawnAt: strings.TrimSpace(observation.WithdrawnAt),
			ReplacedBy:  cleanReplacementIDs(observation.ReplacedBy),
		}
		// Two scopes can each carry the same source record; list it once.
		key := strings.Join([]string{source.Source, source.AdvisoryID, source.Code, source.Status, source.WithdrawnAt, strings.Join(source.ReplacedBy, ",")}, "\x1f")
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		replaced = append(replaced, source.ReplacedBy...)
		retraction.Sources = append(retraction.Sources, source)
	}
	sort.Slice(retraction.Sources, func(i, j int) bool {
		a, b := retraction.Sources[i], retraction.Sources[j]
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.AdvisoryID != b.AdvisoryID {
			return a.AdvisoryID < b.AdvisoryID
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Status != b.Status {
			return a.Status < b.Status
		}
		if a.WithdrawnAt != b.WithdrawnAt {
			return a.WithdrawnAt < b.WithdrawnAt
		}
		return strings.Join(a.ReplacedBy, ",") < strings.Join(b.ReplacedBy, ",")
	})
	switch {
	case rejected && withdrawn:
		retraction.ReasonCode = AdvisoryRetractionRejectedAndWithdrawn
	case rejected:
		retraction.ReasonCode = AdvisoryRetractionRejected
	default:
		retraction.ReasonCode = AdvisoryRetractionWithdrawn
	}
	retraction.ReplacedBy = payloadcore.UniqueSortedStrings(replaced)
	retraction.Reason = advisoryRetractionReason(retraction)
	return retraction
}

// advisoryRetractionReason words the retraction for a reader.
func advisoryRetractionReason(retraction *finding.AdvisoryRetraction) string {
	parts := make([]string, 0, len(retraction.Sources))
	for _, source := range retraction.Sources {
		parts = append(parts, source.Source+" "+source.Code+" "+source.AdvisoryID)
	}
	reason := "advisory retracted by its source: " + strings.Join(parts, "; ")
	if len(retraction.ReplacedBy) > 0 {
		reason += "; replaced by " + strings.Join(retraction.ReplacedBy, ", ")
	}
	return reason
}
