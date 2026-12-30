// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"fmt"
	"sort"
	"strings"
	"time"

	factdecode "github.com/eshu-hq/eshu/go/internal/contract/fact/decode"
)

const (
	// ApplicationFactKind identifies one allowlisted AWS:Application inventory
	// row for one EC2 managed node in one dated capture.
	ApplicationFactKind = "aws_ssm_host_application"

	// PlatformFactKind identifies the platform observation for one EC2
	// managed node.
	PlatformFactKind = "aws_ssm_host_platform"
)

// EnvelopeView is the narrow Layer-0 view of one admitted SSM host fact that the
// decoders and extraction read: identity, kind, observation time, tombstone
// flag, and payload. Callers convert their durable fact envelope into this
// shape at the boundary so this package stays dependency-neutral.
type EnvelopeView struct {
	FactID      string
	FactKind    string
	ObservedAt  time.Time
	Payload     map[string]any
	IsTombstone bool
}

// SkipTombstone is the completion-log skip reason for a tombstoned SSM fact.
const SkipTombstone = "tombstone"

const (
	sourceOrderKeyTimestampLayout = "2006-01-02T15:04:05.000000000Z"
	sourceOrderKeySeparator       = "|"
	skipTombstone                 = SkipTombstone
)

// Bounds carries the freshness configuration one SSM host projection is
// assessed under.
type Bounds struct {
	MaxCaptureAge             time.Duration
	MaxCrossTypeSkew          time.Duration
	MaxPlatformObservationAge time.Duration
}

// Validate fails closed unless every bound is positive and the skew bound
// sits within the capture-age bound.
func (b Bounds) Validate() error {
	if b.MaxCaptureAge <= 0 {
		return fmt.Errorf("ssm host projection: max capture age must be positive")
	}
	if b.MaxCrossTypeSkew <= 0 {
		return fmt.Errorf("ssm host projection: max cross-type skew must be positive")
	}
	if b.MaxCrossTypeSkew > b.MaxCaptureAge {
		return fmt.Errorf("ssm host projection: max cross-type skew %v exceeds max capture age %v", b.MaxCrossTypeSkew, b.MaxCaptureAge)
	}
	if b.MaxPlatformObservationAge <= 0 {
		return fmt.Errorf("ssm host projection: max platform observation age must be positive")
	}
	return nil
}

// HostKey encodes one EC2 managed-node observation boundary for grouping.
func HostKey(host HostTuple) string {
	return strings.Join([]string{host.Partition, host.AccountID, host.Region, host.InstanceID}, "\x00")
}

// ApplicationObservation pairs a decoded application row with the envelope
// provenance the row builder stamps onto the graph row.
type ApplicationObservation struct {
	Application
	FactID         string
	Tombstone      bool
	SourceOrderKey string
}

// PlatformObservation pairs a decoded platform observation with the envelope
// provenance the row builder stamps onto the graph row.
type PlatformObservation struct {
	Platform
	FactID         string
	Tombstone      bool
	SourceOrderKey string
}

// HostStreamAssessment holds the typed decoded observations and stream
// freshness/coherence verdicts for one EC2 managed node.
type HostStreamAssessment struct {
	Host                      HostTuple
	Apps                      []ApplicationObservation
	Platforms                 []PlatformObservation
	AppVerdict                StreamAssessment
	PlatformVerdicts          map[string]StreamAssessment
	ConflictedPlatformSources []string
	PairedPlatformSources     map[string]bool
	Skipped                   map[string]int
}

// ExtractObservations decodes admitted SSM fact envelopes into typed
// observations.
func ExtractObservations(appEnvelopes, platformEnvelopes []EnvelopeView) ([]ApplicationObservation, []PlatformObservation, []factdecode.QuarantinedFact, error) {
	var apps []ApplicationObservation
	var platforms []PlatformObservation
	var quarantined []factdecode.QuarantinedFact
	for _, env := range appEnvelopes {
		if env.FactKind != ApplicationFactKind {
			continue
		}
		app, err := DecodeApplication(env)
		if err != nil {
			quarantined, err = partitionFailure(quarantined, env, err)
			if err != nil {
				return nil, nil, nil, err
			}
			continue
		}
		apps = append(apps, ApplicationObservation{
			Application:    app,
			FactID:         env.FactID,
			Tombstone:      env.IsTombstone,
			SourceOrderKey: envelopeSourceOrderKey(env),
		})
	}
	for _, env := range platformEnvelopes {
		if env.FactKind != PlatformFactKind {
			continue
		}
		platform, err := DecodePlatform(env)
		if err != nil {
			quarantined, err = partitionFailure(quarantined, env, err)
			if err != nil {
				return nil, nil, nil, err
			}
			continue
		}
		platforms = append(platforms, PlatformObservation{
			Platform:       platform,
			FactID:         env.FactID,
			Tombstone:      env.IsTombstone,
			SourceOrderKey: envelopeSourceOrderKey(env),
		})
	}
	return apps, platforms, quarantined, nil
}

// AssessHosts validates bounds, groups decoded observations by HostKey
// (skipping tombstones), and evaluates application/platform stream coherence,
// freshness, and cross-type skew deterministically in HostKey order.
func AssessHosts(
	apps []ApplicationObservation,
	platforms []PlatformObservation,
	bounds Bounds,
	now time.Time,
) ([]HostStreamAssessment, error) {
	if err := bounds.Validate(); err != nil {
		return nil, err
	}
	out, _ := AssessHostsWithSkipped(apps, platforms, bounds, now)
	return out, nil
}

