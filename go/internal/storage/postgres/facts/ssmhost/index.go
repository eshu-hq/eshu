// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"fmt"
	"sort"
	"time"

	factsssm "github.com/eshu-hq/eshu/go/internal/contract/aws/ssmhost"
	factdecode "github.com/eshu-hq/eshu/go/internal/contract/fact/decode"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

const preferredPlatformSource = "ssm_inventory"

// HostInventory wraps one host's decoded SSM observations and stream verdicts
// with fail-closed accessors for downstream package/vulnerability matching.
type HostInventory struct {
	factsssm.HostStreamAssessment
}

// HostKey returns the canonical four-part host identity key for h.Host.
func (h HostInventory) HostKey() string {
	return factsssm.HostKey(h.Host)
}

// IsFreshCompleteCapture reports whether h has a complete, non-stale
// aws_ssm_host_application capture within the assessed age budget.
func (h HostInventory) IsFreshCompleteCapture() bool {
	return h.AppVerdict.Complete && !h.AppVerdict.Stale
}

// HasPairedPlatform reports whether at least one non-conflicted platform
// evidence source falls within the cross-type skew budget.
func (h HostInventory) HasPairedPlatform() bool {
	return len(h.PairedPlatformSources) > 0
}

// FreshApplications returns decoded non-tombstone application observations when
// h.IsFreshCompleteCapture() holds, and nil otherwise so aged or mixed captures
// fail closed.
func (h HostInventory) FreshApplications() []factsssm.ApplicationObservation {
	if !h.IsFreshCompleteCapture() {
		return nil
	}
	return append([]factsssm.ApplicationObservation(nil), h.Apps...)
}

// CoherentApplications returns decoded non-tombstone application observations
// whenever h.AppVerdict represents a coherent capture (complete or
// coherent-but-stale), returning nil for absent or mixed-capture streams.
func (h HostInventory) CoherentApplications() []factsssm.ApplicationObservation {
	if !h.AppVerdict.Complete && !h.AppVerdict.Stale {
		return nil
	}
	return append([]factsssm.ApplicationObservation(nil), h.Apps...)
}

// BestPlatform selects the highest-priority non-conflicted, complete, fresh
// platform observation, preferring paired sources and ssm_inventory provenance.
func (h HostInventory) BestPlatform() (factsssm.PlatformObservation, bool) {
	return h.selectPlatform(false)
}

// CoherentPlatform selects the highest-priority non-conflicted complete platform
// observation, allowing stale captures when allowStale-tolerant readers need
// distro/OS identity alongside explicit staleness verdicts.
func (h HostInventory) CoherentPlatform() (factsssm.PlatformObservation, bool) {
	return h.selectPlatform(true)
}

func (h HostInventory) selectPlatform(allowStale bool) (factsssm.PlatformObservation, bool) {
	conflicted := make(map[string]struct{}, len(h.ConflictedPlatformSources))
	for _, src := range h.ConflictedPlatformSources {
		conflicted[src] = struct{}{}
	}

	type candidate struct {
		source  string
		paired  bool
		fresh   bool
		verdict cloud.SSMHostStreamAssessment
	}
	var candidates []candidate
	for source, verdict := range h.PlatformVerdicts {
		if _, isConflicted := conflicted[source]; isConflicted {
			continue
		}
		if allowStale {
			if !verdict.Complete && !verdict.Stale {
				continue
			}
		} else if !verdict.Complete || verdict.Stale {
			continue
		}
		candidates = append(candidates, candidate{
			source:  source,
			paired:  h.PairedPlatformSources[source],
			fresh:   !verdict.Stale,
			verdict: verdict,
		})
	}
	if len(candidates) == 0 {
		return factsssm.PlatformObservation{}, false
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].paired != candidates[j].paired {
			return candidates[i].paired
		}
		if candidates[i].fresh != candidates[j].fresh {
			return candidates[i].fresh
		}
		iPref := candidates[i].source == preferredPlatformSource
		jPref := candidates[j].source == preferredPlatformSource
		if iPref != jPref {
			return iPref
		}
		return candidates[i].source < candidates[j].source
	})

	winningSource := candidates[0].source
	var matching []factsssm.PlatformObservation
	for _, obs := range h.Platforms {
		if obs.SourceType == winningSource {
			matching = append(matching, obs)
		}
	}
	if len(matching) == 0 {
		return factsssm.PlatformObservation{}, false
	}
	sort.Slice(matching, func(i, j int) bool {
		return matching[i].FactID < matching[j].FactID
	})
	return matching[len(matching)-1], true
}

// InventoryIndex holds deterministically ordered HostInventory assessments
// keyed by ssmhost.HostKey plus any input_invalid quarantined facts encountered.
type InventoryIndex struct {
	Hosts       []HostInventory
	ByHostKey   map[string]HostInventory
	Quarantined []factdecode.QuarantinedFact
}

// Get returns the assessed inventory for host if present in the index.
func (idx InventoryIndex) Get(host cloud.SSMHostTuple) (HostInventory, bool) {
	inv, ok := idx.ByHostKey[factsssm.HostKey(host)]
	return inv, ok
}

