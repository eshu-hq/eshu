// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

var sha256DigestPattern = regexp.MustCompile(`sha256:[0-9a-fA-F]{64}`)

func buildVulnerabilitySummary(cveID string, rows []advisory.EvidenceRow) *VulnerabilitySummary {
	if len(rows) == 0 {
		return nil
	}
	sum := &VulnerabilitySummary{CVEID: cveID}
	canonSet, ghsaSet, osvSet, srcSet, fixSet := map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}
	latestEPSSDate := ""
	for _, r := range rows {
		if r.CanonicalID != "" {
			canonSet[r.CanonicalID] = struct{}{}
		}
		for _, id := range r.GHSAIDs {
			ghsaSet[id] = struct{}{}
		}
		for _, id := range r.OSVIDs {
			osvSet[id] = struct{}{}
		}
		for _, src := range r.Sources {
			if src.Source != "" {
				srcSet[src.Source] = struct{}{}
			}
			if src.CVSSScore > sum.CVSSScore {
				sum.CVSSScore = src.CVSSScore
				sum.SeverityLabel = src.SeverityLabel
				sum.CVSSVector = src.CVSSVector
			} else if sum.SeverityLabel == "" && src.SeverityLabel != "" {
				sum.SeverityLabel = src.SeverityLabel
			}
		}
		for _, pkg := range r.AffectedPackages {
			for _, fv := range pkg.FixedVersions {
				if strings.TrimSpace(fv) != "" {
					fixSet[fv] = struct{}{}
				}
			}
		}
		for _, epss := range r.EPSS {
			if sum.EPSSProbability == "" || epss.ScoreDate >= latestEPSSDate {
				latestEPSSDate = epss.ScoreDate
				sum.EPSSProbability = epss.Probability
				sum.EPSSPercentile = epss.Percentile
			}
		}
		if len(r.KEV) > 0 {
			sum.KnownExploited = true
			sum.KEVDateAdded = r.KEV[0].DateAdded
			sum.KEVDueDate = r.KEV[0].DueDate
		}
	}
	sum.CanonicalIDs = sortedKeys(canonSet)
	sum.GHSAIDs = sortedKeys(ghsaSet)
	sum.OSVIDs = sortedKeys(osvSet)
	sum.Sources = sortedKeys(srcSet)
	sum.FixedVersions = sortedKeys(fixSet)
	return sum
}

func buildCodeImpactItems(rows []impact.FindingRow) []CVECodeImpactItem {
	items := make([]CVECodeImpactItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, CVECodeImpactItem{
			FindingID:           r.FindingID,
			RepositoryID:        r.RepositoryID,
			PackageID:           r.PackageID,
			PackageName:         r.PackageName,
			Ecosystem:           r.Ecosystem,
			ObservedVersion:     r.ObservedVersion,
			FixedVersion:        r.FixedVersion,
			ImpactStatus:        r.Status,
			PriorityBucket:      r.PriorityBucket,
			PriorityScore:       r.PriorityScore,
			KnownExploited:      r.KnownExploited,
			RuntimeReachability: r.RuntimeReachability,
			SubjectDigest:       r.SubjectDigest,
			ImageRef:            r.ImageRef,
			WorkloadIDs:         slices.Clone(r.WorkloadIDs),
			Environments:        slices.Clone(r.Environments),
		})
	}
	return items
}

func buildSecurityAlertItems(rows []supplychain.SecurityAlertReconciliationRow) []CVESecurityAlertItem {
	items := make([]CVESecurityAlertItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, CVESecurityAlertItem{
			ReconciliationID:     r.ReconciliationID,
			Provider:             r.ProviderAlert.Provider,
			ProviderAlertID:      r.ProviderAlert.ProviderAlertID,
			ProviderState:        r.ProviderAlert.ProviderState,
			RepositoryID:         r.ProviderAlert.RepositoryID,
			PackageName:          r.ProviderAlert.PackageName,
			ManifestPath:         r.ProviderAlert.ManifestPath,
			Severity:             r.ProviderAlert.Severity,
			ReconciliationStatus: r.ReconciliationStatus,
			SourceURL:            r.ProviderAlert.SourceURL,
		})
	}
	return items
}

