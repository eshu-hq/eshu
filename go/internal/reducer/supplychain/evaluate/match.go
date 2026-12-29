// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"slices"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// The typed-contracts-seam extraction functions for vulnerability.cve,
// .affected_package, .affected_product, and .os_package
// (supplyChainCVEFromEnvelope, supplyChainAffectedPackageFromEnvelope,
// canonicalSupplyChainAffectedPackageID, supplyChainAffectedProductFromEnvelope,
// supplyChainAffectedRangesFromTyped, supplyChainAffectedRangeEventsFromTyped,
// supplyChainOSPackageFromEnvelope) live in typed_decode.go
// (split out to keep this file under the repo's 500-line cap).

// SupplyChainConsumptionFromEnvelope executes supply-chain reducer logic in the evaluate package.
func SupplyChainConsumptionFromEnvelope(envelope facts.Envelope) (supplychainmodel.PackageConsumption, error) {
	consumption, err := schemadecode.DecodeReducerPackageConsumptionCorrelation(envelope)
	if err != nil {
		return supplychainmodel.PackageConsumption{}, err
	}
	return supplychainmodel.PackageConsumption{
		FactID:                    envelope.FactID,
		EvidenceKind:              correlation.PackageConsumptionFactKind,
		PackageID:                 strings.TrimSpace(consumption.PackageID),
		RepositoryID:              strings.TrimSpace(payloadcore.DerefString(consumption.RepositoryID)),
		DependencyRange:           strings.TrimSpace(payloadcore.DerefString(consumption.DependencyRange)),
		ObservedVersion:           payloadcore.FirstNonBlank(payloadcore.DerefString(consumption.ObservedVersion), payloadcore.DerefString(consumption.ResolvedVersion)),
		RequestedRange:            strings.TrimSpace(payloadcore.DerefString(consumption.RequestedRange)),
		InstalledVersion:          strings.TrimSpace(payloadcore.DerefString(consumption.InstalledVersion)),
		DependencyPath:            OrderedStrings(consumption.DependencyPath),
		DependencyDepth:           payloadcore.DerefInt(consumption.DependencyDepth),
		DirectDependency:          consumption.DirectDependency,
		DependencyScope:           supplyChainDependencyScopeFromCorrelation(consumption.DependencyScope, consumption.ManifestSection),
		VersionEvidence:           strings.TrimSpace(payloadcore.DerefString(consumption.VersionEvidence)),
		UnresolvedMSBuildProperty: strings.TrimSpace(payloadcore.DerefString(consumption.UnresolvedMSBuildProperty)),
		AmbiguousMSBuildProperty:  strings.TrimSpace(payloadcore.DerefString(consumption.AmbiguousMSBuildProperty)),
		PartialEvidence:           payloadcore.DerefBool(consumption.PartialEvidence),
		DependencyResolutionState: strings.TrimSpace(payloadcore.DerefString(consumption.DependencyResolutionState)),
		Lockfile:                  payloadcore.DerefBool(consumption.Lockfile),
	}, nil
}

// SupplyChainSBOMComponentFromEnvelope decodes one sbom.component through the
// typed contract seam (schemadecode.DecodeSBOMComponent, #12257). A component
// missing its required document_id or carrying a wrongly typed field returns a
// classified *FactDecodeError. The authoritative index build
// (addSupplyChainImpactIndexEntry) routes that error through
// factdecode.PartitionDecodeFailures so it dead-letters as a per-fact
// input_invalid quarantine; the dirty-trigger and criteria probes skip the
// fact, because the index build owns its operator signal.
func SupplyChainSBOMComponentFromEnvelope(envelope facts.Envelope) (supplychainmodel.SBOMComponent, error) {
	component, err := schemadecode.DecodeSBOMComponent(envelope)
	if err != nil {
		return supplychainmodel.SBOMComponent{}, err
	}
	purl := strings.TrimSpace(payloadcore.DerefString(component.PURL))
	payloadVersion := strings.TrimSpace(payloadcore.DerefString(component.Version))
	purlVersion := scversion.VersionFromPURL(purl)
	return supplychainmodel.SBOMComponent{
		FactID:     envelope.FactID,
		DocumentID: strings.TrimSpace(component.DocumentID),
		PURL:       purl,
		CPE:        strings.TrimSpace(payloadcore.DerefString(component.CPE)),
		// Prefer the canonical package_id the collector now emits so the
		// component joins vulnerability facts on the same identity every
		// other package fact uses; fall back to the version-stripped purl for
		// components ingested before the collector carried package_id.
		PackageID:      payloadcore.FirstNonBlank(payloadcore.DerefString(component.PackageID), scversion.PackageIDFromPURL(purl)),
		Version:        payloadcore.FirstNonBlank(payloadVersion, purlVersion),
		PayloadVersion: payloadVersion,
		PURLVersion:    purlVersion,
	}, nil
}

