// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"strings"

	sbomv1 "github.com/eshu-hq/eshu-sdk/factschema/sbom/v1"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func classifySBOMAttachmentDocument(
	doc sbomAttachmentDocument,
	index sbomAttachmentIndex,
) SBOMAttestationAttachmentDecision {
	verification := doc.verificationStatus
	policy := doc.verificationPolicy
	evidence := []string{doc.factID}
	if verifyFact, ok := index.verifications[doc.documentID]; ok {
		verification = NormalizedVerificationStatus(payloadcore.FirstNonBlank(
			verifyFact.verificationResult,
			verifyFact.verificationStatus,
		))
		policy = payloadcore.FirstNonBlank(verifyFact.verificationPolicy, policy)
		evidence = append(evidence, verifyFact.factID)
	}
	hasImageReferrer := false
	for _, referrer := range index.referrers[doc.documentDigest] {
		evidence = append(evidence, referrer.factID)
		if (doc.subjectDigest != "" || doc.hasHostSubject() || doc.digestHostSubject) && referrer.subjectDigest != "" && doc.subjectDigest != referrer.subjectDigest {
			return sbomAttachmentDecision(doc, SBOMAttachmentSubjectMismatch, verification, policy, false, "document subject does not match OCI referrer subject", evidence, index)
		}
		if doc.subjectDigest != "" && doc.subjectDigest == referrer.subjectDigest {
			hasImageReferrer = true
		}
	}
	if isUnparseableStatus(doc.parseStatus) {
		return sbomAttachmentDecision(doc, SBOMAttachmentUnparseable, verification, policy, false, "source document could not be parsed into stable facts", evidence, index)
	}
	if doc.ambiguousSubject {
		reason := "document reports multiple distinct subject digests"
		if doc.conflictingSubject {
			reason = "document reports conflicting or multiple distinct subjects"
		}
		return sbomAttachmentDecision(doc, SBOMAttachmentAmbiguousSubject, verification, policy, false, reason, evidence, index)
	}
	if doc.digestHostSubject {
		return classifySBOMHostAttachmentDocument(doc, index, verification, policy, evidence)
	}
	if doc.subjectDigest == "" && !doc.hasHostSubject() {
		reason := payloadcore.FirstNonBlank(doc.invalidSubjectReason, "document parsed but has no artifact subject digest")
		return sbomAttachmentDecision(doc, SBOMAttachmentUnknownSubject, verification, policy, false, reason, evidence, index)
	}
	if doc.hasHostSubject() {
		switch verification {
		case "passed", "verified":
			return sbomAttachmentDecision(doc, SBOMAttachmentAttachedVerified, "passed", policy, false, hostSubjectAttachmentReason(SBOMAttachmentAttachedVerified), evidence, index)
		case "failed", "unverified":
			return sbomAttachmentDecision(doc, SBOMAttachmentAttachedUnverified, verification, policy, false, hostSubjectAttachmentReason(SBOMAttachmentAttachedUnverified), evidence, index)
		default:
			return sbomAttachmentDecision(doc, SBOMAttachmentAttachedParseOnly, defaultStatus(verification, "not_configured"), policy, false, hostSubjectAttachmentReason(SBOMAttachmentAttachedParseOnly), evidence, index)
		}
	}
	switch verification {
	case "passed", "verified":
		return sbomAttachmentDecision(doc, SBOMAttachmentAttachedVerified, "passed", policy, hasImageReferrer, sbomAttachmentReason("subject digest matched and verification passed", hasImageReferrer), evidence, index)
	case "failed", "unverified":
		return sbomAttachmentDecision(doc, SBOMAttachmentAttachedUnverified, verification, policy, hasImageReferrer, sbomAttachmentReason("subject digest matched but verification did not pass", hasImageReferrer), evidence, index)
	default:
		return sbomAttachmentDecision(doc, SBOMAttachmentAttachedParseOnly, defaultStatus(verification, "not_configured"), policy, hasImageReferrer, sbomAttachmentReason("subject digest matched with parse-only evidence", hasImageReferrer), evidence, index)
	}
}

