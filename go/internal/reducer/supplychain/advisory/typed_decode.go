// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"

	vulnerabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/vulnerability/v1"
	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// This file holds the typed-contracts-seam extraction functions for the
// vulnerability_intelligence family's identity-critical kinds (cve,
// affected_package, affected_product, os_package). It is split out of
// match.go (the matching/scoring logic that consumes
// these rows) to keep both files under the repo's 500-line cap.

// SupplyChainCVEFromEnvelope decodes one vulnerability.cve envelope through
// the contracts seam and projects it into the reducer's internal
// supplychainmodel.ImpactCVE row. A decode error (missing required advisory_id, or
// any other malformed/unsupported-major payload) is returned so the caller
// routes it through factdecode.PartitionDecodeFailures rather than silently producing a
// blank-identity row.
func SupplyChainCVEFromEnvelope(envelope facts.Envelope) (supplychainmodel.ImpactCVE, error) {
	cve, err := schemadecode.DecodeVulnerabilityCVE(envelope)
	if err != nil {
		return supplychainmodel.ImpactCVE{}, err
	}
	return supplychainmodel.ImpactCVE{
		FactID:          envelope.FactID,
		CVEID:           SupplyChainCVEGroupKey(payloadcore.DerefString(cve.CVEID), cve.AdvisoryID),
		AdvisoryID:      cve.AdvisoryID,
		Source:          payloadcore.DerefString(cve.Source),
		ScopeID:         envelope.ScopeID,
		GenerationID:    envelope.GenerationID,
		CVSSScore:       derefFloat64(cve.CVSSScore),
		CVSSVector:      payloadcore.DerefString(cve.CVSSVector),
		SeverityLabel:   payloadcore.DerefString(cve.SeverityLabel),
		PublishedAt:     payloadcore.DerefString(cve.PublishedAt),
		SourceUpdatedAt: payloadcore.DerefString(cve.ModifiedAt),
		WithdrawnAt:     payloadcore.DerefString(cve.WithdrawnAt),
		Status:          payloadcore.DerefString(cve.Status),
		ReplacedBy:      cve.ReplacedBy,
		Upstream:        cve.Upstream,
		Aliases:         supplyChainAliasIDs(cve.Aliases),
	}, nil
}

