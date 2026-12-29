// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/lifecycle"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/ssm"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func applyPythonSupplyChainReachability(
	finding *scfinding.SupplyChainImpactFinding,
	pkgs []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) []string {
	if scversion.NormalizedSupplyChainVersionEcosystem(finding.Ecosystem) != "pypi" {
		return nil
	}
	repositoryID := strings.TrimSpace(finding.RepositoryID)
	if repositoryID == "" {
		return []string{"python parser repository scope missing"}
	}
	evidence, ok := index.pythonReachability[repositoryID]
	if !ok || !evidence.HasParserEvidence() {
		return []string{"python parser or SCIP reachability evidence missing"}
	}
	identities := reach.PythonPackageAPIIdentities(advisory.RepresentativeAffectedPackage(pkgs))
	if len(identities) == 0 {
		return evidence.AmbiguousMissingEvidence("python package API identity missing")
	}
	for _, identity := range identities {
		if factIDs := evidence.CallFactIDs(identity); len(factIDs) > 0 {
			finding.RuntimeReachability = reach.PythonReachabilityParserCall
			reach.AppendPythonReachabilityEvidence(finding, factIDs)
			return nil
		}
		if factIDs := evidence.ScipCallFactIDs(identity); len(factIDs) > 0 {
			finding.RuntimeReachability = reach.PythonReachabilitySCIPCall
			reach.AppendPythonReachabilityEvidence(finding, factIDs)
			return nil
		}
		if factIDs := evidence.DecoratorFactIDs(identity); len(factIDs) > 0 {
			finding.RuntimeReachability = reach.PythonReachabilityParserDecorator
			reach.AppendPythonReachabilityEvidence(finding, factIDs)
			return nil
		}
		if factIDs := evidence.ImportFactIDs(identity); len(factIDs) > 0 {
			finding.RuntimeReachability = reach.PythonReachabilityParserImport
			reach.AppendPythonReachabilityEvidence(finding, factIDs)
			return nil
		}
	}
	return evidence.AmbiguousMissingEvidence("python package API evidence missing")
}

// PreserveCanonicalSourceAdvisoryMembers records native source advisory ids
// (such as GHSA-..., GO-..., PYSEC-...) in AdvisoryGroupMembers whenever a
// non-OS finding is canonically named by its CVE id (#11103), so source-id
// query filters (#11116) and advisory-scoped suppressions (#10409) match even
// when alias grouping did not form a multi-record component. Upstream copies
// and quarantined findings are excluded.
func PreserveCanonicalSourceAdvisoryMembers(
	finding *scfinding.SupplyChainImpactFinding,
	cves []supplychainmodel.ImpactCVE,
	pkgs []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) {
	if finding.AdvisoryID != finding.CVEID {
		return
	}
	if _, isCVE := advisory.UpstreamCVEKey(finding.CVEID); !isCVE {
		return
	}
	if index.AliasGroups[finding.CVEID].MissingEvidence != "" {
		return
	}
	var foreign []string
	for _, cve := range cves {
		if !cve.UpstreamCopy && cve.AdvisoryID != "" && cve.AdvisoryID != finding.AdvisoryID {
			foreign = append(foreign, cve.AdvisoryID)
		}
	}
	for _, pkg := range pkgs {
		if !pkg.UpstreamCopy && pkg.AdvisoryID != "" && pkg.AdvisoryID != finding.AdvisoryID {
			foreign = append(foreign, pkg.AdvisoryID)
		}
	}
	if len(foreign) == 0 {
		return
	}
	members := append([]string{finding.CVEID}, finding.AdvisoryGroupMembers...)
	members = append(members, foreign...)
	sort.Strings(members)
	finding.AdvisoryGroupMembers = slices.Compact(members)
}

func applyGoSupplyChainReachability(
	finding *scfinding.SupplyChainImpactFinding,
	pkgs []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) []string {
	if scversion.NormalizedSupplyChainVersionEcosystem(finding.Ecosystem) != "gomod" {
		return nil
	}
	modulePath := advisory.RepresentativeAffectedPackage(pkgs).Name
	goFinding, ok := index.GoReachability[reach.GoSupplyChainReachabilityKey(finding.CVEID, modulePath, finding.RepositoryID)]
	if !ok {
		return []string{"govulncheck call-graph evidence missing"}
	}
	if goFinding.Reachability != "" {
		finding.RuntimeReachability = string(goFinding.Reachability)
	}
	finding.GoScanLevel = goFinding.ScanLevel
	finding.GoScanMode = goFinding.ScanMode
	finding.GoScannerVersion = goFinding.ScannerVersion
	finding.GoTraceCount = goFinding.TraceCount
	finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, goFinding.EvidenceFactIDs...)
	finding.EvidencePath = append(finding.EvidencePath, reach.GoSupplyChainReachabilityEvidencePath(goFinding)...)
	finding.EvidenceFactIDs = payloadcore.UniqueSortedStrings(finding.EvidenceFactIDs)
	finding.EvidencePath = payloadcore.UniqueSortedStrings(finding.EvidencePath)
	return goFinding.MissingEvidence
}