// classifySBOMHostAttachmentDocument attaches an AMI/EC2 host subject
// document against SSM host platform anchors. A host-kind subject with no
// platform anchor fails closed as unknown_subject: unlike a content digest,
// a host ID names nothing verifiable without the inventory observation. An
// unrecognized subject kind fails closed the same way instead of attaching
// as a container image.
func classifySBOMHostAttachmentDocument(
	doc sbomAttachmentDocument,
	index sbomAttachmentIndex,
	verification string,
	policy string,
	evidence []string,
) SBOMAttestationAttachmentDecision {
	if !isHostSBOMSubjectKind(doc.subjectKind) {
		return sbomAttachmentDecision(doc, SBOMAttachmentUnknownSubject, verification, policy, false, "document reports an unrecognized subject_kind "+doc.subjectKind, evidence, index)
	}
	if doc.invalidSubjectReason != "" {
		return sbomAttachmentDecision(doc, SBOMAttachmentUnknownSubject, verification, policy, false, doc.invalidSubjectReason, evidence, index)
	}
	if doc.subjectDigest == "" {
		return sbomAttachmentDecision(doc, SBOMAttachmentUnknownSubject, verification, policy, false, "document names an AMI/EC2 host subject with no subject identity", evidence, index)
	}
	if len(index.hosts[doc.subjectDigest]) == 0 {
		return sbomAttachmentDecision(doc, SBOMAttachmentUnknownSubject, verification, policy, false, "document names an AMI/EC2 host subject with no SSM host platform anchor", evidence, index)
	}
	switch verification {
	case "passed", "verified":
		return sbomAttachmentDecision(doc, SBOMAttachmentAttachedVerified, "passed", policy, false, "subject host matched through SSM host platform anchor and verification passed", evidence, index)
	case "failed", "unverified":
		return sbomAttachmentDecision(doc, SBOMAttachmentAttachedUnverified, verification, policy, false, "subject host matched through SSM host platform anchor but verification did not pass", evidence, index)
	default:
		return sbomAttachmentDecision(doc, SBOMAttachmentAttachedParseOnly, defaultStatus(verification, "not_configured"), policy, false, "subject host matched through SSM host platform anchor with parse-only evidence", evidence, index)
	}
}

