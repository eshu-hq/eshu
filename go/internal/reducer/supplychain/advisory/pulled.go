// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"strings"
	"time"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core/cvss"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func serializeAdvisorySources(values []finding.AdvisorySourceObservation) []map[string]any {
	if len(values) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(values))
	for _, value := range values {
		row := map[string]any{"source": value.Source}
		if value.AdvisoryID != "" {
			row["advisory_id"] = value.AdvisoryID
		}
		if value.SourceUpdatedAt != "" {
			row["source_updated_at"] = value.SourceUpdatedAt
		}
		if value.WithdrawnAt != "" {
			row["withdrawn_at"] = value.WithdrawnAt
		}
		if value.Status != "" {
			row["status"] = value.Status
		}
		if len(value.ReplacedBy) > 0 {
			row["replaced_by"] = value.ReplacedBy
		}
		out = append(out, row)
	}
	return out
}

// observationSeverityTier orders what an observation says about severity, the
// lowest tier winning: a reported score, a score derived from its vector, a
// recognized label, then nothing. It is the tiering of selectFallbackSeverity,
// read through the same cvss.DeriveSeverity the finding uses.
func observationSeverityTier(observation supplychainmodel.ImpactCVE) int {
	// A retracted representative still names the finding, but it earns no tier
	// of its own, so any live observation with a severity replaces it.
	if advisoryRetractionCode(observation.Status, observation.WithdrawnAt) != "" {
		return 4
	}
	severity := cvss.DeriveSeverity(observation.CVSSScore, observation.CVSSVector, observation.SeverityLabel)
	switch {
	case severity.Score > 0 && severity.ScoreSource == cvss.ScoreSourceReported:
		return 0
	case severity.Score > 0:
		return 1
	case severity.Bucket != cvss.BucketNone:
		return 2
	default:
		return 3
	}
}

// SerializeFixedVersionBranches executes supply-chain reducer logic in the advisory package.
func SerializeFixedVersionBranches(values []finding.FixedVersionBranch) []map[string]any {
	if len(values) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(values))
	for _, value := range values {
		out = append(out, map[string]any{
			"version": value.Version,
			"source":  value.Source,
		})
	}
	return out
}

// serializeAdvisoryRetraction renders the retraction block a retracted
// finding carries under provenance.advisory_retraction (#9695). It returns nil
// for a finding whose advisory still stands.
func serializeAdvisoryRetraction(retraction *finding.AdvisoryRetraction) map[string]any {
	if retraction == nil {
		return nil
	}
	sources := make([]map[string]any, 0, len(retraction.Sources))
	for _, source := range retraction.Sources {
		row := map[string]any{
			"source":      source.Source,
			"advisory_id": source.AdvisoryID,
			"reason_code": source.Code,
		}
		if source.Status != "" {
			row["status"] = source.Status
		}
		if source.WithdrawnAt != "" {
			row["withdrawn_at"] = source.WithdrawnAt
		}
		if len(source.ReplacedBy) > 0 {
			row["replaced_by"] = source.ReplacedBy
		}
		sources = append(sources, row)
	}
	out := map[string]any{
		"reason_code": retraction.ReasonCode,
		"reason":      retraction.Reason,
		"sources":     sources,
	}
	if len(retraction.ReplacedBy) > 0 {
		out["replaced_by"] = retraction.ReplacedBy
	}
	return out
}

// ImpactCVERetracted reports whether one cve observation retracted its advisory.
func ImpactCVERetracted(cve supplychainmodel.ImpactCVE) bool {
	return advisoryRetractionCode(cve.Status, cve.WithdrawnAt) != ""
}

// ParsePublishInstant parses an advisory publish instant with the same
// parser the newest-copy election uses (RFC3339, then the unzoned NVD
// layout), so the criterion lag and the copy election agree on what an
// instant means. It reports false for empty or unparseable input, which the
// classifier counts as an exclusion rather than zero-valuing into a lag.
func ParsePublishInstant(raw string) (time.Time, bool) {
	return finding.ParseAdvisoryInstant(raw)
}

func observationSourceRank(observation supplychainmodel.ImpactCVE) int {
	return AdvisorySourcePriority("", version.ClassifyAdvisorySource(observation.Source, observation.AdvisoryID))
}

