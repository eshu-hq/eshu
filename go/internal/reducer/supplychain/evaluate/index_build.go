// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"fmt"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/ssm"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// BuildSupplyChainImpactIndexWithQuarantine is the quarantine-aware index
// builder buildSupplyChainImpactFindingsWithQuarantine calls directly so the
// reducer intent path can report each malformed vulnerability.* fact as a
// visible input_invalid dead-letter via factdecode.RecordQuarantinedFacts. Seven kinds
// decode through the typed contracts seam via addSupplyChainImpactIndexEntry:
// vulnerability.cve, .affected_package, .affected_product, .os_package,
// .epss_score, .known_exploited, and scanner_worker.analysis
// (go_module_evidence/go_call_reachability decode separately, through
// classifyGoVulnerabilityReachabilityWithQuarantine below). A fact missing a
// required identity field is routed through
// factdecode.PartitionDecodeFailures into the returned quarantine list rather than
// silently excluded from the index with no operator signal; any OTHER decode
// error (a transient condition factdecode.PartitionDecodeFailures does not quarantine)
// is returned fatally so the caller fails the whole intent for durable
// triage.
// buildSupplyChainImpactIndexWithQuarantine accepts an optional alias
// grouping config (supplyChainAliasGroupConfig): with none the grouping pass
// runs enabled with empty operator lists; a truncated evidence load passes
// the disabled config so a partial alias graph never group-keys a finding.
func BuildSupplyChainImpactIndexWithQuarantine(envelopes []facts.Envelope, configs ...advisory.SupplyChainAliasGroupConfig) (SupplyChainImpactIndex, []factdecode.QuarantinedFact, error) {
	return BuildSupplyChainImpactIndexWithQuarantineAt(envelopes, time.Time{}, configs...)
}

// BuildSupplyChainImpactIndexWithQuarantineAt executes supply-chain reducer logic in the evaluate package.
func BuildSupplyChainImpactIndexWithQuarantineAt(envelopes []facts.Envelope, asOf time.Time, configs ...advisory.SupplyChainAliasGroupConfig) (SupplyChainImpactIndex, []factdecode.QuarantinedFact, error) {
	index := SupplyChainImpactIndex{
		AffectedPackages:        map[string][]supplychainmodel.AffectedPackage{},
		AffectedProducts:        map[string][]supplychainmodel.AffectedProduct{},
		Consumption:             map[string][]supplychainmodel.PackageConsumption{},
		OsPackages:              map[string][]supplychainmodel.OSPackage{},
		hosts:                   map[string][]supplychainmodel.HostInstance{},
		attachments:             map[string]supplychainmodel.Attachment{},
		Images:                  map[string]advisory.SupplyChainImageIdentity{},
		RiskSignals:             map[string]supplychainmodel.RiskSignals{},
		scannerAnalyses:         map[string]supplychainmodel.ScannerAnalysis{},
		jsTSPackageReachability: reach.BuildJSTSPackageReachabilityIndex(envelopes),
		pythonReachability:      map[string]reach.PythonReachabilityRepositoryEvidence{},
		jvmReachability:         reach.BuildJVMReachabilityIndex(envelopes),
		unreadableCVEs:          map[string]struct{}{},
	}
	// Computed once over the full batch (#5887): the consensus-aware winner
	// pick addSupplyChainImpactIndexEntry uses for reducercontract.ContainerImageIdentityFactKind
	// needs every row's tier+repository up front to count corroboration, not
	// just the two rows being compared at this instant. See
	// preferSupplyChainImageIdentityConsensus's doc for why.
	imageConsensus := advisory.BuildSupplyChainImageIdentityConsensus(envelopes)
	var quarantined []factdecode.QuarantinedFact
	for _, envelope := range envelopes {
		q, isQuarantine, fatal := addSupplyChainImpactIndexEntry(&index, envelope, imageConsensus)
		if fatal != nil {
			return SupplyChainImpactIndex{}, nil, fatal
		}
		if isQuarantine {
			quarantined = append(quarantined, q)
		}
	}
	goFindings, goQuarantined, err := reach.ClassifyGoVulnerabilityReachabilityWithQuarantine(envelopes)
	if err != nil {
		return SupplyChainImpactIndex{}, nil, err
	}
	quarantined = append(quarantined, goQuarantined...)
	index.GoReachability = make(map[string]reach.GoVulnerabilityFinding, len(goFindings)*2)
	for _, finding := range goFindings {
		if finding.OSVID == "" || finding.ModulePath == "" {
			continue
		}
		key := reach.GoSupplyChainReachabilityKey(finding.OSVID, finding.ModulePath, finding.RepositoryID)
		index.GoReachability[key] = finding
	}
	// A GO advisory can carry a distinct CVE alias. Index that alias only
	// when it identifies one advisory for this repository and module.
	ambiguousAliases := make(map[string]struct{})
	for _, finding := range goFindings {
		for _, alias := range finding.CveAliases {
			key := reach.GoSupplyChainReachabilityKey(alias, finding.ModulePath, finding.RepositoryID)
			if _, ambiguous := ambiguousAliases[key]; ambiguous {
				continue
			}
			if prior, exists := index.GoReachability[key]; exists && prior.OSVID != finding.OSVID {
				if prior.OSVID != alias {
					delete(index.GoReachability, key)
				}
				ambiguousAliases[key] = struct{}{}
				continue
			}
			index.GoReachability[key] = finding
		}
	}
	index.pythonReachability = reach.ExtractPythonReachabilityEvidence(envelopes)
	index.manifestDeps = correlation.ExtractPackageManifestDependencies(envelopes)
	addManifestDependencySupplyChainConsumptionFromDeps(&index, index.manifestDeps)
	index.mavenCPE = buildMavenCPEIndex(index.manifestDeps)
	if len(ssm.FilterEnvelopes(envelopes)) > 0 {
		index.ssmAssessed = true
		ssmIdx, ssmErr := ssm.BuildIndex(envelopes, ssm.DefaultBounds(), asOf)
		if ssmErr != nil {
			return SupplyChainImpactIndex{}, nil, ssmErr
		}
		index.ssmIndex = ssmIdx
		index.freshSSMInstances = make(map[string]bool, len(ssmIdx.Hosts))
		for _, host := range ssmIdx.Hosts {
			if host.IsFreshCompleteCapture() && host.Host.InstanceID != "" {
				index.freshSSMInstances[host.Host.InstanceID] = true
			}
		}
		index.ssmApps = ssm.FreshApplications(index.ssmIndex)
		index.ssmCPE = buildSSMCPEIndex(index.ssmApps)
	}
	index.cpeIndex = buildCPEConsumptionRowIndex(index.Consumption, index.hostApps)
	GroupOSAdvisoriesByUpstream(&index)
	// Alias grouping runs after the upstream pass over native observations
	// only, so UpstreamCopy facts never contribute alias edges (#10407).
	GroupOSAdvisoriesByAlias(&index, advisory.AliasGroupConfigOrDefault(configs))
	sort.SliceStable(index.Cves, func(i, j int) bool {
		return index.Cves[i].CVEID < index.Cves[j].CVEID
	})
	return index, quarantined, nil
}