func sbomAttachmentDecision(
	doc sbomAttachmentDocument,
	status SBOMAttachmentStatus,
	verificationStatus string,
	verificationPolicy string,
	hasImageReferrer bool,
	reason string,
	evidence []string,
	index sbomAttachmentIndex,
) SBOMAttestationAttachmentDecision {
	components, componentCount := componentEvidenceRows(index.components[doc.documentID])
	dependencyRows, dependencyCount := dependencyRelationshipEvidenceRows(index.dependencies[doc.documentID])
	externalReferenceRows, externalReferenceCount := externalReferenceEvidenceRows(index.externalReferences[doc.documentID])
	warnings := warningSummaryRollup(index.warnings[doc.documentID])
	anchors := sbomAttachmentAnchorsForDocument(doc, index)
	hostAnchored := (doc.digestHostSubject || doc.hasHostSubject()) && len(anchors.hosts) > 0
	var scope string
	var missing []string
	if doc.hasHostSubject() && !hostAnchored && status != SBOMAttachmentUnparseable && status != SBOMAttachmentSubjectMismatch && status != SBOMAttachmentUnknownSubject && status != SBOMAttachmentAmbiguousSubject {
		scope, missing = hostSubjectAttachmentScope(status)
	} else {
		scope, missing = sbomAttachmentScope(doc, status, hasImageReferrer, anchors.hasUsableAnchor(), hostAnchored)
	}
	reason = sbomAttachmentAnchoredReason(status, reason, hasImageReferrer, anchors.hasUsableAnchor(), hostAnchored)
	slsaProvenance, hasSLSAProvenance := index.slsaProvenance[doc.documentID]
	if hasSLSAProvenance {
		evidence = append(evidence, slsaProvenance.factID)
	}
	slsaMaterialRows, slsaMaterialCount := slsaMaterialEvidenceRows(slsaProvenance.materials)
	slsaConfigSourceURI, slsaConfigSourceEntryPoint, slsaConfigSourceDigest := slsaConfigSourceFields(slsaProvenance.configSource)
	subjectDigest, subjectKind, subjectID := doc.subjectDigest, doc.subjectKind, doc.subjectID
	if status == SBOMAttachmentUnknownSubject || status == SBOMAttachmentAmbiguousSubject {
		subjectDigest, subjectKind, subjectID = "", "", ""
	}
	return SBOMAttestationAttachmentDecision{
		DocumentID:                           doc.documentID,
		DocumentDigest:                       doc.documentDigest,
		SubjectDigest:                        subjectDigest,
		SubjectKind:                          subjectKind,
		SubjectID:                            subjectID,
		HostInstanceIDs:                      anchors.hosts,
		AttachmentStatus:                     status,
		ParseStatus:                          doc.parseStatus,
		VerificationStatus:                   defaultStatus(verificationStatus, "not_configured"),
		VerificationPolicy:                   verificationPolicy,
		ArtifactKind:                         doc.artifactKind,
		Format:                               doc.format,
		SpecVersion:                          doc.specVersion,
		Reason:                               reason,
		AttachmentScope:                      scope,
		CanonicalWrites:                      sbomAttachmentCanonicalWriteCount(status, hasImageReferrer, hostAnchored),
		ComponentCount:                       componentCount,
		ComponentEvidence:                    components,
		DependencyRelationshipCount:          dependencyCount,
		DependencyRelationshipEvidence:       dependencyRows,
		ExternalReferenceCount:               externalReferenceCount,
		ExternalReferenceEvidence:            externalReferenceRows,
		SLSAProvenancePredicateType:          slsaProvenance.predicateType,
		SLSAProvenanceBuilderID:              slsaProvenance.builderID,
		SLSAProvenanceMaterials:              slsaMaterialRows,
		SLSAProvenanceMaterialCount:          slsaMaterialCount,
		SLSAProvenanceMaterialsTruncated:     slsaMaterialCount > len(slsaMaterialRows),
		SLSAProvenanceConfigSourceURI:        slsaConfigSourceURI,
		SLSAProvenanceConfigSourceEntryPoint: slsaConfigSourceEntryPoint,
		SLSAProvenanceConfigSourceDigest:     slsaConfigSourceDigest,
		RepositoryIDs:                        anchors.repositories,
		WorkloadIDs:                          anchors.workloads,
		ServiceIDs:                           anchors.services,
		WarningSummaries:                     warnings.summaries,
		WarningSummaryCount:                  warnings.count,
		EvidenceFactIDs:                      payloadcore.UniqueSortedStrings(append(evidence, anchors.evidenceFactIDs...)),
		MissingEvidence:                      payloadcore.UniqueSortedStrings(append(missing, anchors.missingEvidence...)),
		SourceLayerKinds:                     sbomAttachmentSourceLayerKinds(hasImageReferrer, anchors.hasUsableAnchor()),
	}
}

// slsaConfigSourceFields flattens a decoded SLSA provenance config source
// (#5456) into the three scalar fields the decision struct carries, treating
// a nil configSource identically to a well-formed-but-empty one.
func slsaConfigSourceFields(configSource *sbomv1.SLSAConfigSource) (uri string, entryPoint string, digest map[string]string) {
	if configSource == nil {
		return "", "", nil
	}
	return derefString(configSource.URI), derefString(configSource.EntryPoint), configSource.Digest
}

func sbomAttachmentReason(base string, hasImageReferrer bool) string {
	if hasImageReferrer {
		return base
	}
	return "subject digest reported without OCI referrer or repository attachment evidence"
}