func supplyChainAttachmentFromEnvelope(envelope facts.Envelope) supplychainmodel.Attachment {
	return supplychainmodel.Attachment{
		FactID:        envelope.FactID,
		DocumentID:    payloadcore.PayloadStr(envelope.Payload, "document_id"),
		SubjectDigest: payloadcore.PayloadStr(envelope.Payload, "subject_digest"),
		SubjectKind:   payloadcore.PayloadStr(envelope.Payload, "subject_kind"),
		SubjectID:     payloadcore.PayloadStr(envelope.Payload, "subject_id"),
		Status:        payloadcore.PayloadStr(envelope.Payload, "attachment_status"),
	}
}

// supplyChainImageIdentityFromEnvelope, singleSupplyChainImageSourceRepositoryID,
// and singleSupplyChainRepositoryID live in anchor_tier.go
// (split out to keep this file under the repo's 500-line cap).

func supplyChainWorkloadContextsFromEnvelope(envelope facts.Envelope) []supplychainmodel.WorkloadContext {
	repositoryID := finding.SupplyChainWorkloadRepositoryID(envelope)
	workloadIDs := supplyChainWorkloadIDsFromPayload(envelope.Payload)
	if repositoryID == "" || len(workloadIDs) == 0 {
		return nil
	}
	out := make([]supplychainmodel.WorkloadContext, 0, len(workloadIDs))
	for _, workloadID := range workloadIDs {
		out = append(out, supplychainmodel.WorkloadContext{
			FactID:       envelope.FactID,
			RepositoryID: repositoryID,
			WorkloadID:   workloadID,
		})
	}
	return out
}

// supplyChainWorkloadIDsFromPayload forwards to [payloadcore.SupplyChainWorkloadIDsFromPayload].
func supplyChainWorkloadIDsFromPayload(payload map[string]any) []string {
	return payloadcore.SupplyChainWorkloadIDsFromPayload(payload)
}

func supplyChainServiceContextFromEnvelope(envelope facts.Envelope) supplychainmodel.ServiceContext {
	return supplychainmodel.ServiceContext{
		FactID:         envelope.FactID,
		RepositoryID:   SupplyChainServiceRepositoryID(envelope),
		ServiceID:      payloadcore.PayloadStr(envelope.Payload, "service_id"),
		WorkloadID:     payloadcore.PayloadStr(envelope.Payload, "workload_id"),
		EntityRef:      payloadcore.PayloadStr(envelope.Payload, "entity_ref"),
		OwnerRef:       payloadcore.PayloadStr(envelope.Payload, "owner_ref"),
		Outcome:        payloadcore.PayloadStr(envelope.Payload, "outcome"),
		DriftStatus:    payloadcore.PayloadStr(envelope.Payload, "drift_status"),
		ProvenanceOnly: finding.PayloadBool(envelope.Payload, "provenance_only"),
	}
}

// SupplyChainServiceRepositoryID executes supply-chain reducer logic in the evaluate package.
func SupplyChainServiceRepositoryID(envelope facts.Envelope) string {
	if repositoryID := payloadcore.FirstNonBlank(
		payloadcore.PayloadStr(envelope.Payload, "repository_id"),
		payloadcore.PayloadStr(envelope.Payload, "repo_id"),
	); repositoryID != "" {
		return repositoryID
	}
	return finding.SupplyChainWorkloadRepositoryID(envelope)
}

func supplyChainDependencyScopeFromCorrelation(dependencyScope, manifestSection *string) string {
	if scope := strings.TrimSpace(payloadcore.DerefString(dependencyScope)); scope != "" {
		return scope
	}
	return strings.TrimSpace(payloadcore.DerefString(manifestSection))
}

func firstConsumption(
	packageID string,
	consumption map[string][]supplychainmodel.PackageConsumption,
) supplychainmodel.PackageConsumption {
	var fallback supplychainmodel.PackageConsumption
	for _, row := range consumption[packageID] {
		if row.RepositoryID == "" {
			continue
		}
		if strings.TrimSpace(row.InstalledVersion) != "" || row.Lockfile {
			return row
		}
		if fallback.RepositoryID == "" {
			fallback = row
		}
	}
	return fallback
}

