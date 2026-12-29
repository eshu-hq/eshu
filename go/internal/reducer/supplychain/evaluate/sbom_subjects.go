// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/sbomattest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

type supplyChainSBOMPath struct {
	component  supplychainmodel.SBOMComponent
	attachment supplychainmodel.Attachment
}

// AppendSupplyChainImpactPackageFindings classifies each verified image subject
// independently and leaves unassociated manifest and OS evidence on its own path.
func AppendSupplyChainImpactPackageFindings(
	findings []scfinding.SupplyChainImpactFinding,
	cves advisory.SupplyChainCVEGroup,
	pkgs []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) []scfinding.SupplyChainImpactFinding {
	// The liveness filter runs here on the whole index for the group's naming:
	// the representative, paths, narrowing, and outcome read the filtered
	// group exactly as before, so a retracted record the whole-group anchor
	// keeps still names the group. The fleet fanout below still shards every
	// row any fact of the group joins, and every shard's verdict filters the
	// unfiltered group on its own index, so an anchor is judged on the scope
	// it anchors (#10034, the different-vendor group limit).
	cves, filtered := LiveAdvisoryPackages(cves, pkgs, index)
	pkg := advisory.RepresentativeAffectedPackage(filtered)
	paths := supplyChainSBOMPaths(pkg, index)
	reselected := false
	decided := ""
	if len(paths) == 0 {
		// Mixed rows under a blank ecosystem: classify the versioned rows, which have
		// no base row, apart from the rows with no version, which do (ruling 9990-f6).
		if versioned, versionless, split := SplitDirectBlankGroupByRowVersion(filtered, pkg, index); split {
			findings = AppendSupplyChainImpactPackageFindings(findings, cves, filtered, versioned)
			return AppendSupplyChainImpactPackageFindings(findings, cves, filtered, versionless)
		}
		// No SBOM path: let the facts that join the installed row decide the
		// finding when source order picked one with no anchor at all, or a blank
		// ecosystem that joins beside a fact that cannot (#9990).
		joining, wasReselected, narrowed, probe := WithJoinableOSRepresentative(filtered, pkg, index)
		decided = probe
		if narrowed {
			filtered, reselected = joining, wasReselected
			pkg = advisory.RepresentativeAffectedPackage(filtered)
			paths = supplyChainSBOMPaths(pkg, index)
		}
	}
	index.RecordOSRepresentativeOutcome(filtered, pkg, reselected, len(paths) > 0, decided)
	if len(paths) == 0 {
		return appendSupplyChainImpactFleetOSFindings(findings, cves, pkgs, filtered, index, true)
	}
	if len(paths) == 1 && firstConsumption(pkg.PackageID, index.Consumption).FactID == "" && !HasMatchingOSPackage(pkg, index) {
		return AppendSupplyChainImpactFinding(findings, classifySupplyChainImpactPackage(cves, filtered, index, false))
	}
	pathDigests := make(map[string]bool, len(paths))
	for _, path := range paths {
		if path.attachment.SubjectDigest != "" {
			pathDigests[path.attachment.SubjectDigest] = true
		}
	}
	osByDigest := map[string]map[string][]supplychainmodel.OSPackage{}
	baseOS := map[string][]supplychainmodel.OSPackage{}
	vendorSource := version.ClassifyAffectedPackageAdvisorySource(pkg)
	for _, key := range version.AffectedOSPackageLookupKeys(pkg) {
		for _, installed := range index.OsPackages[key] {
			if !osPackageMatchesAffectedPackage(installed, pkg, vendorSource) {
				continue
			}
			analysis := index.scannerAnalyses[supplychainmodel.ScopeGenerationKey(installed.ScopeID, installed.GenerationID)]
			if pathDigests[analysis.ImageDigest] && analysis.ImageDigest != "" {
				if osByDigest[analysis.ImageDigest] == nil {
					osByDigest[analysis.ImageDigest] = map[string][]supplychainmodel.OSPackage{}
				}
				osByDigest[analysis.ImageDigest][key] = append(osByDigest[analysis.ImageDigest][key], installed)
			} else {
				baseOS[key] = append(baseOS[key], installed)
			}
		}
	}
	for _, path := range paths {
		scoped := index
		scoped.components = []supplychainmodel.SBOMComponent{path.component}
		scoped.attachments = map[string]supplychainmodel.Attachment{path.component.DocumentID: path.attachment}
		// A package manifest does not identify which image contains its package.
		// Repository coincidence alone cannot establish this association.
		scoped.Consumption = nil
		if path.attachment.SubjectDigest != "" {
			scoped.OsPackages = osByDigest[path.attachment.SubjectDigest]
		} else {
			scoped.OsPackages = nil
		}
		findings = AppendSupplyChainImpactFinding(findings, classifySupplyChainImpactPackage(cves, filtered, scoped, false))
	}
	// Keep independently owned manifest and scan evidence visible. A scanner
	// digest without a matching SBOM is still a valid OS-package path, and these
	// rows split the way the no-SBOM fleet does, so a row here cannot decide the
	// finding for another image or release line by arriving first (#9984).
	base := index
	base.components = nil
	base.OsPackages = baseOS
	if len(consumptionRepositoriesForPackage(pkg.PackageID, base.Consumption)) > 0 || HasMatchingOSPackage(pkg, base) {
		findings = appendSupplyChainImpactFleetOSFindings(findings, cves, filtered, filtered, base, false)
	}
	return findings
}