func sbomAttachmentAnchoredReason(
	status SBOMAttachmentStatus,
	reason string,
	hasImageReferrer bool,
	hasUsableAnchor bool,
	hostAnchored bool,
) string {
	if hostAnchored {
		switch status {
		case SBOMAttachmentAttachedVerified:
			return "subject host matched through SSM host platform anchor and verification passed"
		case SBOMAttachmentAttachedUnverified:
			return "subject host matched through SSM host platform anchor but verification did not pass"
		case SBOMAttachmentAttachedParseOnly:
			return "subject host matched through SSM host platform anchor with parse-only evidence"
		default:
			return reason
		}
	}
	if hasImageReferrer || !hasUsableAnchor {
		return reason
	}
	switch status {
	case SBOMAttachmentAttachedVerified:
		return "subject digest matched through reducer image identity anchor and verification passed"
	case SBOMAttachmentAttachedUnverified:
		return "subject digest matched through reducer image identity anchor but verification did not pass"
	case SBOMAttachmentAttachedParseOnly:
		return "subject digest matched through reducer image identity anchor with parse-only evidence"
	default:
		return reason
	}
}

func sbomAttachmentCanonicalWriteCount(status SBOMAttachmentStatus, hasImageReferrer, hostAnchored bool) int {
	if !hasImageReferrer && !hostAnchored {
		return 0
	}
	switch status {
	case SBOMAttachmentAttachedVerified, SBOMAttachmentAttachedUnverified, SBOMAttachmentAttachedParseOnly:
		return 1
	default:
		return 0
	}
}

func sbomAttachmentScope(
	doc sbomAttachmentDocument,
	status SBOMAttachmentStatus,
	hasImageReferrer bool,
	hasUsableAnchor bool,
	hostAnchored bool,
) (string, []string) {
	if hasImageReferrer {
		return "image_subject", nil
	}
	if hostAnchored {
		return "host_subject", nil
	}
	if hasUsableAnchor {
		return "subject_only_unanchored", nil
	}
	switch status {
	case SBOMAttachmentAttachedParseOnly:
		return "parse_only_unanchored", []string{"image_referrer_evidence", "repository_attachment_evidence"}
	case SBOMAttachmentAttachedVerified, SBOMAttachmentAttachedUnverified:
		return "subject_only_unanchored", []string{"image_referrer_evidence", "repository_attachment_evidence"}
	case SBOMAttachmentSubjectMismatch:
		return "unanchored", []string{"matching_image_referrer_evidence"}
	case SBOMAttachmentAmbiguousSubject:
		return "unanchored", []string{"single_subject_digest"}
	case SBOMAttachmentUnknownSubject:
		if doc.unrecognizedSubjectKind {
			return "unanchored", []string{"subject_kind_evidence"}
		}
		if doc.digestHostSubject {
			return "unanchored", []string{"host_platform_evidence"}
		}
		return "unanchored", []string{"subject_digest"}
	case SBOMAttachmentUnparseable:
		return "unanchored", []string{"parseable_document"}
	default:
		return "unanchored", []string{"image_referrer_evidence", "repository_attachment_evidence"}
	}
}

func sbomAttachmentSourceLayerKinds(hasImageReferrer bool, hasUsableAnchor bool) []string {
	if hasImageReferrer || hasUsableAnchor {
		return []string{"observed_resource", "reported"}
	}
	return []string{"reported"}
}