// retraction returns the retraction of a CVE group judged on its CVE facts
// alone. The product path uses it: a CPE finding has no affected_package
// sources, so the CVE facts are every contributing source.
func (idx SupplyChainImpactIndex) retractionForGroup(g advisory.SupplyChainCVEGroup) *scfinding.AdvisoryRetraction {
	return idx.retractionFor(g.CveID, advisory.BuildAdvisoryProvenanceObservations(g.Observations, nil))
}

// retractionFor is retractionFromObservations guarded by the unreadable-record
// rule: a CVE with any vulnerability.cve fact quarantined by a failed decode is
// never retracted, because the unreadable record may be the live source that
// still asserts it. Showing the finding is the safe direction; the quarantine
// is already counted and dead-lettered for the operator.
func (idx SupplyChainImpactIndex) retractionFor(cveID string, observations []advisory.AdvisoryProvenanceObservation) *scfinding.AdvisoryRetraction {
	if _, unreadable := idx.unreadableCVEs[cveID]; unreadable {
		return nil
	}
	return advisory.RetractionFromObservations(observations)
}

// recordUnreadableSupplyChainCVE notes the group key of a quarantined
// vulnerability.cve envelope, read from its raw payload because the typed decode
// failed. It uses supplyChainCVEGroupKey, the key the decode would have given the
// record, with real strings only: a cve_id of the wrong JSON type falls back to
// the advisory id, as the decode's own key would. An envelope with neither
// cannot be tied to a group.
func recordUnreadableSupplyChainCVE(index *SupplyChainImpactIndex, envelope facts.Envelope) {
	key := advisory.SupplyChainCVEGroupKey(
		payloadcore.SemanticPayloadString(envelope.Payload, "cve_id"),
		payloadcore.SemanticPayloadString(envelope.Payload, "advisory_id"),
	)
	if key != "" {
		index.unreadableCVEs[key] = struct{}{}
	}
}

// supplyChainHostAppFromEnvelope decodes one aws_ssm_host_application
// envelope into a HostApplication while keeping supply_chain_impact's
// input_invalid quarantine contract without importing ssmhost decode logic.
func supplyChainHostAppFromEnvelope(envelope facts.Envelope) (supplychainmodel.HostApplication, error) {
	const kind = cloud.SSMHostApplicationFactKind
	payload := envelope.Payload
	inputErr := func(field string, err error) error {
		return factdecode.NewFactDecodeError(kind, &factschema.DecodeError{
			FactKind:       kind,
			Classification: factschema.ClassificationInputInvalid,
			Field:          field,
			Err:            err,
		})
	}
	for _, key := range []string{"partition", "account_id", "region", "instance_id", "resource_type", "source_type", "schema_version", "capture_time"} {
		if strings.TrimSpace(payloadcore.PayloadStr(payload, key)) == "" {
			return supplychainmodel.HostApplication{}, inputErr(key, fmt.Errorf("ssm host application is missing required field %q", key))
		}
	}
	if resourceType := payloadcore.PayloadStr(payload, "resource_type"); resourceType != "AWS::EC2::Instance" {
		return supplychainmodel.HostApplication{}, inputErr("resource_type", fmt.Errorf("ssm host application resource type %q is not EC2", resourceType))
	}
	if sourceType := payloadcore.PayloadStr(payload, "source_type"); sourceType != "AWS:Application" {
		return supplychainmodel.HostApplication{}, inputErr("source_type", fmt.Errorf("ssm host application source type %q is not allowlisted", sourceType))
	}
	if major := SsmSchemaMajor(payloadcore.PayloadStr(payload, "schema_version")); major != "1" {
		return supplychainmodel.HostApplication{}, inputErr("schema_version", fmt.Errorf("%w: ssm host application schema %q", factschema.ErrUnsupportedSchemaMajor, payloadcore.PayloadStr(payload, "schema_version")))
	}
	return supplychainmodel.HostApplication{
		FactID:     envelope.FactID,
		InstanceID: payloadcore.PayloadStr(payload, "instance_id"),
		Name:       payloadcore.PayloadStr(payload, "name"),
		Version:    payloadcore.PayloadStr(payload, "version"),
		PackageID:  payloadcore.PayloadStr(payload, "package_id"),
	}, nil
}