// addSupplyChainImpactIndexEntry decodes/projects one envelope and indexes it
// in place, dispatching on FactKind. It returns a factdecode.QuarantinedFact and
// isQuarantine=true for a per-fact input_invalid decode failure (the caller
// records it and continues with the next envelope); any other decode error is
// returned as fatal so the caller fails the whole intent. An envelope kind
// this index does not track is a silent no-op, matching the pre-typing
// switch's default behavior.
func addSupplyChainImpactIndexEntry(
	index *SupplyChainImpactIndex,
	envelope facts.Envelope,
	imageConsensus map[advisory.SupplyChainImageIdentityConsensusKey]int,
) (factdecode.QuarantinedFact, bool, error) {
	switch envelope.FactKind {
	case chain.VulnerabilityCVEFactKind:
		cve, err := advisory.SupplyChainCVEFromEnvelope(envelope)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(envelope, err)
			if isQuarantine {
				recordUnreadableSupplyChainCVE(index, envelope)
			}
			return q, isQuarantine, fatal
		}
		if cve.CVEID != "" {
			index.Cves = append(index.Cves, cve)
		}
	case chain.VulnerabilityAffectedPackageFactKind:
		pkg, err := advisory.SupplyChainAffectedPackageFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		if pkg.CVEID != "" {
			index.AffectedPackages[pkg.CVEID] = append(index.AffectedPackages[pkg.CVEID], pkg)
		}
	case chain.VulnerabilityAffectedProductFactKind:
		product, err := advisory.SupplyChainAffectedProductFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		if product.CVEID != "" && product.Criteria != "" && product.Vulnerable {
			// A match inside a negated NVD configuration or node inverts the
			// claim, so it must never become an affected result. Facts carry no
			// node id, which rules out evaluating the inverted expression; the
			// conservative downgrade is to leave the match out of the index
			// (#9696). The count keeps the exclusion visible to operators.
			if product.Negated() {
				index.negatedProductsExcluded++
			} else {
				index.AffectedProducts[product.CVEID] = append(index.AffectedProducts[product.CVEID], product)
			}
		}
	case correlation.PackageConsumptionFactKind:
		consumption, err := SupplyChainConsumptionFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		if consumption.PackageID != "" {
			index.Consumption[consumption.PackageID] = append(index.Consumption[consumption.PackageID], consumption)
		}
	case chain.VulnerabilityOSPackageFactKind:
		pkg, err := advisory.SupplyChainOSPackageFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		if pkg.PackageID != "" && pkg.VendorAdvisorySource != "" && pkg.RepositoryClass == "vendor" {
			index.OsPackages[pkg.PackageID] = append(index.OsPackages[pkg.PackageID], pkg)
			// A row whose binary name differs from its source (libssl3 from
			// openssl, #9859) is also reachable under the source key, so an
			// advisory naming the source package finds it. A row whose name
			// equals its source keys identically and is indexed once: the
			// match path still dedupes by FactID.
			if sourceKey := version.InstalledOSPackageSourceKey(pkg.PURL, pkg.SourcePackage); sourceKey != "" && sourceKey != pkg.PackageID {
				index.OsPackages[sourceKey] = append(index.OsPackages[sourceKey], pkg)
			}
		}
	case facts.ScannerWorkerAnalysisFactKind:
		analysis, err := advisory.SupplyChainScannerAnalysisFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		recordSupplyChainScannerAnalysis(index, analysis)
	case cloud.SSMHostApplicationFactKind:
		app, err := supplyChainHostAppFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		if app.InstanceID != "" {
			index.hostApps = append(index.hostApps, app)
		}
	case cloud.SSMHostPlatformFactKind:
		host, err := supplyChainHostInstanceFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		if host.InstanceID != "" {
			index.hosts[host.InstanceID] = append(index.hosts[host.InstanceID], host)
		}
	case chain.SBOMComponentFactKind:
		component, err := SupplyChainSBOMComponentFromEnvelope(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		if component.PURL != "" || component.PackageID != "" || component.CPE != "" {
			index.components = append(index.components, component)
		}
	case reducercontract.SBOMAttestationAttachmentFactKind:
		attachment := supplyChainAttachmentFromEnvelope(envelope)
		recordSupplyChainAttachment(index, attachment)
	case reducercontract.ContainerImageIdentityFactKind:
		image := advisory.SupplyChainImageIdentityFromEnvelope(envelope)
		if image.Digest != "" {
			if existing, ok := index.Images[image.Digest]; ok {
				image = advisory.PreferSupplyChainImageIdentityConsensus(existing, image, imageConsensus)
			}
			index.Images[image.Digest] = image
		}
	case cicdrun.CICDRunCorrelationFactKind:
		deployment := scfinding.SupplyChainDeploymentContextFromEnvelope(envelope)
		if deployment.FactID != "" {
			index.deployments = append(index.deployments, deployment)
		}
	case reducercontract.PlatformMaterializationFactKind:
		lane := scfinding.SupplyChainDeploymentLaneContextFromEnvelope(envelope)
		if lane.RepositoryID != "" && len(lane.DeploymentIDs) > 0 {
			index.deploymentLanes = append(index.deploymentLanes, lane)
		}
	case reducercontract.WorkloadIdentityFactKind:
		index.workloads = append(index.workloads, supplyChainWorkloadContextsFromEnvelope(envelope)...)
	case kubernetescorrelation.KubernetesCorrelationFactKind:
		if runtime, ok := kubernetesRuntimeContextFromEnvelope(envelope); ok {
			index.kubernetesRuntime = append(index.kubernetesRuntime, runtime)
		}
	case reducercontract.ServiceCatalogCorrelationFactKind:
		service := supplyChainServiceContextFromEnvelope(envelope)
		if service.RepositoryID != "" {
			index.services = append(index.services, service)
		}
	case chain.VulnerabilityEPSSScoreFactKind:
		return indexVulnerabilityEPSSScore(index, envelope)
	case chain.VulnerabilityKnownExploitedFactKind:
		kev, err := schemadecode.DecodeVulnerabilityKnownExploited(envelope)
		if err != nil {
			return factdecode.PartitionDecodeFailures(envelope, err)
		}
		signals := index.RiskSignals[kev.CVEID]
		signals.KEVFactID = envelope.FactID
		signals.KnownExploited = true
		index.RiskSignals[kev.CVEID] = signals
	case facts.RuntimeDeclarationVersionFactKind:
		if !envelope.IsTombstone {
			index.runtimeDecls = append(index.runtimeDecls, envelope)
		}
	}
	return factdecode.QuarantinedFact{}, false, nil
}