// appendSupplyChainImpactManifestFindings classifies one finding per consuming
// repository instead of one representative consumption per package (issue
// #9725). A single firstConsumption winner silently drops every other
// consumer — every non-lockfile manifest row loses to the preferred lockfile
// row — so each distinct repository classifies over its own rows. Within a
// repository each distinct observed version classifies once (#11113,
// splitRepositoryConsumptionByVersion), and firstConsumption picks the
// representative row within a version; a repository whose rows carry no
// version keeps one finding.
// Repositories sort for deterministic output; the writer and coalesce keys
// already carry repository_id, so per-repo findings persist side by side.
// With no consumption rows the single unscoped classification stands (OS-only
// evidence, or the owned-anchor drop when nothing anchors the package).
func appendSupplyChainImpactManifestFindings(
	findings []scfinding.SupplyChainImpactFinding,
	cves advisory.SupplyChainCVEGroup,
	pkgs []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
	narrowPerShard bool,
) []scfinding.SupplyChainImpactFinding {
	pkg := advisory.RepresentativeAffectedPackage(pkgs)
	grouped := groupConsumptionRowsByRepository(index.Consumption[pkg.PackageID])
	if len(grouped) == 0 {
		return AppendSupplyChainImpactFinding(findings, classifySupplyChainImpactPackage(cves, pkgs, index, narrowPerShard))
	}
	repositories := make([]string, 0, len(grouped))
	for repositoryID := range grouped {
		repositories = append(repositories, repositoryID)
	}
	sort.Strings(repositories)
	for _, repositoryID := range repositories {
		// One repository can install several versions of a package; each
		// classifies once so a fixed row cannot hide a vulnerable one (#11113).
		for _, rows := range splitRepositoryConsumptionByVersion(pkg.Ecosystem, grouped[repositoryID]) {
			scoped := index
			scoped.Consumption = map[string][]supplychainmodel.PackageConsumption{pkg.PackageID: rows}
			findings = AppendSupplyChainImpactFinding(findings, classifySupplyChainImpactPackage(cves, pkgs, scoped, narrowPerShard))
		}
	}
	return findings
}

// groupConsumptionRowsByRepository partitions one package's consumption rows
// by repository in a single pass, preserving index order within each
// repository so firstConsumption keeps its within-repository preference
// (issue #10972). Blank repository rows cannot anchor a finding and are
// excluded, matching consumptionRepositoriesForPackage; the key is the raw
// repository ID. Each repository's slice is freshly appended, never an alias
// of the index slice.
func groupConsumptionRowsByRepository(
	rows []supplychainmodel.PackageConsumption,
) map[string][]supplychainmodel.PackageConsumption {
	grouped := make(map[string][]supplychainmodel.PackageConsumption)
	for _, row := range rows {
		if strings.TrimSpace(row.RepositoryID) == "" {
			continue
		}
		grouped[row.RepositoryID] = append(grouped[row.RepositoryID], row)
	}
	return grouped
}