func toContainerImageItem(r supplychain.ContainerImageIdentityRow) CVEContainerImageItem {
	return CVEContainerImageItem{
		IdentityID:               r.IdentityID,
		Digest:                   r.Digest,
		ImageRef:                 r.ImageRef,
		RepositoryID:             r.RepositoryID,
		SourceRepositoryIDs:      slices.Clone(r.SourceRepositoryIDs),
		SourceRevision:           r.SourceRevision,
		SourceRevisionProvenance: r.SourceRevisionProvenance,
		WorkloadIDs:              slices.Clone(r.WorkloadIDs),
		Outcome:                  r.Outcome,
	}
}

func toSBOMAttachmentItem(a supplychain.SBOMAttestationAttachmentRow) CVESBOMAttachmentItem {
	return CVESBOMAttachmentItem{
		AttachmentID:       a.AttachmentID,
		SubjectDigest:      a.SubjectDigest,
		DocumentID:         a.DocumentID,
		AttachmentStatus:   a.AttachmentStatus,
		VerificationStatus: a.VerificationStatus,
		ArtifactKind:       a.ArtifactKind,
		Format:             a.Format,
		ComponentCount:     a.ComponentCount,
	}
}

func collectPhase2Anchors(
	code []CVECodeImpactItem,
	alerts []CVESecurityAlertItem,
	cloud []CloudSecurityFindingItem,
) (repoIDs, codeDigests, cloudDigests, resourceUIDs []string) {
	repoSet, codeDigestSet, cloudDigestSet, uidSet := map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}
	for _, c := range code {
		if c.RepositoryID != "" {
			repoSet[c.RepositoryID] = struct{}{}
		}
		if c.SubjectDigest != "" {
			codeDigestSet[c.SubjectDigest] = struct{}{}
		}
	}
	for _, a := range alerts {
		if a.RepositoryID != "" {
			repoSet[a.RepositoryID] = struct{}{}
		}
	}
	for _, cf := range cloud {
		for _, r := range cf.AffectedResources {
			if r.ResourceUID != "" {
				uidSet[r.ResourceUID] = struct{}{}
			}
			for _, candidate := range []string{r.ResourceARN, r.ResourceID} {
				if match := sha256DigestPattern.FindString(candidate); match != "" {
					cloudDigestSet[strings.ToLower(match)] = struct{}{}
				}
			}
		}
	}
	return sortedKeys(repoSet), sortedKeys(codeDigestSet), sortedKeys(cloudDigestSet), sortedKeys(uidSet)
}

func applyRepoNames(code []CVECodeImpactItem, alerts []CVESecurityAlertItem, names map[string]string) {
	if len(names) == 0 {
		return
	}
	for i := range code {
		if name, ok := names[code[i].RepositoryID]; ok {
			code[i].RepositoryName = name
		}
	}
	for i := range alerts {
		if name, ok := names[alerts[i].RepositoryID]; ok {
			alerts[i].RepositoryName = name
		}
	}
}