// AssessHostsWithSkipped groups and assesses per-host SSM streams and returns
// both the ordered per-host assessments and the aggregate skipped-fact tally.
func AssessHostsWithSkipped(
	apps []ApplicationObservation,
	platforms []PlatformObservation,
	bounds Bounds,
	now time.Time,
) ([]HostStreamAssessment, map[string]int) {
	byHost, keys, skipped := groupHostWork(apps, platforms)
	out := make([]HostStreamAssessment, 0, len(keys))
	for _, key := range keys {
		assessed, _, _ := assessOneHost(byHost[key], bounds, now)
		out = append(out, assessed)
	}
	return out, skipped
}

func envelopeSourceOrderKey(env EnvelopeView) string {
	return env.ObservedAt.UTC().Format(sourceOrderKeyTimestampLayout) + sourceOrderKeySeparator + env.FactID
}

func partitionFailure(quarantined []factdecode.QuarantinedFact, env EnvelopeView, err error) ([]factdecode.QuarantinedFact, error) {
	quarantinedFact, ok, fatal := factdecode.PartitionFailure(env.FactID, env.FactKind, err)
	if fatal != nil {
		return nil, fmt.Errorf("partition ssm host decode failure: %w", fatal)
	}
	if ok {
		quarantined = append(quarantined, quarantinedFact)
	}
	return quarantined, nil
}

type hostWork struct {
	host      HostTuple
	apps      []ApplicationObservation
	platforms []PlatformObservation
	skipped   map[string]int
}

func workFor(byHost map[string]*hostWork, host HostTuple) *hostWork {
	key := HostKey(host)
	work, ok := byHost[key]
	if !ok {
		work = &hostWork{host: host, skipped: map[string]int{}}
		byHost[key] = work
	}
	return work
}

func groupHostWork(
	apps []ApplicationObservation,
	platforms []PlatformObservation,
) (map[string]*hostWork, []string, map[string]int) {
	skipped := map[string]int{}
	byHost := map[string]*hostWork{}
	for _, app := range apps {
		work := workFor(byHost, app.HostTuple())
		if app.Tombstone {
			work.skipped[skipTombstone]++
			skipped[skipTombstone]++
			continue
		}
		work.apps = append(work.apps, app)
	}
	for _, platform := range platforms {
		work := workFor(byHost, platform.HostTuple())
		if platform.Tombstone {
			work.skipped[skipTombstone]++
			skipped[skipTombstone]++
			continue
		}
		work.platforms = append(work.platforms, platform)
	}
	keys := make([]string, 0, len(byHost))
	for key := range byHost {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return byHost, keys, skipped
}

func assessOneHost(
	work *hostWork,
	bounds Bounds,
	now time.Time,
) (HostStreamAssessment, map[string][]PlatformObservation, []string) {
	assessed := HostStreamAssessment{
		Host:                  work.host,
		Apps:                  work.apps,
		Platforms:             work.platforms,
		PlatformVerdicts:      map[string]StreamAssessment{},
		PairedPlatformSources: map[string]bool{},
		Skipped:               work.skipped,
	}
	assessed.AppVerdict = AssessApplicationStream(applicationViewRows(work.apps), now, bounds.MaxCaptureAge)
	platformBySource := groupPlatformsBySource(work.platforms)
	sources := make([]string, 0, len(platformBySource))
	for source := range platformBySource {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	for _, source := range sources {
		if PlatformContentConflict(platformBySource[source]) {
			assessed.ConflictedPlatformSources = append(assessed.ConflictedPlatformSources, source)
			assessed.PlatformVerdicts[source] = StreamAssessment{Reason: "conflicting platform observations stay unresolved"}
			continue
		}
		verdict := assessPlatformSource(platformBySource[source], now, bounds)
		assessed.PlatformVerdicts[source] = verdict
		if !verdict.Complete || !assessed.AppVerdict.Complete {
			continue
		}
		if SkewPairs(assessed.AppVerdict.CaptureTime, verdict.CaptureTime, bounds.MaxCrossTypeSkew) {
			assessed.PairedPlatformSources[source] = true
		}
	}
	return assessed, platformBySource, sources
}

func applicationViewRows(apps []ApplicationObservation) []ApplicationViewRow {
	rows := make([]ApplicationViewRow, 0, len(apps))
	for _, app := range apps {
		rows = append(rows, ApplicationViewRow{
			Host:        app.HostTuple(),
			CaptureTime: app.CaptureTime,
			RowHash:     CanonicalApplicationRowHash(app.Application),
		})
	}
	return rows
}

func groupPlatformsBySource(platforms []PlatformObservation) map[string][]PlatformObservation {
	grouped := map[string][]PlatformObservation{}
	for _, platform := range platforms {
		grouped[platform.SourceType] = append(grouped[platform.SourceType], platform)
	}
	return grouped
}

// PlatformContentConflict reports whether one host and provenance carries
// conflicting platform content in one generation.
func PlatformContentConflict(platforms []PlatformObservation) bool {
	first := platforms[0]
	for _, other := range platforms[1:] {
		if deref(other.PlatformType) != deref(first.PlatformType) ||
			deref(other.PlatformName) != deref(first.PlatformName) ||
			deref(other.PlatformVersion) != deref(first.PlatformVersion) {
			return true
		}
	}
	return false
}

func assessPlatformSource(platforms []PlatformObservation, now time.Time, bounds Bounds) StreamAssessment {
	rows := make([]PlatformViewRow, 0, len(platforms))
	for _, platform := range platforms {
		rows = append(rows, PlatformViewRow{
			Host:            platform.HostTuple(),
			SourceType:      platform.SourceType,
			CaptureTime:     deref(platform.CaptureTime),
			ObservationTime: platform.ObservationTime,
		})
	}
	return AssessPlatformStream(rows, now, bounds.MaxCaptureAge, bounds.MaxPlatformObservationAge)
}