// supplyChainAliasIDs normalizes the typed Aliases edge list into the
// reducer's grouping input: trimmed, blank-free, de-duplicated, and sorted so
// the union-find pass reads a deterministic edge set however the collector
// ordered the list. A nil or empty list stays nil, keeping the common
// alias-free record allocation-free.
func supplyChainAliasIDs(aliases []string) []string {
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if trimmed := strings.TrimSpace(alias); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// SupplyChainAffectedPackageFromEnvelope decodes one
// vulnerability.affected_package envelope through the contracts seam and
// projects it into the reducer's internal supplychainmodel.AffectedPackage row. A
// decode error (missing required advisory_id, or any other malformed/
// unsupported-major payload) is returned so the caller routes it through
// factdecode.PartitionDecodeFailures rather than silently producing a blank-identity row.
func SupplyChainAffectedPackageFromEnvelope(envelope facts.Envelope) (supplychainmodel.AffectedPackage, error) {
	pkg, err := schemadecode.DecodeVulnerabilityAffectedPackage(envelope)
	if err != nil {
		return supplychainmodel.AffectedPackage{}, err
	}
	purl := payloadcore.DerefString(pkg.PURL)
	return supplychainmodel.AffectedPackage{
		FactID:           envelope.FactID,
		CVEID:            payloadcore.FirstNonBlank(payloadcore.DerefString(pkg.CVEID), pkg.AdvisoryID),
		Source:           payloadcore.DerefString(pkg.Source),
		AdvisoryID:       pkg.AdvisoryID,
		ScopeID:          envelope.ScopeID,
		GenerationID:     envelope.GenerationID,
		PackageID:        CanonicalSupplyChainAffectedPackageID(payloadcore.DerefString(pkg.PackageID), purl),
		Ecosystem:        packageidentity.LowerASCII(payloadcore.DerefString(pkg.Ecosystem)),
		Name:             payloadcore.DerefString(pkg.PackageName),
		PURL:             purl,
		AffectedVersions: pkg.AffectedVersions,
		AffectedRanges:   SupplyChainAffectedRangesFromTyped(pkg.AffectedRanges),
		AffectedRangeRaw: payloadcore.DerefString(pkg.AffectedRangeRaw),
		FixedVersions:    pkg.FixedVersions,
	}, nil
}

// CanonicalSupplyChainAffectedPackageID prefers a source-reported PackageID,
// falling back to a value derived from purl when the source omitted it.
func CanonicalSupplyChainAffectedPackageID(packageID string, purl string) string {
	if packageID != "" {
		return packageID
	}
	derived, err := packageidentity.PackageIDFromPURL(purl)
	if err != nil {
		return ""
	}
	return derived
}

// SupplyChainAffectedProductFromEnvelope decodes one
// vulnerability.affected_product envelope through the contracts seam and
// projects it into the reducer's internal supplychainmodel.AffectedProduct row.
// This kind's typed struct declares zero required fields (Criteria and
// MatchCriteriaID are an either-or identity), so the only decode error this
// can return is a genuine malformed-payload or unsupported-major condition,
// never a missing-field input_invalid classification.
//
// The four NVD logic fields (configuration and node operator and negate) are
// optional on the typed struct. An absent negate flag decodes to false, so a
// fact from before the collector kept the flag, or from a non-NVD source, is
// never read as negated. Negated() on the returned row decides the downgrade.
func SupplyChainAffectedProductFromEnvelope(envelope facts.Envelope) (supplychainmodel.AffectedProduct, error) {
	product, err := schemadecode.DecodeVulnerabilityAffectedProduct(envelope)
	if err != nil {
		return supplychainmodel.AffectedProduct{}, err
	}
	return supplychainmodel.AffectedProduct{
		FactID:          envelope.FactID,
		CVEID:           payloadcore.DerefString(product.CVEID),
		ScopeID:         envelope.ScopeID,
		GenerationID:    envelope.GenerationID,
		Criteria:        payloadcore.DerefString(product.Criteria),
		MatchCriteriaID: payloadcore.DerefString(product.MatchCriteriaID),
		Vulnerable:      product.Vulnerable != nil && *product.Vulnerable,

		ConfigurationOperator: payloadcore.DerefString(product.SourceConfigurationOperator),
		ConfigurationNegate:   product.SourceConfigurationNegate != nil && *product.SourceConfigurationNegate,
		NodeOperator:          payloadcore.DerefString(product.SourceNodeOperator),
		NodeNegate:            product.SourceNodeNegate != nil && *product.SourceNodeNegate,

		VersionStartIncluding: strings.TrimSpace(payloadcore.DerefString(product.VersionStartIncluding)),
		VersionStartExcluding: strings.TrimSpace(payloadcore.DerefString(product.VersionStartExcluding)),
		VersionEndIncluding:   strings.TrimSpace(payloadcore.DerefString(product.VersionEndIncluding)),
		VersionEndExcluding:   strings.TrimSpace(payloadcore.DerefString(product.VersionEndExcluding)),
	}, nil
}

// SupplyChainAffectedRangesFromTyped converts the typed
// vulnerabilityv1.AffectedRange slice into the reducer's internal
// supplychainmodel.AffectedRange rows, mirroring the pre-typing
// supplyChainAffectedRangesFromPayload's own drop rules: a range with no type
// or no events is dropped rather than emitted empty.
func SupplyChainAffectedRangesFromTyped(ranges []vulnerabilityv1.AffectedRange) []supplychainmodel.AffectedRange {
	if len(ranges) == 0 {
		return nil
	}
	out := make([]supplychainmodel.AffectedRange, 0, len(ranges))
	for _, r := range ranges {
		kind := payloadcore.DerefString(r.Type)
		events := supplyChainAffectedRangeEventsFromTyped(r.Events)
		if kind == "" || len(events) == 0 {
			continue
		}
		out = append(out, supplychainmodel.AffectedRange{Kind: kind, Events: events, Releases: append([]string(nil), r.Releases...)})
	}
	return out
}

// supplyChainAffectedRangeEventsFromTyped converts the typed
// vulnerabilityv1.AffectedRangeEvent slice into the reducer's internal
// supplychainmodel.AffectedRangeEvent rows.
func supplyChainAffectedRangeEventsFromTyped(events []vulnerabilityv1.AffectedRangeEvent) []supplychainmodel.AffectedRangeEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]supplychainmodel.AffectedRangeEvent, 0, len(events))
	for _, e := range events {
		out = append(out, supplychainmodel.AffectedRangeEvent{
			Introduced:   payloadcore.DerefString(e.Introduced),
			Fixed:        payloadcore.DerefString(e.Fixed),
			LastAffected: payloadcore.DerefString(e.LastAffected),
			Limit:        payloadcore.DerefString(e.Limit),
		})
	}
	return out
}

