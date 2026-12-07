// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"fmt"
	"slices"
	"strings"

	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// CPE-to-consumption confidence tiers. cpe_exact is a full GAV identity
// match (group carries the vendor, artifact names the product); cpe_mapped
// is a curated-alias or host-display-name match whose identity is weaker.
// Both are owned anchors (a repository observed the dependency, or a host
// reported the install), so neither is the unanchored weak_product guess.
const (
	cpeConsumptionConfidenceExact  = "cpe_exact"
	cpeConsumptionConfidenceMapped = "cpe_mapped"
)

// cpeMavenAliasGroups maps NVD vendor/product pairs whose Maven coordinates
// diverge from the CPE identity to the owning Maven group. The artifact side
// of the join still has to carry the CPE product token, so an alias never
// matches a sibling artifact that merely shares the group.
var cpeMavenAliasGroups = map[string]string{
	"jboss\x00seam":      "org.jboss.seam",
	"redhat\x00jbosseam": "org.jboss.seam",
	"apache\x00log4j":    "org.apache.logging.log4j",
	"apache\x00struts":   "org.apache.struts",
}

// cpeConsumptionImpactPath is one owned, non-SBOM anchor for a CPE product
// match: either a repository consumption row (Maven GAV evidence) or an SSM
// host application observation (installed-software evidence).
type cpeConsumptionImpactPath struct {
	confidence      string
	observedVersion string
	repositoryID    string
	instanceID      string
	anchor          string
	evidenceFactIDs []string
	evidenceKinds   []string
	consumption     supplychainmodel.PackageConsumption
	// hostApps carries the matched SSM host application rows a host-anchor
	// finding publishes identity from; empty on consumption anchors.
	hostApps []supplychainmodel.HostApplication
}

// appendConsumptionProductImpactFindings builds one finding per owned,
// non-SBOM anchor for a CPE product match. It reports false when no Maven
// consumption or SSM host application row joins, so the caller falls through
// to the unanchored weak_product finding.
func appendConsumptionProductImpactFindings(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	index supplyChainImpactIndex,
	imagePathMissing []string,
) ([]SupplyChainImpactFinding, bool) {
	cpePaths := matchingConsumptionProductImpactPaths(product, index)
	if len(cpePaths) == 0 {
		return nil, false
	}
	out := make([]SupplyChainImpactFinding, 0, len(cpePaths))
	for _, path := range cpePaths {
		finding := baseSupplyChainImpactProductFinding(cve, severityObservation, product, index)
		if path.consumption.FactID != "" {
			applyCPEConsumptionIdentity(&finding, path.consumption)
			applySupplyChainConsumptionEvidence(&finding, path.consumption)
			// A manifest anchor is package-manifest evidence, not an
			// unclaimed token: package_manifest is the handled
			// reachability the fallback resolves as dependency evidence.
			finding.RuntimeReachability = cpeConsumptionReachabilityManifest
		} else {
			applyCPEHostApplicationIdentity(&finding, path)
			finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, path.evidenceFactIDs...)
			finding.EvidencePath = append(finding.EvidencePath, path.evidenceKinds...)
			finding.RuntimeReachability = path.anchor
		}
		// The observed version is the version the CPE join verified, not
		// whatever the row's ecosystem rule prefers.
		finding.ObservedVersion = path.observedVersion
		if path.repositoryID != "" {
			finding.RepositoryID = path.repositoryID
		}
		if path.confidence == cpeConsumptionConfidenceExact {
			finding.Status = SupplyChainImpactAffectedDerived
		} else {
			finding.Status = SupplyChainImpactPossiblyAffected
		}
		finding.Confidence = path.confidence
		finding.CanonicalWrites = 1
		finalizeSupplyChainImpactFinding(&finding, index, imagePathMissing, aliasGroupMissingEvidence(finding.CVEID, index))
		out = append(out, finding)
	}
	return out, true
}