func finalizeMissingBridges(resp CVECorrelationResponse, codeDigests, cloudDigests []string) []MissingBridge {
	bridges := resp.MissingBridges
	if len(resp.CodeImpact) == 0 {
		bridges = append(bridges, MissingBridge{
			Stage:  "code_impact",
			Code:   "no_code_findings",
			Detail: "no supply-chain code impact findings matched this CVE",
		})
	}
	if len(resp.CloudRuntime) == 0 {
		bridges = append(bridges, MissingBridge{
			Stage:  "cloud_runtime",
			Code:   "no_cloud_findings",
			Detail: "no active CloudSecurityFinding nodes matched this CVE in Neo4j",
		})
	}
	if len(resp.CodeImpact) > 0 && len(resp.ContainersAndSBOMs.ContainerImages) == 0 {
		bridges = append(bridges, MissingBridge{
			Stage:  "containers_and_sboms",
			Code:   "no_oci_source_label",
			Detail: "no verified container image identity links affected code repositories or digests to an OCI/ECR image",
		})
	}
	if (len(resp.CodeImpact) > 0 || len(resp.ContainersAndSBOMs.ContainerImages) > 0) && len(resp.ContainersAndSBOMs.SBOMAttachments) == 0 {
		bridges = append(bridges, MissingBridge{
			Stage:  "containers_and_sboms",
			Code:   "no_sbom_attachment",
			Detail: "no verified SBOM or attestation attachment found for affected repositories or image digests",
		})
	}
	hasWorkload := false
	for _, c := range resp.CodeImpact {
		if len(c.WorkloadIDs) > 0 {
			hasWorkload = true
			break
		}
	}
	if len(resp.CodeImpact) > 0 && !hasWorkload {
		bridges = append(bridges, MissingBridge{
			Stage:  "runtime_workload",
			Code:   "no_k8s_workload_link",
			Detail: "no verified Kubernetes or runtime workload link attached to affected code findings",
		})
	}
	if len(resp.CodeImpact) > 0 && len(resp.CloudRuntime) > 0 && !hasDirectCodeCloudBridge(codeDigests, cloudDigests, resp.ContainersAndSBOMs.ContainerImages) {
		bridges = append(bridges, MissingBridge{
			Stage:  "cross_domain",
			Code:   "no_direct_code_to_cloud_artifact_bridge",
			Detail: "code and cloud findings match the same CVE independently, without a verified shared image digest or artifact bridge",
		})
	}
	return bridges
}

func hasDirectCodeCloudBridge(codeDigests, cloudDigests []string, images []CVEContainerImageItem) bool {
	if len(codeDigests) == 0 || len(cloudDigests) == 0 {
		return false
	}
	cloudSet := make(map[string]struct{}, len(cloudDigests))
	for _, d := range cloudDigests {
		cloudSet[d] = struct{}{}
	}
	for _, d := range codeDigests {
		if _, ok := cloudSet[d]; ok {
			return true
		}
	}
	for _, img := range images {
		if _, ok := cloudSet[strings.ToLower(img.Digest)]; ok && len(img.SourceRepositoryIDs) > 0 {
			return true
		}
	}
	return false
}

func buildCVECorrelationSummary(resp CVECorrelationResponse) CVECorrelationSummary {
	repoSet := map[string]struct{}{}
	for _, c := range resp.CodeImpact {
		if c.RepositoryID != "" {
			repoSet[c.RepositoryID] = struct{}{}
		}
	}
	acctSet := map[string]struct{}{}
	for _, cf := range resp.CloudRuntime {
		if cf.AccountID != "" {
			acctSet[cf.AccountID] = struct{}{}
		}
	}
	hostSet := map[string]struct{}{}
	for _, h := range resp.BlastRadius {
		if h.HostUID != "" {
			hostSet[h.HostUID] = struct{}{}
		}
	}
	return CVECorrelationSummary{
		CodeReposCount:         len(repoSet),
		AlertsCount:            len(resp.SecurityAlerts),
		ContainerImagesCount:   len(resp.ContainersAndSBOMs.ContainerImages),
		SBOMAttachmentsCount:   len(resp.ContainersAndSBOMs.SBOMAttachments),
		CloudFindingsCount:     len(resp.CloudRuntime),
		CloudAccounts:          sortedKeys(acctSet),
		ToxicHostsCount:        len(hostSet),
		CorrelatesCodeAndCloud: len(resp.CodeImpact) > 0 && len(resp.CloudRuntime) > 0,
	}
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func mergeUniqueBounded(a, b []string, limit int) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, min(len(a)+len(b), limit))
	for _, list := range [][]string{a, b} {
		for _, v := range list {
			if v == "" {
				continue
			}
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}
