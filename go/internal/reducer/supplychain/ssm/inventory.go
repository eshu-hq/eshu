// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssm

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	ssmhostreducer "github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

const (
	// SubjectKindEC2Instance identifies an AWS EC2 managed node anchored by SSM inventory.
	SubjectKindEC2Instance = "ec2_instance"
	// RuntimeReachabilitySSMHost labels findings anchored to coherent SSM host inventory.
	RuntimeReachabilitySSMHost = "ssm_host"
)

// DefaultBounds returns the default capture, skew, and observation freshness
// bounds used when evaluating SSM host inventory for supply-chain impact.
func DefaultBounds() ssmhostreducer.Bounds {
	return ssmhostreducer.Bounds{
		MaxCaptureAge:             24 * time.Hour,
		MaxCrossTypeSkew:          2 * time.Hour,
		MaxPlatformObservationAge: 24 * time.Hour,
	}
}

// EvaluationTime selects the evaluation clock for SSM capture freshness checks:
// explicit when non-zero, else the newest timestamp across SSM envelopes, or UTC now.
func EvaluationTime(envelopes []facts.Envelope, explicit time.Time) time.Time {
	if !explicit.IsZero() {
		return explicit.UTC()
	}
	var latest time.Time
	for _, env := range envelopes {
		if env.FactKind != cloud.SSMHostApplicationFactKind && env.FactKind != cloud.SSMHostPlatformFactKind {
			continue
		}
		if !env.ObservedAt.IsZero() && env.ObservedAt.After(latest) {
			latest = env.ObservedAt
		}
		if raw, ok := env.Payload["observation_time"].(string); ok {
			if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil && ts.After(latest) {
				latest = ts
			}
		}
		if raw, ok := env.Payload["capture_time"].(string); ok {
			if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil && ts.After(latest) {
				latest = ts
			}
		}
	}
	if !latest.IsZero() {
		return latest.UTC()
	}
	return time.Now().UTC()
}

// FilterEnvelopes keeps only aws_ssm_host_application and aws_ssm_host_platform envelopes.
func FilterEnvelopes(envelopes []facts.Envelope) []facts.Envelope {
	var filtered []facts.Envelope
	for _, env := range envelopes {
		if env.FactKind == cloud.SSMHostApplicationFactKind || env.FactKind == cloud.SSMHostPlatformFactKind {
			filtered = append(filtered, env)
		}
	}
	return filtered
}

// BuildIndex filters SSM host envelopes and indexes coherent, freshness-verified
// per-host inventory streams via storage/postgres/facts/ssmhost.
func BuildIndex(
	envelopes []facts.Envelope,
	bounds ssmhostreducer.Bounds,
	now time.Time,
) (ssmhostfacts.InventoryIndex, error) {
	ssmEnvelopes := FilterEnvelopes(envelopes)
	if len(ssmEnvelopes) == 0 {
		return ssmhostfacts.InventoryIndex{}, nil
	}
	if err := bounds.Validate(); err != nil {
		bounds = DefaultBounds()
	}
	evalNow := EvaluationTime(ssmEnvelopes, now)
	idx, err := ssmhostfacts.BuildInventoryIndex(ssmEnvelopes, bounds, evalNow)
	if err != nil {
		return ssmhostfacts.InventoryIndex{}, fmt.Errorf("build ssm host inventory index: %w", err)
	}
	return idx, nil
}

// HostCPEFindingMatch captures one coherent SSM host application matched to an
// NVD CPE affected-product record.
type HostCPEFindingMatch struct {
	Host                cloud.SSMHostTuple
	Application         ssmhostreducer.ApplicationObservation
	HasPlatform         bool
	Platform            ssmhostreducer.PlatformObservation
	Match               cpe.Match
	SubjectKind         string
	SubjectID           string
	HostInstanceID      string
	RuntimeReachability string
	PackageID           string
	PackageName         string
	EvidencePath        []string
	EvidenceFactIDs     []string
}

// HostApplicationRecord represents one fresh, coherent application observed on an SSM host.
type HostApplicationRecord struct {
	Host           cloud.SSMHostTuple
	Application    ssmhostreducer.ApplicationObservation
	HasPlatform    bool
	Platform       ssmhostreducer.PlatformObservation
	PackageID      string
	PackageName    string
	Version        string
	SubjectKind    string
	SubjectID      string
	HostInstanceID string
	EvidencePath   []string
	EvidenceFacts  []string
}