func sbomAttachmentAnchorsForDocument(
	doc sbomAttachmentDocument,
	index sbomAttachmentIndex,
) sbomAttachmentAnchorContext {
	hostKey := doc.hostLookupKey()
	if doc.subjectDigest == "" && hostKey == "" {
		return sbomAttachmentAnchorContext{}
	}
	var out sbomAttachmentAnchorContext
	if doc.subjectDigest != "" && !doc.digestHostSubject {
		usable := 0
		images := index.images[doc.subjectDigest]
		for _, image := range images {
			out.evidenceFactIDs = append(out.evidenceFactIDs, image.factID)
			if !sbomAttachmentImageAnchorUsable(image) {
				continue
			}
			usable++
			out.repositories = append(out.repositories, image.repositories...)
			out.workloads = append(out.workloads, image.workloads...)
			out.services = append(out.services, image.services...)
		}
		out.repositories = payloadcore.UniqueSortedStrings(out.repositories)
		out.workloads = payloadcore.UniqueSortedStrings(out.workloads)
		out.services = payloadcore.UniqueSortedStrings(out.services)
		out.evidenceFactIDs = payloadcore.UniqueSortedStrings(out.evidenceFactIDs)
		if len(images) > 0 && usable == 0 {
			out.missingEvidence = []string{"repository_to_image_evidence_missing"}
		}
	}
	// Host anchors join on the raw subject identity, so they only apply to
	// documents that declare a host surface: an image digest never equals a
	// host instance ID, and consulting the host index for image subjects
	// would only risk cross-surface joins.
	if hostKey != "" {
		for _, host := range index.hosts[hostKey] {
			out.evidenceFactIDs = append(out.evidenceFactIDs, host.factID)
			out.hosts = append(out.hosts, host.instanceID)
		}
		out.hosts = payloadcore.UniqueSortedStrings(out.hosts)
		out.evidenceFactIDs = payloadcore.UniqueSortedStrings(out.evidenceFactIDs)
	}
	return out
}

func (c sbomAttachmentAnchorContext) hasUsableAnchor() bool {
	return len(c.repositories) > 0 || len(c.workloads) > 0 || len(c.services) > 0 || len(c.hosts) > 0
}

func sbomAttachmentImageAnchorUsable(image sbomAttachmentImageAnchor) bool {
	if image.digest == "" || image.writes <= 0 {
		return false
	}
	switch image.outcome {
	case string(reducercontract.ContainerImageIdentityExactDigest), string(reducercontract.ContainerImageIdentityTagResolved):
		return true
	default:
		return false
	}
}

type warningSummarySet struct {
	summaries []string
	count     int
}

// warningSummaryRollup aggregates the pre-decoded sbom.warning evidence
// (indexed by buildSBOMAttachmentIndex) for one document/statement into a
// deduplicated summary list and a total occurrence count.
func warningSummaryRollup(warnings []sbomAttachmentWarningEvidence) warningSummarySet {
	out := make([]string, 0, len(warnings))
	count := 0
	for _, warning := range warnings {
		out = append(out, warning.summary)
		count += warning.occurrenceCount
	}
	return warningSummarySet{
		summaries: payloadcore.UniqueSortedStrings(out),
		count:     count,
	}
}

// warningOccurrenceCount normalizes a decoded sbom.warning fact's optional
// OccurrenceCount pointer to at least 1: an absent value, or a non-positive
// observed value, defaults to one occurrence, matching the pre-typing
// behavior that tolerated a missing/malformed "occurrence_count" payload key.
func warningOccurrenceCount(occurrenceCount *int) int {
	if occurrenceCount == nil || *occurrenceCount <= 0 {
		return 1
	}
	return *occurrenceCount
}

func isUnparseableStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "unparseable", "parse_failed", "malformed", "invalid":
		return true
	default:
		return false
	}
}

func defaultStatus(value string, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}

// NormalizedVerificationStatus canonicalizes a raw verification status
// string reported by an sbom.document, attestation.statement, or
// attestation.signature_verification fact into one of "passed", "failed",
// or the lowercased/trimmed original value. Exported because the reducer
// root's container image identity SLSA join (container_image_identity_slsa.go)
// reuses the exact same vocabulary normalization for its own
// attestation.signature_verification join, rather than maintaining a second,
// independently-drifting copy. Moved here from
// sbom_attestation_attachment.go to keep that file under the package's
// 500-line cap.
func NormalizedVerificationStatus(raw string) string {
	status := strings.ToLower(strings.TrimSpace(raw))
	switch status {
	case "verified", "success", "succeeded", "pass":
		return "passed"
	case "failure", "rejected", "error":
		return "failed"
	default:
		return status
	}
}