// SsmSchemaMajor returns the major component of a dotted schema version.
func SsmSchemaMajor(version string) string {
	if cut := strings.Index(version, "."); cut >= 0 {
		return version[:cut]
	}
	return version
}

func collectSSMEOLSpecs(apps []ssm.HostApplicationRecord, asOf time.Time) []lifecycle.StandaloneSpec {
	var specs []lifecycle.StandaloneSpec
	for _, app := range apps {
		risk, ok := lifecycle.ResolveArtifact("ssm", app.PackageName, "", app.Version, asOf)
		if !ok || !lifecycle.IsActionableEOL(risk) {
			continue
		}
		spec := newStandaloneEOLSpec(
			risk, "ssm", app.PackageID, app.PackageName, "", app.Version, ssm.RuntimeReachabilitySSMHost,
			append(slices.Clone(app.EvidencePath), "eol_catalog"), app.EvidenceFacts,
		)
		spec.SubjectKind = app.SubjectKind
		spec.SubjectID = app.SubjectID
		spec.HostInstanceID = app.HostInstanceID
		specs = append(specs, spec)
	}
	return specs
}

func applyJVMSupplyChainReachability(
	finding *scfinding.SupplyChainImpactFinding,
	consumption supplychainmodel.PackageConsumption,
	index SupplyChainImpactIndex,
) []string {
	if !reach.JvmPackageManager(finding.Ecosystem) {
		return nil
	}
	missing := reach.JvmReachabilityBaselineMissingEvidence(consumption)
	if consumption.RepositoryID == "" {
		return append(missing, "jvm repository evidence missing")
	}
	if !strings.EqualFold(consumption.DependencyResolutionState, "resolved") {
		return append(missing, "jvm dependency resolver evidence missing")
	}
	if len(consumption.PackageAPIPackages) == 0 || strings.TrimSpace(consumption.PackageAPIIdentitySource) == "" {
		return append(missing, "jvm package API identity evidence missing")
	}
	usage, ok := index.jvmReachability.Match(consumption.RepositoryID, consumption.PackageAPIPackages)
	if !ok {
		return append(missing, "jvm parser or SCIP package usage evidence missing")
	}
	finding.RuntimeReachability = reach.JvmRuntimeReachabilityPackageAPIReachable
	finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, usage.EvidenceFactIDs...)
	finding.EvidencePath = append(finding.EvidencePath, factload.FactKindFile, usage.EvidenceKind, consumption.PackageAPIIdentitySource)
	finding.EvidenceFactIDs = payloadcore.UniqueSortedStrings(finding.EvidenceFactIDs)
	finding.EvidencePath = payloadcore.UniqueSortedStrings(finding.EvidencePath)
	return missing
}

func applyJSTSPackageReachability(
	finding *scfinding.SupplyChainImpactFinding,
	index SupplyChainImpactIndex,
) []string {
	if finding == nil || scversion.NormalizedSupplyChainVersionEcosystem(finding.Ecosystem) != "npm" {
		return nil
	}
	if finding.Status == scfinding.SupplyChainImpactNotAffectedKnownFixed {
		return nil
	}
	packageName := reach.NpmPackageNameForReachability(*finding)
	if packageName == "" {
		finding.RuntimeReachability = scfinding.JsTSPackageAPIMissingEvidence
		return []string{reach.JsTSPackageIdentityMissingReason}
	}
	repositoryID := strings.TrimSpace(finding.RepositoryID)
	repo := index.jsTSPackageReachability.Repositories[repositoryID]
	if repo == nil || !repo.HasParserOrSCIP {
		finding.RuntimeReachability = scfinding.JsTSPackageAPIMissingEvidence
		return []string{reach.JsTSParserOrSCIPMissingReason}
	}
	normalizedPackage := reach.NormalizeNPMName(packageName)
	if usage, ok := repo.Packages[normalizedPackage]; ok {
		finding.RuntimeReachability = usage.Evidence
		if usage.FactID != "" {
			finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, usage.FactID)
			finding.EvidencePath = append(finding.EvidencePath, factload.FactKindFile)
		}
		return nil
	}
	baseName := reach.NpmPackageBaseName(normalizedPackage)
	_, scopedBaseWasSeen := repo.AmbiguousBases[baseName]
	_, unscopedBaseWasSeen := repo.Packages[baseName]
	if scopedBaseWasSeen || (strings.HasPrefix(normalizedPackage, "@") && unscopedBaseWasSeen) {
		finding.RuntimeReachability = scfinding.JsTSPackageAPIAmbiguousEvidence
		return []string{reach.JsTSPackageAPIAmbiguousReason}
	}
	finding.RuntimeReachability = scfinding.JsTSPackageAPIUnknownEvidence
	return []string{reach.JsTSPackageAPIMissingReason}
}