// appendSupplyChainImpactFleetOSFindings classifies each digest's installed
// rows independently (issue #9858). Without SBOM subjects the fleet-wide pass
// kept the first matching installed row, so a fixed image's row silenced a
// vulnerable image (and vice versa) by input order. Each digest classifies
// over its own scoped index, the osByDigest scoping of the SBOM path above,
// through the same manifest fanout, so per-repository composition is
// unchanged.
//
// A digest classifies once per (release line, installed version) it holds
// (#10057). The first row used to decide the digest's one finding, so a digest
// holding a version below the fix could read known fixed by row order. A digest
// that holds one version on one release line still yields one finding.
//
// Rows no sibling analysis resolves to a digest classify the same way (#9984):
// the first of them used to decide one finding for every host. With no
// matching row at all the whole index classifies once. That covers every
// non-OS advisory and an OS advisory that joins no installed row.
func appendSupplyChainImpactFleetOSFindings(
	findings []scfinding.SupplyChainImpactFinding,
	cves advisory.SupplyChainCVEGroup,
	pkgs []supplychainmodel.AffectedPackage,
	wholeFiltered []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
	narrowPerShard bool,
) []scfinding.SupplyChainImpactFinding {
	osByDigest, baseOS := groupOSPackagesByDigest(pkgs, index)
	if len(osByDigest) == 0 && len(baseOS) == 0 {
		if narrowPerShard {
			// The scope is the whole index the naming already filtered and
			// narrowed, so this reuses its pair instead of recomputing both.
			return appendSupplyChainImpactManifestFindings(findings, cves, wholeFiltered, index, false)
		}
		return appendSupplyChainImpactManifestFindings(findings, cves, pkgs, index, false)
	}
	digests := make([]string, 0, len(osByDigest))
	for digest := range osByDigest {
		digests = append(digests, digest)
	}
	sort.Strings(digests)
	for _, digest := range digests {
		// One digest can hold more than one installed version under a package
		// key, and the classifier reads one row per index, so the first row
		// would decide the digest's only finding (#10057). Each (release line,
		// version) shard classifies on its own, as the digest-less rows do.
		for _, shard := range advisory.SplitOSPackagesByReleaseLine(osByDigest[digest]) {
			scoped := index
			scoped.OsPackages = shard
			findings = appendSupplyChainImpactManifestFindings(findings, cves, pkgs, scoped, narrowPerShard)
		}
	}
	for _, shard := range advisory.SplitOSPackagesByReleaseLine(baseOS) {
		scoped := index
		scoped.OsPackages = shard
		findings = appendSupplyChainImpactManifestFindings(findings, cves, pkgs, scoped, narrowPerShard)
	}
	return findings
}

// groupOSPackagesByDigest partitions the group's matching installed rows by
// the image digest their sibling scanner analysis resolves, mirroring the
// osByDigest partition in appendSupplyChainImpactPackageFindings. Rows with
// no digest-bearing sibling stay in base for splitOSPackagesByReleaseLine.
//
// It unions every fact's matching rows, not just the representative's
// (#10034, the different-vendor group limit): the representative names the
// group, but a fact it outranks can join rows it never meets, and those rows
// still classify on their own shards. A row lands under its first matching
// key; the digest partition is row-intrinsic and the classifier merges rows
// across keys, so key assignment never changes a verdict.
func groupOSPackagesByDigest(
	pkgs []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) (map[string]map[string][]supplychainmodel.OSPackage, map[string][]supplychainmodel.OSPackage) {
	byDigest := map[string]map[string][]supplychainmodel.OSPackage{}
	base := map[string][]supplychainmodel.OSPackage{}
	seen := make(map[string]bool)
	for _, pkg := range pkgs {
		vendorSource := version.ClassifyAffectedPackageAdvisorySource(pkg)
		for _, key := range version.AffectedOSPackageLookupKeys(pkg) {
			for _, installed := range index.OsPackages[key] {
				if seen[installed.FactID] {
					continue
				}
				if !osPackageMatchesAffectedPackage(installed, pkg, vendorSource) {
					continue
				}
				seen[installed.FactID] = true
				analysis := index.scannerAnalyses[supplychainmodel.ScopeGenerationKey(installed.ScopeID, installed.GenerationID)]
				if analysis.ImageDigest != "" {
					if byDigest[analysis.ImageDigest] == nil {
						byDigest[analysis.ImageDigest] = map[string][]supplychainmodel.OSPackage{}
					}
					byDigest[analysis.ImageDigest][key] = append(byDigest[analysis.ImageDigest][key], installed)
				} else {
					base[key] = append(base[key], installed)
				}
			}
		}
	}
	return byDigest, base
}

