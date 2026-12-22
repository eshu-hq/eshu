// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	sourceSnapshotFamilyMarker    = "vulnerability.source_snapshot"
	sourceStateFamilyMarker       = "vulnerability.source_state"
	sourceStateOverflowMarker     = "vulnerability.source_state_overflow"
	sourceStateInvalidMarker      = "vulnerability.source_state_invalid"
	unsupportedTargetFamilyMarker = "vulnerability.unsupported_target"
)

type readinessSnapshotAccumulator struct {
	families            map[string]packet.EvidenceFamily
	targetIncomplete    bool
	incompleteReasons   []string
	sourceSnapshots     []packet.SourceSnapshot
	sourceStates        []packet.SourceState
	unsupportedTargets  []packet.UnsupportedTarget
	sourceStateInvalid  bool
	sourceStateOverflow bool
}

func newReadinessSnapshotAccumulator() *readinessSnapshotAccumulator {
	return &readinessSnapshotAccumulator{
		families: make(map[string]packet.EvidenceFamily, len(supplyChainImpactReadinessFamilies)),
	}
}

func (a *readinessSnapshotAccumulator) foldRows(rows db.Rows, freshnessCutoff time.Time) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var family string
		var factCount int
		var latest sql.NullTime
		var incompleteFlag sql.NullBool
		var reasons array.StringArray
		var sourceSnapshotsJSON sql.NullString
		var sourceStatesJSON sql.NullString
		var unsupportedTargetsJSON sql.NullString
		if err := rows.Scan(&family, &factCount, &latest, &incompleteFlag, &reasons, &sourceSnapshotsJSON, &sourceStatesJSON, &unsupportedTargetsJSON); err != nil {
			return fmt.Errorf("scan supply chain impact readiness row: %w", err)
		}
		switch family {
		case sourceSnapshotFamilyMarker:
			if incompleteFlag.Valid && incompleteFlag.Bool {
				a.targetIncomplete = true
				a.incompleteReasons = append(a.incompleteReasons, reasons...)
			}
			decodedSnapshots, err := decodeSourceSnapshots(sourceSnapshotsJSON)
			if err != nil {
				return err
			}
			a.sourceSnapshots = append(a.sourceSnapshots, packet.AgeSourceSnapshots(decodedSnapshots, freshnessCutoff)...)
		case sourceStateInvalidMarker:
			if incompleteFlag.Valid && incompleteFlag.Bool {
				a.sourceStateInvalid = true
			}
		case sourceStateOverflowMarker:
			if incompleteFlag.Valid && incompleteFlag.Bool {
				a.sourceStateOverflow = true
			}
		case sourceStateFamilyMarker:
			decodedStates, err := packet.DecodeSourceStates(sourceStatesJSON)
			if err != nil {
				return err
			}
			if incompleteFlag.Valid && incompleteFlag.Bool {
				a.targetIncomplete = true
				a.incompleteReasons = append(a.incompleteReasons, reasons...)
			} else if packet.SourceStatesSkipped(decodedStates) {
				a.incompleteReasons = append(a.incompleteReasons, reasons...)
			}
			a.sourceStates = append(a.sourceStates, packet.AgeSourceStates(decodedStates, freshnessCutoff)...)
		case unsupportedTargetFamilyMarker:
			decodedTargets, err := decodeUnsupportedTargets(unsupportedTargetsJSON)
			if err != nil {
				return err
			}
			a.unsupportedTargets = append(a.unsupportedTargets, decodedTargets...)
		default:
			existing, ok := a.families[family]
			if !ok {
				existing = packet.EvidenceFamily{Family: family}
			}
			existing.FactCount += factCount
			if latest.Valid {
				latestUTC := latest.Time.UTC()
				if existing.LatestObservedAt == "" || latestUTC.Format(time.RFC3339) > existing.LatestObservedAt {
					existing.LatestObservedAt = latestUTC.Format(time.RFC3339)
					if latestUTC.After(freshnessCutoff) {
						existing.Freshness = packet.FreshnessLabelFresh
					} else {
						existing.Freshness = packet.FreshnessLabelStale
					}
				}
			}
			a.families[family] = existing
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read supply chain impact readiness: %w", err)
	}
	return nil
}