// AffectedFactHasOSShape reports whether a fact describes an OS package: an OS
// ecosystem or package manager name, a deb/apk/rpm purl or package id, or an
// os:// package id. It reads no source, so an OSV fact counts too.
func AffectedFactHasOSShape(pkg supplychainmodel.AffectedPackage) bool {
	return version.NormalizedSupplyChainVersionEcosystem(pkg.Ecosystem) == string(packageidentity.EcosystemOS) ||
		version.OsPackageFamilyFromPackageManager(pkg.Ecosystem) != "" ||
		version.OsPackageFamilyFromPURL(pkg.PURL) != "" ||
		version.OsPackageFamilyFromPURL(pkg.PackageID) != "" ||
		strings.HasPrefix(packageidentity.LowerASCII(strings.TrimSpace(pkg.PackageID)), "os://")
}

// derefFloat64 returns the pointed-to float64, or 0 for a nil pointer. The
// vulnerability.cve typed decode carries CVSSScore as *float64 so an absent
// score stays distinct from an observed 0.0; this mirrors the pre-typing
// supplyChainFloat's own default-to-zero behavior for callers that only need
// the value, not the presence.
func derefFloat64(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

// OsAdvisoryUpstreamSource returns the closed source label for a record the
// pass examines, or "" for one it does not. A record is examined when its id
// carries an OS vendor prefix or it carries an upstream list. The label comes
// from the id prefix only so it stays inside the counter's bounded set.
func OsAdvisoryUpstreamSource(cve supplychainmodel.ImpactCVE) string {
	id := cve.AdvisoryID
	if id == "" {
		id = cve.CVEID
	}
	switch {
	case hasFoldPrefix(id, "DEBIAN-"), hasFoldPrefix(id, "DSA-"), hasFoldPrefix(id, "DLA-"), hasFoldPrefix(id, "DTSA-"):
		return "debian"
	case hasFoldPrefix(id, "UBUNTU-"), hasFoldPrefix(id, "USN-"), hasFoldPrefix(id, "LSN-"):
		return "ubuntu"
	case hasFoldPrefix(id, "ALPINE-"):
		return "alpine"
	case hasFoldPrefix(id, "ALSA-"), hasFoldPrefix(id, "ALBA-"), hasFoldPrefix(id, "ALEA-"):
		return "alma"
	case hasFoldPrefix(id, "RLSA-"), hasFoldPrefix(id, "RLBA-"), hasFoldPrefix(id, "RLEA-"):
		return "rocky"
	}
	if len(cve.Upstream) > 0 {
		return "other"
	}
	return ""
}

// SupplyChainAliasGroupConfig carries the operator lists and the
// truncated-load kill switch for one grouping pass. The lists ship empty;
// populating them is an operator act. Allow exempts a record from the
// record cap and a group from the group cap when any member id is listed.
// Deny drops a record naming a listed id and drops alias edges to a listed
// id entirely.
type SupplyChainAliasGroupConfig struct {
	// disabled is true when the evidence load stopped short (rounds or
	// budget truncation): the alias graph may be partial, so the pass must
	// not group-key anything and every record keeps its per-record key.
	Disabled bool
	Allow    map[string]struct{}
	Deny     map[string]struct{}
}

// supplyChainInt forwards to [payloadcore.PayloadInt].
func supplyChainInt(payload map[string]any, key string) int {
	return payloadcore.PayloadInt(payload, key)
}

// UpstreamCVEKey returns the canonical CVE id an upstream entry names: the
// entry trimmed, with a case-insensitive CVE- prefix and something after it.
// Other entries (DEBIAN-CVE-*, UBUNTU-CVE-*, DSA-*) are not group keys, or a
// DSA would also form a group under its DEBIAN-CVE twin.
func UpstreamCVEKey(entry string) (string, bool) {
	entry = strings.TrimSpace(entry)
	if len(entry) <= len("CVE-") || !strings.EqualFold(entry[:len("CVE-")], "CVE-") {
		return "", false
	}
	if entry[:len("CVE-")] == "CVE-" {
		return entry, true
	}
	return strings.ToUpper(entry), true
}

// hasFoldPrefix reports whether s starts with prefix, ignoring ASCII case,
// without allocating.
func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