// preferSupplyChainImageIdentity, supplyChainImageIdentityAnchorTier, and
// bestSupplyChainImageIdentitiesByDigest live in
// anchor_tier.go (split out to keep this file under the
// repo's 500-line cap).

// PreferEPSSObservation chooses one complete score observation independently
// of input order. Dated rows outrank undated legacy rows; ties use observed
// time, stable fact identity, then payload values for duplicate identities.
func PreferEPSSObservation(candidate, current supplychainmodel.RiskSignals) bool {
	if !current.EPSSSelected {
		return true
	}
	if candidate.EPSSScoreDate != current.EPSSScoreDate {
		return candidate.EPSSScoreDate > current.EPSSScoreDate
	}
	if !candidate.EPSSObservedAt.Equal(current.EPSSObservedAt) {
		return candidate.EPSSObservedAt.After(current.EPSSObservedAt)
	}
	if candidate.EPSSFactID != current.EPSSFactID {
		return candidate.EPSSFactID > current.EPSSFactID
	}
	if candidate.EPSSProbability != current.EPSSProbability {
		return candidate.EPSSProbability > current.EPSSProbability
	}
	if candidate.EPSSPercentile != current.EPSSPercentile {
		return candidate.EPSSPercentile > current.EPSSPercentile
	}
	return candidate.EPSSModelVersion > current.EPSSModelVersion
}