// PartitionEnvelopes splits and deterministically sorts SSM application and
// platform envelopes while rejecting unrelated fact kinds.
func PartitionEnvelopes(envelopes []facts.Envelope) ([]facts.Envelope, []facts.Envelope, error) {
	sorted := append([]facts.Envelope(nil), envelopes...)
	sortEnvelopesDeterministically(sorted)

	var apps []facts.Envelope
	var platforms []facts.Envelope
	for _, env := range sorted {
		switch env.FactKind {
		case cloud.SSMHostApplicationFactKind:
			apps = append(apps, env)
		case cloud.SSMHostPlatformFactKind:
			platforms = append(platforms, env)
		default:
			return nil, nil, fmt.Errorf("ssmhost: unexpected fact kind %q", env.FactKind)
		}
	}
	return apps, platforms, nil
}

// HostTuplesFromEnvelopes decodes active SSM application/platform envelopes via
// go/internal/contract/aws/ssmhost and returns sorted unique host tuples alongside
// any quarantined malformed facts. Tombstones are skipped cleanly.
func HostTuplesFromEnvelopes(envelopes []facts.Envelope) ([]cloud.SSMHostTuple, []factdecode.QuarantinedFact, error) {
	appEnvs, platEnvs, err := PartitionEnvelopes(envelopes)
	if err != nil {
		return nil, nil, err
	}
	apps, platforms, quarantined, err := factsssm.ExtractObservations(envelopeViews(appEnvs), envelopeViews(platEnvs))
	if err != nil {
		return nil, nil, err
	}
	var hosts []cloud.SSMHostTuple
	for _, app := range apps {
		if app.Tombstone {
			continue
		}
		hosts = append(hosts, app.HostTuple())
	}
	for _, plat := range platforms {
		if plat.Tombstone {
			continue
		}
		hosts = append(hosts, plat.HostTuple())
	}
	sortQuarantinedDeterministically(quarantined)
	return normalizeHosts(hosts), quarantined, nil
}

// BuildInventoryIndex decodes envelopes through go/internal/contract/aws/ssmhost,
// assesses each host's stream freshness/completeness/coherence under bounds and
// now, and returns a deterministic InventoryIndex keyed by HostKey.
func BuildInventoryIndex(
	envelopes []facts.Envelope,
	bounds factsssm.Bounds,
	now time.Time,
) (InventoryIndex, error) {
	if err := bounds.Validate(); err != nil {
		return InventoryIndex{}, err
	}
	appEnvs, platEnvs, err := PartitionEnvelopes(envelopes)
	if err != nil {
		return InventoryIndex{}, err
	}
	apps, platforms, quarantined, err := factsssm.ExtractObservations(envelopeViews(appEnvs), envelopeViews(platEnvs))
	if err != nil {
		return InventoryIndex{}, err
	}
	assessed, err := factsssm.AssessHosts(apps, platforms, bounds, now)
	if err != nil {
		return InventoryIndex{}, err
	}

	sortQuarantinedDeterministically(quarantined)
	hosts := make([]HostInventory, 0, len(assessed))
	byKey := make(map[string]HostInventory, len(assessed))
	for _, item := range assessed {
		sort.Slice(item.Apps, func(i, j int) bool {
			return item.Apps[i].FactID < item.Apps[j].FactID
		})
		sort.Slice(item.Platforms, func(i, j int) bool {
			return item.Platforms[i].FactID < item.Platforms[j].FactID
		})
		inv := HostInventory{HostStreamAssessment: item}
		hosts = append(hosts, inv)
		byKey[inv.HostKey()] = inv
	}
	return InventoryIndex{
		Hosts:       hosts,
		ByHostKey:   byKey,
		Quarantined: quarantined,
	}, nil
}

// envelopeViews converts durable fact envelopes into the narrow Layer-0 view
// the contract extraction reads.
func envelopeViews(envelopes []facts.Envelope) []factsssm.EnvelopeView {
	views := make([]factsssm.EnvelopeView, 0, len(envelopes))
	for _, env := range envelopes {
		views = append(views, factsssm.EnvelopeView{
			FactID:      env.FactID,
			FactKind:    env.FactKind,
			ObservedAt:  env.ObservedAt,
			Payload:     env.Payload,
			IsTombstone: env.IsTombstone,
		})
	}
	return views
}

func sortEnvelopesDeterministically(envelopes []facts.Envelope) {
	sort.Slice(envelopes, func(i, j int) bool {
		if envelopes[i].FactID != envelopes[j].FactID {
			return envelopes[i].FactID < envelopes[j].FactID
		}
		if envelopes[i].ScopeID != envelopes[j].ScopeID {
			return envelopes[i].ScopeID < envelopes[j].ScopeID
		}
		if envelopes[i].GenerationID != envelopes[j].GenerationID {
			return envelopes[i].GenerationID < envelopes[j].GenerationID
		}
		return envelopes[i].StableFactKey < envelopes[j].StableFactKey
	})
}

func sortQuarantinedDeterministically(quarantined []factdecode.QuarantinedFact) {
	sort.Slice(quarantined, func(i, j int) bool {
		if quarantined[i].FactID != quarantined[j].FactID {
			return quarantined[i].FactID < quarantined[j].FactID
		}
		if quarantined[i].FactKind != quarantined[j].FactKind {
			return quarantined[i].FactKind < quarantined[j].FactKind
		}
		return quarantined[i].Field < quarantined[j].Field
	})
}