func firstSBOMImpactPath(
	pkg supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) (supplychainmodel.SBOMComponent, supplychainmodel.Attachment, advisory.SupplyChainImageIdentity, bool, []string) {
	var missing []string
	for _, component := range index.components {
		if !scversion.ComponentMatchesAffectedPackage(component, pkg) {
			continue
		}
		attachment := index.attachments[component.DocumentID]
		if isHostSBOMAttachment(attachment) {
			return component, attachment, advisory.SupplyChainImageIdentity{}, true, nil
		}
		if attachment.SubjectDigest == "" || IsRejectedSBOMAttachmentStatus(attachment.Status) {
			continue
		}
		image := index.Images[attachment.SubjectDigest]
		if image.Digest == "" {
			missing = append(missing, "image identity evidence missing")
			continue
		}
		if reason := unusableSupplyChainImageIdentityReason(image); reason != "" {
			missing = append(missing, reason)
			continue
		}
		return component, attachment, image, true, nil
	}
	return supplychainmodel.SBOMComponent{}, supplychainmodel.Attachment{}, advisory.SupplyChainImageIdentity{}, false, payloadcore.UniqueSortedStrings(missing)
}

func firstOSPackageImpactPath(
	pkg supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) (supplychainmodel.OSPackage, bool, bool) {
	vendorSource := scversion.ClassifyAffectedPackageAdvisorySource(pkg)
	if vendorSource == "" {
		return supplychainmodel.OSPackage{}, false, false
	}
	var rowsUnderKeys bool
	for _, key := range scversion.AffectedOSPackageLookupKeys(pkg) {
		for _, installed := range index.OsPackages[key] {
			rowsUnderKeys = true
			if !osPackageMatchesAffectedPackage(installed, pkg, vendorSource) {
				continue
			}
			return installed, true, true
		}
	}
	return supplychainmodel.OSPackage{}, false, rowsUnderKeys
}

// MatchingOSPackageImpactPaths returns every vendor row for the advisory in a
// stable order so a conflicting installed version cannot win by input order.
func MatchingOSPackageImpactPaths(
	pkg supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) []supplychainmodel.OSPackage {
	vendorSource := scversion.ClassifyAffectedPackageAdvisorySource(pkg)
	if vendorSource == "" {
		return nil
	}
	var matches []supplychainmodel.OSPackage
	seen := make(map[string]struct{})
	for _, key := range scversion.AffectedOSPackageLookupKeys(pkg) {
		for _, installed := range index.OsPackages[key] {
			// A name==source row is indexed under one key only, but two
			// distinct lookup keys can still name the same row (for example
			// os://debian/openssl and pkg:deb/debian/openssl): one
			// advisory yields one finding per installed row (#9859).
			if _, dup := seen[installed.FactID]; dup {
				continue
			}
			if osPackageMatchesAffectedPackage(installed, pkg, vendorSource) {
				seen[installed.FactID] = struct{}{}
				matches = append(matches, installed)
			}
		}
	}
	slices.SortFunc(matches, advisory.CompareOSPackageRows)
	return matches
}

func conflictingOSPackageVersions(ecosystem, sbomVersion string, rows []supplychainmodel.OSPackage) bool {
	reference := strings.TrimSpace(sbomVersion)
	for _, row := range rows {
		version := strings.TrimSpace(row.InstalledVersion)
		if version == "" {
			continue
		}
		if reference == "" {
			reference = version
			continue
		}
		if !scversion.EquivalentSupplyChainVersions(ecosystem, reference, version) {
			return true
		}
	}
	return false
}

// OsPackageMatchDerivationBinary defines a supply-chain domain constant in the evaluate package.
const

// osPackageMatchDerivationBinary and osPackageMatchDerivationSource are the
// closed derivation set the finding writer persists on
// os_package_match_derivation (schema
// reducer_supply_chain_impact_finding.v1: producers must not invent a third
// value). "binary_package" means the advisory met the installed binary row
// on its own name; "source_package" means it met the row through the row's
// source package name (#9859).

OsPackageMatchDerivationBinary = "binary_package"

// OsPackageMatchDerivationSource defines a supply-chain domain constant in the evaluate package.
const OsPackageMatchDerivationSource = "source_package"