// recordSupplyChainScannerAnalysis indexes a scan only when its digest is unambiguous.
func recordSupplyChainScannerAnalysis(index *SupplyChainImpactIndex, analysis supplychainmodel.ScannerAnalysis) {
	// Only index an analysis that actually carries a real image digest — a
	// blank digest (a legitimate not_scanned/unsupported analysis outcome)
	// must never anchor an os_package's SubjectDigest, so it is simply not
	// indexed rather than indexed as an empty-digest row a lookup could match.
	//
	// Conflicting analyzer digests for one scan scope and generation cannot
	// establish an image subject. Equivalent observations choose stable
	// evidence by fact ID, independent of load order.
	if analysis.ImageDigest != "" {
		key := supplychainmodel.ScopeGenerationKey(analysis.ScopeID, analysis.GenerationID)
		if !index.scannerAnalysisConflicts[key] {
			existing, exists := index.scannerAnalyses[key]
			switch {
			case !exists:
				index.scannerAnalyses[key] = analysis
			case existing.ImageDigest != analysis.ImageDigest:
				delete(index.scannerAnalyses, key)
				if index.scannerAnalysisConflicts == nil {
					index.scannerAnalysisConflicts = map[string]bool{}
				}
				index.scannerAnalysisConflicts[key] = true
			case analysis.FactID < existing.FactID:
				index.scannerAnalyses[key] = analysis
			}
		}
	}
}

// recordSupplyChainAttachment indexes a document only when its subject binding is unambiguous.
func recordSupplyChainAttachment(index *SupplyChainImpactIndex, attachment supplychainmodel.Attachment) {
	if attachment.DocumentID != "" && !index.attachmentConflicts[attachment.DocumentID] {
		existing, exists := index.attachments[attachment.DocumentID]
		switch {
		case !exists:
			index.attachments[attachment.DocumentID] = attachment
		case existing.SubjectDigest != attachment.SubjectDigest ||
			existing.SubjectKind != attachment.SubjectKind ||
			existing.SubjectID != attachment.SubjectID ||
			existing.Status != attachment.Status:
			delete(index.attachments, attachment.DocumentID)
			if index.attachmentConflicts == nil {
				index.attachmentConflicts = map[string]bool{}
			}
			index.attachmentConflicts[attachment.DocumentID] = true
		case attachment.FactID < existing.FactID:
			index.attachments[attachment.DocumentID] = attachment
		}
	}
}

func indexVulnerabilityEPSSScore(
	index *SupplyChainImpactIndex,
	envelope facts.Envelope,
) (factdecode.QuarantinedFact, bool, error) {
	score, err := schemadecode.DecodeVulnerabilityEPSSScore(envelope)
	if err != nil {
		return factdecode.PartitionDecodeFailures(envelope, err)
	}
	scoreDate := payloadcore.DerefString(score.ScoreDate)
	if scoreDate != "" {
		parsed, parseErr := time.Parse(time.DateOnly, scoreDate)
		if parseErr != nil || parsed.Format(time.DateOnly) != scoreDate {
			return factdecode.PartitionDecodeFailures(envelope, factdecode.NewFactDecodeError(envelope.FactKind, fmt.Errorf("invalid score_date: expected YYYY-MM-DD")))
		}
	}
	signals := index.RiskSignals[score.CVEID]
	candidate := supplychainmodel.RiskSignals{
		EPSSFactID:       envelope.FactID,
		EPSSProbability:  payloadcore.DerefString(score.Probability),
		EPSSPercentile:   payloadcore.DerefString(score.Percentile),
		EPSSScoreDate:    scoreDate,
		EPSSModelVersion: payloadcore.DerefString(score.ModelVersion),
		EPSSObservedAt:   envelope.ObservedAt,
		EPSSSelected:     true,
	}
	if PreferEPSSObservation(candidate, signals) {
		candidate.KEVFactID = signals.KEVFactID
		candidate.KnownExploited = signals.KnownExploited
		index.RiskSignals[score.CVEID] = candidate
	}
	return factdecode.QuarantinedFact{}, false, nil
}