// checkFailClosed enforces deterministic fail-closed precedence in Go after
// folding a statement's rows: malformed target config always precedes >200
// target overflow, independent of SQL row arrival order (#13165).
func (a *readinessSnapshotAccumulator) checkFailClosed() error {
	if a.sourceStateInvalid {
		return ErrReadinessSourceTargetsMalformed
	}
	if a.sourceStateOverflow {
		return ErrReadinessSourceTargetsOverflow
	}
	return nil
}

func (a *readinessSnapshotAccumulator) finalize() packet.ReadinessSnapshot {
	// A hint-skipped fetch leaves the active facts old, so freshness for the
	// advisory families and the NVD snapshot comes from the source state's last
	// successful fetch (#9694).
	packet.FreshenFamiliesFromFetch(a.families, a.sourceStates)
	a.sourceSnapshots = packet.FreshenSnapshotsFromFetch(a.sourceSnapshots, a.sourceStates)
	sortReadinessSourceStates(a.sourceStates)
	sortReadinessUnsupportedTargets(a.unsupportedTargets)

	sources := make([]packet.EvidenceFamily, 0, len(a.families))
	for _, family := range supplyChainImpactReadinessFamilies {
		entry, ok := a.families[family]
		if !ok || entry.FactCount == 0 {
			continue
		}
		if entry.Freshness == "" {
			entry.Freshness = packet.FreshnessLabelUnknown
		}
		sources = append(sources, entry)
	}

	return packet.ReadinessSnapshot{
		EvidenceSources:    sources,
		SourceSnapshots:    a.sourceSnapshots,
		SourceStates:       a.sourceStates,
		UnsupportedTargets: a.unsupportedTargets,
		TargetIncomplete:   a.targetIncomplete,
		IncompleteReasons:  packet.UniqueSortedReadinessStrings(a.incompleteReasons),
	}
}

func sortReadinessSourceStates(states []packet.SourceState) {
	if len(states) <= 1 {
		return
	}
	sort.SliceStable(states, func(i, j int) bool {
		if states[i].Source != states[j].Source {
			return states[i].Source < states[j].Source
		}
		if states[i].Ecosystem != states[j].Ecosystem {
			return states[i].Ecosystem < states[j].Ecosystem
		}
		if states[i].ScopeID != states[j].ScopeID {
			return states[i].ScopeID < states[j].ScopeID
		}
		return states[i].CollectorInstanceID < states[j].CollectorInstanceID
	})
}

func sortReadinessUnsupportedTargets(targets []packet.UnsupportedTarget) {
	if len(targets) <= 1 {
		return
	}
	lessNullsLast := func(a, b string) (bool, bool) {
		if a == b {
			return false, false
		}
		if a == "" {
			return false, true
		}
		if b == "" {
			return true, true
		}
		return a < b, true
	}
	sort.SliceStable(targets, func(i, j int) bool {
		for _, pair := range [][2]string{
			{targets[i].TargetKind, targets[j].TargetKind},
			{targets[i].Reason, targets[j].Reason},
			{targets[i].Ecosystem, targets[j].Ecosystem},
			{targets[i].LockfileFlavor, targets[j].LockfileFlavor},
			{targets[i].FeatureToken, targets[j].FeatureToken},
		} {
			if less, decided := lessNullsLast(pair[0], pair[1]); decided {
				return less
			}
		}
		return false
	})
}

func decodeSourceSnapshots(raw sql.NullString) ([]packet.SourceSnapshot, error) {
	if !raw.Valid || raw.String == "" {
		return nil, nil
	}
	var snapshots []packet.SourceSnapshot
	if err := json.Unmarshal([]byte(raw.String), &snapshots); err != nil {
		return nil, fmt.Errorf("decode vulnerability source snapshot metadata: %w", err)
	}
	return snapshots, nil
}

func decodeUnsupportedTargets(raw sql.NullString) ([]packet.UnsupportedTarget, error) {
	if !raw.Valid || raw.String == "" {
		return nil, nil
	}
	var targets []packet.UnsupportedTarget
	if err := json.Unmarshal([]byte(raw.String), &targets); err != nil {
		return nil, fmt.Errorf("decode vulnerability unsupported target metadata: %w", err)
	}
	return targets, nil
}