// FreshApplications lists every fresh, coherent application across all indexed hosts.
func FreshApplications(idx ssmhostfacts.InventoryIndex) []HostApplicationRecord {
	var records []HostApplicationRecord
	for _, host := range idx.Hosts {
		apps := host.FreshApplications()
		if len(apps) == 0 {
			continue
		}
		plat, hasPlat := host.BestPlatform()
		for _, app := range apps {
			name := ""
			if app.Name != nil {
				name = strings.TrimSpace(*app.Name)
			}
			version := ""
			if app.Version != nil {
				version = strings.TrimSpace(*app.Version)
			}
			if name == "" {
				continue
			}
			path := []string{cloud.SSMHostApplicationFactKind}
			factIDs := []string{app.FactID}
			if hasPlat {
				path = append(path, cloud.SSMHostPlatformFactKind)
				factIDs = append(factIDs, plat.FactID)
			}
			records = append(records, HostApplicationRecord{
				Host:           host.Host,
				Application:    app,
				HasPlatform:    hasPlat,
				Platform:       plat,
				PackageID:      hostPackageID(host.Host, app, name),
				PackageName:    name,
				Version:        version,
				SubjectKind:    SubjectKindEC2Instance,
				SubjectID:      host.Host.InstanceID,
				HostInstanceID: host.Host.InstanceID,
				EvidencePath:   path,
				EvidenceFacts:  nonEmpty(factIDs),
			})
		}
	}
	return records
}

// MatchProducts matches coherent, fresh SSM host applications against affected
// CPE products without dropping stale/conflicted fail-closed guarantees.
func MatchProducts(
	idx ssmhostfacts.InventoryIndex,
	products []supplychainmodel.AffectedProduct,
) []HostCPEFindingMatch {
	if len(idx.Hosts) == 0 || len(products) == 0 {
		return nil
	}
	records := FreshApplications(idx)
	if len(records) == 0 {
		return nil
	}
	byKey := make(map[string][]HostApplicationRecord, len(records))
	for _, rec := range records {
		for _, key := range cpe.HostAppProductKeys(rec.PackageName) {
			byKey[key] = append(byKey[key], rec)
		}
	}
	var out []HostCPEFindingMatch
	for _, prod := range products {
		if !prod.Vulnerable || prod.Negated() {
			continue
		}
		parsed, ok := cpe.ParseCPE23(prod.Criteria)
		if !ok {
			continue
		}
		candidates := byKey[cpe.ProductKey(parsed.Vendor, parsed.Product)]
		for _, rec := range candidates {
			matched, ok := cpe.MatchHostApplicationParsed(rec.PackageName, rec.Version, prod, parsed)
			if !ok {
				continue
			}
			evidencePath := make([]string, 0, len(rec.EvidencePath)+1)
			evidencePath = append(evidencePath, "vulnerability.affected_product")
			evidencePath = append(evidencePath, rec.EvidencePath...)
			factIDs := make([]string, 0, len(rec.EvidenceFacts)+1)
			factIDs = append(factIDs, prod.FactID)
			factIDs = append(factIDs, rec.EvidenceFacts...)
			out = append(out, HostCPEFindingMatch{
				Host:                rec.Host,
				Application:         rec.Application,
				HasPlatform:         rec.HasPlatform,
				Platform:            rec.Platform,
				Match:               matched,
				SubjectKind:         rec.SubjectKind,
				SubjectID:           rec.SubjectID,
				HostInstanceID:      rec.HostInstanceID,
				RuntimeReachability: RuntimeReachabilitySSMHost,
				PackageID:           rec.PackageID,
				PackageName:         rec.PackageName,
				EvidencePath:        evidencePath,
				EvidenceFactIDs:     nonEmpty(factIDs),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Match.Product.CVEID != b.Match.Product.CVEID {
			return a.Match.Product.CVEID < b.Match.Product.CVEID
		}
		if a.HostInstanceID != b.HostInstanceID {
			return a.HostInstanceID < b.HostInstanceID
		}
		if a.PackageID != b.PackageID {
			return a.PackageID < b.PackageID
		}
		return a.Application.FactID < b.Application.FactID
	})
	return out
}

// InstanceIDsFromEnvelopes extracts sorted unique EC2 instance identifiers from
// active SSM host envelopes using ssmhost's typed tuple decoder.
func InstanceIDsFromEnvelopes(envelopes []facts.Envelope) []string {
	tuples, _, err := ssmhostfacts.HostTuplesFromEnvelopes(FilterEnvelopes(envelopes))
	if err != nil || len(tuples) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tuples))
	var out []string
	for _, tuple := range tuples {
		id := strings.TrimSpace(tuple.InstanceID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func hostPackageID(host cloud.SSMHostTuple, app ssmhostreducer.ApplicationObservation, name string) string {
	normName := strings.ToLower(strings.TrimSpace(name))
	if app.PackageID != nil {
		if trimmed := strings.TrimSpace(*app.PackageID); trimmed != "" {
			return "ssm://" + host.AccountID + "/" + host.Region + "/" + host.InstanceID + "/" + trimmed
		}
	}
	return "ssm://" + host.AccountID + "/" + host.Region + "/" + host.InstanceID + "/" + normName
}

func nonEmpty(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}