// SupplyChainOSPackageFromEnvelope decodes one vulnerability.os_package
// envelope through the contracts seam and projects it into the reducer's
// internal supplychainmodel.OSPackage row. A decode error (missing a required
// identity field: distro, distro_version, package_manager, name, arch,
// installed_version_raw) is returned so the caller routes it through
// factdecode.PartitionDecodeFailures rather than silently producing a row keyed on a
// blank identity segment.
//
// InstalledVersion decodes verbatim from installed_version_raw — reducers
// MUST NOT compare it against an upstream advisory's fixed version; impact is
// decided by RepositoryClass=="vendor" plus a VendorAdvisorySource string
// match (osPackageMatchesAffectedPackage, match.go), never
// by version comparison. RepositoryClass and VendorAdvisorySource are optional
// on the typed struct, so a present-but-empty value here (a legitimate "no
// vendor evidence" observation) decodes to "" exactly as the pre-typing
// payloadcore.PayloadStr lookup did.
func SupplyChainOSPackageFromEnvelope(envelope facts.Envelope) (supplychainmodel.OSPackage, error) {
	pkg, err := schemadecode.DecodeVulnerabilityOSPackage(envelope)
	if err != nil {
		return supplychainmodel.OSPackage{}, err
	}
	purl := payloadcore.DerefString(pkg.PURL)
	return supplychainmodel.OSPackage{
		FactID:               envelope.FactID,
		ScopeID:              envelope.ScopeID,
		GenerationID:         envelope.GenerationID,
		PackageID:            version.PackageIDFromPURL(purl),
		PURL:                 purl,
		Distro:               packageidentity.LowerASCII(pkg.Distro),
		DistroVersion:        pkg.DistroVersion,
		PackageManager:       packageidentity.LowerASCII(pkg.PackageManager),
		Name:                 pkg.Name,
		Arch:                 pkg.Arch,
		InstalledVersion:     pkg.InstalledVersion,
		RepositoryClass:      packageidentity.LowerASCII(payloadcore.DerefString(pkg.RepositoryClass)),
		VendorAdvisorySource: packageidentity.LowerASCII(payloadcore.DerefString(pkg.VendorAdvisorySource)),
		// Source decodes verbatim: the join compares it byte-for-byte
		// against the advisory purl's last segment, and any fold must be
		// identical in the SQL mirror (osPackageSourcePURLPrefixExpression).
		SourcePackage: strings.TrimSpace(payloadcore.DerefString(pkg.SourcePackage)),
	}, nil
}

// SupplyChainScannerAnalysisFromEnvelope decodes one scanner_worker.analysis
// envelope through the contracts seam and projects it into the reducer's
// internal supplychainmodel.ScannerAnalysis row: the sibling fact
// classifySupplyChainImpactPackage joins an os_package to (by
// ScopeID+GenerationID) so the finding's SubjectDigest anchors on the
// analyzer-observed ImageDigest instead of the os_package's own opaque
// ScopeID. A decode error (missing a required field such as analyzer,
// target_kind, image_reference, or image_digest, or any other malformed/
// unsupported-major payload) is returned so the caller routes it through
// factdecode.PartitionDecodeFailures rather than silently producing a blank-identity row.
func SupplyChainScannerAnalysisFromEnvelope(envelope facts.Envelope) (supplychainmodel.ScannerAnalysis, error) {
	analysis, err := schemadecode.DecodeScannerWorkerAnalysis(envelope)
	if err != nil {
		return supplychainmodel.ScannerAnalysis{}, err
	}
	return supplychainmodel.ScannerAnalysis{
		FactID:         envelope.FactID,
		ScopeID:        envelope.ScopeID,
		GenerationID:   envelope.GenerationID,
		ImageDigest:    strings.TrimSpace(analysis.ImageDigest),
		ImageReference: strings.TrimSpace(analysis.ImageReference),
	}, nil
}