// consumptionRepositoriesForPackage returns the sorted distinct non-blank
// repository IDs with consumption rows for a package. Blank repository rows
// cannot anchor a finding, matching the firstConsumption skip.
func consumptionRepositoriesForPackage(
	packageID string,
	consumption map[string][]supplychainmodel.PackageConsumption,
) []string {
	var repositories []string
	seen := make(map[string]bool)
	for _, row := range consumption[packageID] {
		if strings.TrimSpace(row.RepositoryID) == "" || seen[row.RepositoryID] {
			continue
		}
		seen[row.RepositoryID] = true
		repositories = append(repositories, row.RepositoryID)
	}
	sort.Strings(repositories)
	return repositories
}

// HasMatchingOSPackage executes supply-chain reducer logic in the evaluate package.
func HasMatchingOSPackage(pkg supplychainmodel.AffectedPackage, index SupplyChainImpactIndex) bool {
	_, ok, _ := firstOSPackageImpactPath(pkg, index)
	return ok
}

func supplyChainSBOMPaths(pkg supplychainmodel.AffectedPackage, index SupplyChainImpactIndex) []supplyChainSBOMPath {
	var paths []supplyChainSBOMPath
	for _, component := range index.components {
		if !version.ComponentMatchesAffectedPackage(component, pkg) {
			continue
		}
		attachment := index.attachments[component.DocumentID]
		if isHostSBOMAttachment(attachment) {
			paths = append(paths, supplyChainSBOMPath{component, attachment})
			continue
		}
		if attachment.SubjectDigest == "" || IsRejectedSBOMAttachmentStatus(attachment.Status) {
			continue
		}
		image := index.Images[attachment.SubjectDigest]
		if image.Digest == "" || unusableSupplyChainImageIdentityReason(image) != "" {
			continue
		}
		paths = append(paths, supplyChainSBOMPath{component, attachment})
	}
	sort.Slice(paths, func(i, j int) bool {
		a, b := paths[i], paths[j]
		if a.attachment.SubjectDigest != b.attachment.SubjectDigest {
			return a.attachment.SubjectDigest < b.attachment.SubjectDigest
		}
		if a.attachment.SubjectKind != b.attachment.SubjectKind {
			return a.attachment.SubjectKind < b.attachment.SubjectKind
		}
		if a.attachment.SubjectID != b.attachment.SubjectID {
			return a.attachment.SubjectID < b.attachment.SubjectID
		}
		if a.component.Version != b.component.Version {
			return a.component.Version < b.component.Version
		}
		if a.component.PURL != b.component.PURL {
			return a.component.PURL < b.component.PURL
		}
		return a.component.FactID < b.component.FactID
	})
	return paths
}

// CoalesceAndSortSupplyChainImpactFindings executes supply-chain reducer logic in the evaluate package.
func CoalesceAndSortSupplyChainImpactFindings(findings []scfinding.SupplyChainImpactFinding) []scfinding.SupplyChainImpactFinding {
	if len(findings) < 2 {
		return findings
	}
	keys := sortSupplyChainImpactFindings(findings, true)
	out := findings[:0]
	var groupKey string
	for i, finding := range findings {
		key := keys[i]
		if len(out) == 0 || key != groupKey {
			out = append(out, finding)
			groupKey = key
			continue
		}
		previous := &out[len(out)-1]
		conflict := previous.MatchReason != finding.MatchReason || previous.Confidence != finding.Confidence
		// Two findings share a writer identity without sharing an SBOM when the
		// identity cannot tell digest-less release lines apart (a purl with no
		// distro qualifier, #9984). Their disagreement is not a conflict between
		// SBOM components, so it must not wear that label.
		fromSBOM := findingHasSBOMComponentPath(*previous) || findingHasSBOMComponentPath(finding)
		previous.EvidenceFactIDs = payloadcore.UniqueSortedStrings(append(previous.EvidenceFactIDs, finding.EvidenceFactIDs...))
		previous.EvidencePath = payloadcore.UniqueSortedStrings(append(previous.EvidencePath, finding.EvidencePath...))
		previous.MissingEvidence = payloadcore.UniqueSortedStrings(append(previous.MissingEvidence, finding.MissingEvidence...))
		if conflict && !fromSBOM {
			// The sort keeps the lesser reason in previous, so the reason does not
			// depend on arrival order. Differing confidence settles on the weaker.
			if previous.Confidence != finding.Confidence {
				previous.Confidence = "partial"
			}
			*previous = AppendSupplyChainImpactFinding(nil, *previous)[0]
		} else if conflict {
			previous.Status = scfinding.SupplyChainImpactPossiblyAffected
			previous.Confidence = "partial"
			previous.MatchReason = version.SupplyChainVersionReasonSBOMVersionConflict
			previous.RuntimeReachability = coalescedSBOMConflictReachability(*previous, finding)
			previous.MissingEvidence = payloadcore.UniqueSortedStrings(append(previous.MissingEvidence, version.SupplyChainMissingSBOMVersionConflict))
			*previous = AppendSupplyChainImpactFinding(nil, *previous)[0]
		}
	}
	sortSupplyChainImpactFindings(out, false)
	return out
}