// matchingConsumptionProductImpactPaths bridges vulnerability.affected_product
// (CPE 2.3) rows to Maven consumption and SSM host application evidence.
// SBOM-anchored matches win elsewhere; this is the fallback that keeps an
// NVD CPE-only advisory from dropping as an unanchored weak_product row when
// a repository or host actually observed the dependency. Results are sorted
// and deduped by (repository, version) so the join is deterministic.
func matchingConsumptionProductImpactPaths(
	product supplychainmodel.AffectedProduct,
	index supplyChainImpactIndex,
) []cpeConsumptionImpactPath {
	criteria := strings.TrimSpace(product.Criteria)
	parsed, ok := parseCPE23(criteria)
	if !ok {
		return nil
	}
	vendorNorm := normalizeCPENameToken(parsed.vendor)
	productNorm := normalizeCPENameToken(parsed.product)
	if vendorNorm == "" || productNorm == "" {
		return nil
	}
	// Hand-built indexes (unit tests) carry no prebuilt row index; build it
	// from the same rows so the zero value stays correct. Production passes
	// always arrive with the builder's index.
	cpeIndex := index.cpeIndex
	if cpeIndex.mavenByArtifact == nil {
		cpeIndex = buildCPEConsumptionRowIndex(index.consumption, index.hostApps)
	}
	var raw []cpeConsumptionImpactPath
	// The index serves the same candidate rows the full scan admitted —
	// exact artifacts, alias groups, and product-token host rows — and the
	// per-row matchers below still decide. Rows are tried once each:
	// exact candidates first so an exact match wins over an alias match
	// for the same row, exactly as the ordered branches did.
	seenRows := make(map[string]struct{})
	tryMavenRow := func(row supplychainmodel.PackageConsumption) {
		if strings.TrimSpace(row.RepositoryID) == "" {
			return
		}
		if _, dup := seenRows[row.FactID]; dup {
			return
		}
		seenRows[row.FactID] = struct{}{}
		confidence, observed, ok := matchMavenConsumptionRow(parsed, product, row)
		if !ok {
			return
		}
		raw = append(raw, cpeConsumptionImpactPath{
			confidence:      confidence,
			observedVersion: observed,
			repositoryID:    strings.TrimSpace(row.RepositoryID),
			evidenceFactIDs: []string{row.FactID},
			evidenceKinds:   []string{row.EvidenceKind},
			consumption:     row,
			anchor:          "manifest",
		})
	}
	for _, row := range cpeIndex.cpeMavenExactCandidates(productNorm) {
		tryMavenRow(row)
	}
	for _, row := range cpeIndex.cpeMavenAliasCandidates(vendorNorm, productNorm) {
		tryMavenRow(row)
	}
	for _, app := range cpeIndex.cpeHostCandidates(productNorm) {
		observed, ok := matchHostApplicationRow(parsed, product, app)
		if !ok {
			continue
		}
		raw = append(raw, cpeConsumptionImpactPath{
			confidence:      cpeConsumptionConfidenceMapped,
			observedVersion: observed,
			instanceID:      strings.TrimSpace(app.InstanceID),
			evidenceFactIDs: []string{app.FactID},
			evidenceKinds:   []string{cloud.SSMHostApplicationFactKind},
			anchor:          "host_inventory",
			hostApps:        []supplychainmodel.HostApplication{app},
		})
	}
	if len(raw) == 0 {
		return nil
	}
	slices.SortFunc(raw, func(a, b cpeConsumptionImpactPath) int {
		if a.confidence != b.confidence {
			if a.confidence == cpeConsumptionConfidenceExact {
				return -1
			}
			return 1
		}
		if a.repositoryID != b.repositoryID {
			return strings.Compare(a.repositoryID, b.repositoryID)
		}
		if a.observedVersion != b.observedVersion {
			return strings.Compare(a.observedVersion, b.observedVersion)
		}
		if a.instanceID != b.instanceID {
			return strings.Compare(a.instanceID, b.instanceID)
		}
		return strings.Compare(strings.Join(a.evidenceFactIDs, "\x00"), strings.Join(b.evidenceFactIDs, "\x00"))
	})
	paths := make([]cpeConsumptionImpactPath, 0, len(raw))
	byKey := make(map[string]int, len(raw))
	for _, item := range raw {
		dedupeKey := item.repositoryID + "\x00" + item.observedVersion + "\x00" + item.instanceID
		if idx, dup := byKey[dedupeKey]; dup {
			paths[idx].evidenceFactIDs = append(paths[idx].evidenceFactIDs, item.evidenceFactIDs...)
			paths[idx].evidenceKinds = append(paths[idx].evidenceKinds, item.evidenceKinds...)
			paths[idx].hostApps = append(paths[idx].hostApps, item.hostApps...)
			continue
		}
		byKey[dedupeKey] = len(paths)
		paths = append(paths, item)
	}
	return paths
}