// osPackageMatchOutcome runs the installed-row gates and reports which key
// the advisory met. The binary arms are the pre-#9859 join: exact PackageID
// equality, the advisory purl's version-stripped prefix, and the canonical
// rpm vendor key (#9844). The source arm is last: the installed row's source
// key against the advisory purl's prefix. The vendor-source, repository
// class, and ecosystem gates above apply to every arm, so a debian advisory
// can never join an ubuntu row that happens to share a source name.
func osPackageMatchOutcome(
	installed supplychainmodel.OSPackage,
	pkg supplychainmodel.AffectedPackage,
	vendorSource string,
) (bool, string) {
	if !supportedOSPackageImpactManager(installed.PackageManager) ||
		installed.DistroVersion == "" || installed.Arch == "" {
		return false, ""
	}
	if installed.RepositoryClass != "vendor" || installed.VendorAdvisorySource == "" {
		return false, ""
	}
	if installed.VendorAdvisorySource != vendorSource {
		return false, ""
	}
	if !osPackageEcosystemMatchesVendor(pkg.Ecosystem, installed.PackageManager, installed.VendorAdvisorySource, installed.Distro) {
		return false, ""
	}
	if pkg.PackageID != "" && pkg.PackageID == installed.PackageID {
		return true, OsPackageMatchDerivationBinary
	}
	if pkg.PURL == "" {
		return false, ""
	}
	if scversion.PurlPackageKey(pkg.PURL) == installed.PackageID {
		return true, OsPackageMatchDerivationBinary
	}
	// The re-verification meets on the same canonical vendor key the lookup
	// does: a raw upstream namespace (almalinux, rocky-linux) never equals
	// the installed row's canonical vendor key (#9844).
	if key := scversion.CanonicalAdvisoryOSPackageKey(pkg); key != "" {
		if key == installed.PackageID {
			return true, OsPackageMatchDerivationBinary
		}
		return false, ""
	}
	if src := scversion.InstalledOSPackageSourceKey(installed.PURL, installed.SourcePackage); src != "" && src == scversion.PurlPackageKey(pkg.PURL) {
		return true, OsPackageMatchDerivationSource
	}
	return false, ""
}

func osPackageMatchesAffectedPackage(
	installed supplychainmodel.OSPackage,
	pkg supplychainmodel.AffectedPackage,
	vendorSource string,
) bool {
	matched, _ := osPackageMatchOutcome(installed, pkg, vendorSource)
	return matched
}

func supportedOSPackageImpactManager(manager string) bool {
	switch packageidentity.LowerASCII(strings.TrimSpace(manager)) {
	case "rpm", "dpkg", "apk":
		return true
	default:
		return false
	}
}

func osPackageEcosystemMatchesVendor(
	ecosystem string,
	packageManager string,
	vendorSource string,
	distro string,
) bool {
	ecosystem = packageidentity.LowerASCII(strings.TrimSpace(ecosystem))
	if ecosystem == "" {
		return true
	}
	packageManager = packageidentity.LowerASCII(strings.TrimSpace(packageManager))
	vendorSource = packageidentity.LowerASCII(strings.TrimSpace(vendorSource))
	distro = packageidentity.LowerASCII(strings.TrimSpace(distro))
	switch ecosystem {
	case packageManager, vendorSource, distro:
		return true
	case string(packageidentity.EcosystemOS):
		return scversion.OsPackageFamilyFromPackageManager(packageManager) != "" &&
			scversion.OsPackageVendorMatchesFamily(vendorSource, packageManager, distro)
	case "deb":
		return packageManager == "dpkg" || vendorSource == "debian" || distro == "debian" || distro == "ubuntu"
	case "debian":
		return vendorSource == "debian" || distro == "debian"
	case "ubuntu":
		return vendorSource == "ubuntu" || distro == "ubuntu"
	case "apk", "alpine":
		return packageManager == "apk" || vendorSource == "alpine" || distro == "alpine"
	case "rpm":
		return packageManager == "rpm"
	case "redhat", "rhel", "fedora", "centos", "rocky", "rockylinux", "alma", "amazon", "amazonlinux":
		return packageManager == "rpm" && (vendorSource == ecosystem || distro == ecosystem)
	default:
		return false
	}
}

func unusableSupplyChainImageIdentityReason(image advisory.SupplyChainImageIdentity) string {
	switch image.Outcome {
	case "", string(reducercontract.ContainerImageIdentityExactDigest), string(reducercontract.ContainerImageIdentityTagResolved):
		if image.Outcome == "" || image.CanonicalWrites > 0 {
			return ""
		}
		return "image identity evidence missing"
	case string(reducercontract.ContainerImageIdentityAmbiguousTag):
		return "image identity evidence ambiguous"
	case string(reducercontract.ContainerImageIdentityStaleTag):
		return "image identity evidence stale"
	case string(reducercontract.ContainerImageIdentityUnresolved):
		return "image identity evidence unresolved"
	default:
		return "image identity evidence unsupported"
	}
}