func coalescedSBOMConflictReachability(previous, finding scfinding.SupplyChainImpactFinding) string {
	for _, reach := range []string{previous.RuntimeReachability, finding.RuntimeReachability} {
		if reach == "ami_sbom" || reach == "host_sbom" {
			return reach
		}
	}
	if strings.TrimSpace(previous.SubjectDigest) == "" && sbomattest.IsHostSubjectKind(previous.SubjectKind) {
		if strings.EqualFold(strings.TrimSpace(previous.SubjectKind), sbomattest.SubjectKindAMI) {
			return "ami_sbom"
		}
		return "host_sbom"
	}
	return "image_sbom"
}

// keyedSupplyChainImpactFindings sorts findings by a stable key computed once
// per finding. The key is a JSON marshal of the logical identity, so computing
// it inside a comparator cost two marshals per comparison and grew with
// n log n; a digest holding several versions multiplies n (#10057).
type keyedSupplyChainImpactFindings struct {
	findings []scfinding.SupplyChainImpactFinding
	keys     []string
	tieBreak bool
}

func (k keyedSupplyChainImpactFindings) Len() int { return len(k.findings) }

func (k keyedSupplyChainImpactFindings) Swap(i, j int) {
	k.findings[i], k.findings[j] = k.findings[j], k.findings[i]
	k.keys[i], k.keys[j] = k.keys[j], k.keys[i]
}

func (k keyedSupplyChainImpactFindings) Less(i, j int) bool {
	if k.keys[i] != k.keys[j] {
		return k.keys[i] < k.keys[j]
	}
	if !k.tieBreak {
		return false
	}
	if k.findings[i].MatchReason != k.findings[j].MatchReason {
		return k.findings[i].MatchReason < k.findings[j].MatchReason
	}
	return k.findings[i].ImageRef < k.findings[j].ImageRef
}

// sortSupplyChainImpactFindings orders findings by stable key, then, when
// tieBreak is set, by match reason and image ref. It marshals each key once and
// swaps keys with their findings, so the order is identical to comparing
// supplyChainImpactStableKey directly, ties included: sort.Sort and sort.Slice
// run the same pdqsort over the same sequence of comparisons. It returns the
// keys in sorted order, aligned index for index with findings.
func sortSupplyChainImpactFindings(findings []scfinding.SupplyChainImpactFinding, tieBreak bool) []string {
	keys := make([]string, len(findings))
	for i := range findings {
		keys[i] = SupplyChainImpactStableKey(findings[i])
	}
	sort.Sort(keyedSupplyChainImpactFindings{findings: findings, keys: keys, tieBreak: tieBreak})
	return keys
}

// findingHasSBOMComponentPath reports whether classification read an SBOM
// component for the finding, which is the only evidence the SBOM-conflict label
// speaks about.
func findingHasSBOMComponentPath(finding scfinding.SupplyChainImpactFinding) bool {
	return slices.Contains(finding.EvidencePath, chain.SBOMComponentFactKind)
}

// SupplyChainImpactStableKey executes supply-chain reducer logic in the evaluate package.
func SupplyChainImpactStableKey(finding scfinding.SupplyChainImpactFinding) string {
	identity, err := json.Marshal(SupplyChainImpactLogicalIdentity(finding))
	if err != nil {
		panic(err)
	}
	return string(identity)
}