// matchMavenConsumptionRow joins one Maven consumption row to a CPE product
// identity. Exact needs the artifact to name the product and the group to
// carry the vendor; mapped needs a curated alias group plus the artifact
// carrying the product token. Anything else — including same-artifact
// unrelated vendors and same-group unrelated artifacts — fails closed.
func matchMavenConsumptionRow(
	parsed parsedCPE23,
	product supplychainmodel.AffectedProduct,
	row supplychainmodel.PackageConsumption,
) (string, string, bool) {
	observed := payloadcore.FirstNonBlank(strings.TrimSpace(row.ObservedVersion), strings.TrimSpace(row.InstalledVersion))
	if observed == "" {
		return "", "", false
	}
	group, artifact, ok := parseMavenCoordinate(row.PackageID)
	if !ok {
		return "", "", false
	}
	vendorNorm := normalizeCPENameToken(parsed.vendor)
	productNorm := normalizeCPENameToken(parsed.product)
	if vendorNorm == "" || productNorm == "" {
		return "", "", false
	}
	groupNorm := normalizeCPENameToken(group)
	artifactNorm := normalizeCPENameToken(artifact)
	if artifactNorm == productNorm && mavenGroupCarriesVendor(group, vendorNorm) {
		if !cpeConsumptionVersionMatches(product, observed) {
			return "", "", false
		}
		return cpeConsumptionConfidenceExact, observed, true
	}
	if aliasGroup, ok := cpeMavenAliasGroups[vendorNorm+"\x00"+productNorm]; ok &&
		groupNorm == normalizeCPENameToken(aliasGroup) &&
		strings.Contains(artifactNorm, productNorm) {
		if !cpeConsumptionVersionMatches(product, observed) {
			return "", "", false
		}
		return cpeConsumptionConfidenceMapped, observed, true
	}
	return "", "", false
}

// matchHostApplicationRow joins one SSM host application observation to a CPE
// product identity by display-name tokens. Host display names are unreliable
// ("Apache Tomcat" vs "tomcat9"), so every host match is cpe_mapped: the
// install is owned evidence, the identity is not exact.
func matchHostApplicationRow(
	parsed parsedCPE23,
	product supplychainmodel.AffectedProduct,
	app supplychainmodel.HostApplication,
) (string, bool) {
	name := strings.TrimSpace(app.Name)
	observed := strings.TrimSpace(app.Version)
	if name == "" || observed == "" {
		return "", false
	}
	vendorNorm := normalizeCPENameToken(parsed.vendor)
	productNorm := normalizeCPENameToken(parsed.product)
	if vendorNorm == "" || productNorm == "" {
		return "", false
	}
	tokens := cpeDisplayNameTokens(name)
	if !slices.Contains(tokens, productNorm) {
		return "", false
	}
	if !slices.Contains(tokens, vendorNorm) {
		if _, ok := cpeMavenAliasGroups[vendorNorm+"\x00"+productNorm]; !ok {
			return "", false
		}
	}
	if !cpeConsumptionVersionMatches(product, observed) {
		return "", false
	}
	return observed, true
}

// cpeConsumptionVersionMatches gates a CPE-consumption identity match on the
// NVD version evidence. A pinned CPE version must equal the observed version;
// a wildcard CPE version must satisfy the advisory's version bounds, and an
// unbounded wildcard (no bounds) fails closed: an identity match alone never
// reports a finding.
func cpeConsumptionVersionMatches(product supplychainmodel.AffectedProduct, observed string) bool {
	if strings.TrimSpace(observed) == "" {
		return false
	}
	if pinned := versionFromCPE23Criteria(product.Criteria); pinned != "" {
		c, ok := compareCPEVersion(observed, pinned)
		return ok && c == 0
	}
	if !affectedProductHasVersionBounds(product) {
		return false
	}
	return cpeVersionSatisfiesBounds(observed, product)
}

// parseMavenCoordinate splits a Maven package identity into group and
// artifact. It accepts purl form (pkg:maven/<group>/<artifact>[@version])
// and bare group:artifact form; anything else fails closed.
func parseMavenCoordinate(packageID string) (string, string, bool) {
	s := strings.TrimSpace(packageID)
	if strings.HasPrefix(strings.ToLower(s), "pkg:maven/") {
		s = s[len("pkg:maven/"):]
	} else if !strings.Contains(s, "/") && strings.Contains(s, ":") {
		parts := strings.SplitN(s, ":", 2)
		if strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return "", "", false
		}
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
	}
	identity, _ := splitPackagePURLVersion(s)
	parts := strings.Split(identity, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", false
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
}

// mavenGroupCarriesVendor reports whether a Maven group names the CPE vendor
// as a full dot segment, so org.example never matches an apache CPE.
func mavenGroupCarriesVendor(group, vendorNorm string) bool {
	for _, segment := range strings.Split(strings.ToLower(group), ".") {
		if normalizeCPENameToken(segment) == vendorNorm {
			return true
		}
	}
	return false
}

// normalizeCPENameToken lowercases a CPE or Maven name token and strips
// separator characters so jboss-seam, jboss_seam, and JBossSeam compare
// equal. It never merges distinct alphanumeric tokens: tomcat-native stays
// distinct from tomcat.
func normalizeCPENameToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch r {
		case '-', '_', '.', ':', '~', ' ', '\t':
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cpeDisplayNameTokens splits a host display name into normalized tokens on
// non-alphanumeric and letter-digit boundaries, so "tomcat9" and
// "Apache Tomcat" both carry a tomcat token.
func cpeDisplayNameTokens(name string) []string {
	lowered := strings.ToLower(name)
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	var prevIsDigit bool
	var prevSet bool
	for _, r := range lowered {
		isAlnum := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if !isAlnum {
			flush()
			prevSet = false
			continue
		}
		isDigit := r >= '0' && r <= '9'
		if prevSet && isDigit != prevIsDigit {
			flush()
		}
		cur.WriteRune(r)
		prevIsDigit = isDigit
		prevSet = true
	}
	flush()
	return tokens
}

// supplyChainHostAppFromEnvelope decodes one aws_ssm_host_application
// envelope into a HostApplication. It reads the sbom_attestation family's
// wire kind raw (payloadcore), mirroring how supplyChainSBOMComponentFromEnvelope
// reads sbom.component: the supply_chain_impact domain keeps its own
// quarantine contract on this read rather than importing the ssmhost family.
func supplyChainHostAppFromEnvelope(envelope facts.Envelope) (supplychainmodel.HostApplication, error) {
	const kind = cloud.SSMHostApplicationFactKind
	payload := envelope.Payload
	required := func(key string) (string, error) {
		value := payloadcore.PayloadStr(payload, key)
		if strings.TrimSpace(value) == "" {
			return "", factdecode.NewFactDecodeError(kind, &sdkfactschema.DecodeError{
				FactKind:       kind,
				Classification: sdkfactschema.ClassificationInputInvalid,
				Field:          key,
				Err:            fmt.Errorf("ssm host application is missing required field %q", key),
			})
		}
		return value, nil
	}
	var app supplychainmodel.HostApplication
	var err error
	for _, key := range []string{"partition", "account_id", "region", "instance_id", "resource_type", "source_type", "schema_version", "capture_time"} {
		if _, err = required(key); err != nil {
			return supplychainmodel.HostApplication{}, err
		}
	}
	if resourceType := payloadcore.PayloadStr(payload, "resource_type"); resourceType != "AWS::EC2::Instance" {
		return supplychainmodel.HostApplication{}, factdecode.NewFactDecodeError(kind, &sdkfactschema.DecodeError{
			FactKind:       kind,
			Classification: sdkfactschema.ClassificationInputInvalid,
			Field:          "resource_type",
			Err:            fmt.Errorf("ssm host application resource type %q is not EC2", resourceType),
		})
	}
	if sourceType := payloadcore.PayloadStr(payload, "source_type"); sourceType != "AWS:Application" {
		return supplychainmodel.HostApplication{}, factdecode.NewFactDecodeError(kind, &sdkfactschema.DecodeError{
			FactKind:       kind,
			Classification: sdkfactschema.ClassificationInputInvalid,
			Field:          "source_type",
			Err:            fmt.Errorf("ssm host application source type %q is not allowlisted", sourceType),
		})
	}
	if major := ssmSchemaMajor(payloadcore.PayloadStr(payload, "schema_version")); major != "1" {
		return supplychainmodel.HostApplication{}, factdecode.NewFactDecodeError(kind, &sdkfactschema.DecodeError{
			FactKind:       kind,
			Classification: sdkfactschema.ClassificationInputInvalid,
			Field:          "schema_version",
			Err:            fmt.Errorf("%w: ssm host application schema %q", sdkfactschema.ErrUnsupportedSchemaMajor, payloadcore.PayloadStr(payload, "schema_version")),
		})
	}
	app.FactID = envelope.FactID
	app.InstanceID = payloadcore.PayloadStr(payload, "instance_id")
	app.Name = payloadcore.PayloadStr(payload, "name")
	app.Version = payloadcore.PayloadStr(payload, "version")
	app.PackageID = payloadcore.PayloadStr(payload, "package_id")
	return app, nil
}

// ssmSchemaMajor returns the major component of a dotted schema version.
func ssmSchemaMajor(version string) string {
	if cut := strings.Index(version, "."); cut >= 0 {
		return version[:cut]
	}
	return version
}
