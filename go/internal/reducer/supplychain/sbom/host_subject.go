// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbom

import (
	"fmt"
	"strings"

	sbomv1 "github.com/eshu-hq/eshu-sdk/factschema/sbom/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

const (
	// SubjectKindContainerImage identifies an OCI container image digest subject.
	SubjectKindContainerImage = "container_image"
	// SubjectKindAMI identifies an AWS Machine Image (AMI) subject.
	SubjectKindAMI = "ami"
	// SubjectKindEC2Instance identifies an AWS EC2 instance subject.
	SubjectKindEC2Instance = "ec2_instance"
	// SubjectKindVMHost identifies a virtual machine host subject.
	SubjectKindVMHost = "vm_host"
	// SubjectKindHost identifies a generic host subject.
	SubjectKindHost = "host"
)

// IsHostSubjectKind reports whether kind is a supported non-container AMI or
// host subject classification (including the "ec2" synonym for
// [SubjectKindEC2Instance]).
func IsHostSubjectKind(kind string) bool {
	switch normalizeSubjectKind(kind) {
	case SubjectKindAMI, SubjectKindEC2Instance, SubjectKindVMHost, SubjectKindHost:
		return true
	default:
		return false
	}
}

type sbomSubjectResolution struct {
	subjectDigest           string
	subjectKind             string
	subjectID               string
	ambiguousSubject        bool
	conflictingSubject      bool
	digestHostSubject       bool
	unrecognizedSubjectKind bool
	invalidSubjectReason    string
}

type hostSubjectCandidate struct {
	kind string
	id   string
}

func normalizeSubjectKind(raw string) string {
	switch normalized := strings.ToLower(strings.TrimSpace(raw)); normalized {
	case "ec2":
		return SubjectKindEC2Instance
	default:
		return normalized
	}
}

func isContainerSubjectKind(kind string) bool {
	return kind == SubjectKindContainerImage || kind == "image"
}

func (d sbomAttachmentDocument) hasHostSubject() bool {
	return d.subjectDigest == "" && IsHostSubjectKind(d.subjectKind) && d.subjectID != ""
}

func (d sbomAttachmentDocument) hostLookupKey() string {
	if d.digestHostSubject {
		return d.subjectDigest
	}
	if d.hasHostSubject() {
		return canonicalHostSubjectID(d.subjectKind, d.subjectID)
	}
	return ""
}

func resolveSBOMDocumentSubject(envelope facts.Envelope, document sbomv1.Document) sbomSubjectResolution {
	digestSubject := strings.TrimSpace(derefString(document.SubjectDigest))
	var digests []string
	if len(document.SubjectDigests) == 0 {
		if digestSubject != "" {
			digests = []string{digestSubject}
		}
	} else {
		digests = payloadcore.UniqueSortedStrings(append([]string{digestSubject}, document.SubjectDigests...))
	}
	return resolveSubjectDigestsAndPayload(
		envelope,
		derefString(document.SubjectKind),
		derefString(document.SubjectID),
		digests,
		document.CorrelationAnchors,
	)
}

func resolveAttestationSubject(envelope facts.Envelope, statement sbomv1.Statement) sbomSubjectResolution {
	digestSubject := strings.TrimSpace(derefString(statement.SubjectDigest))
	var digests []string
	if len(statement.SubjectDigests) == 0 {
		if digestSubject != "" {
			digests = []string{digestSubject}
		}
	} else {
		digests = payloadcore.UniqueSortedStrings(append([]string{digestSubject}, statement.SubjectDigests...))
	}
	return resolveSubjectDigestsAndPayload(
		envelope,
		derefString(statement.SubjectKind),
		derefString(statement.SubjectID),
		digests,
		nil,
	)
}

func resolveSubjectDigestsAndPayload(
	envelope facts.Envelope,
	rawKind string,
	rawID string,
	digests []string,
	correlationAnchors []string,
) sbomSubjectResolution {
	kindMalformed := hasMalformedStringField(envelope.Payload, "subject_kind", rawKind)
	idMalformed := hasMalformedStringField(envelope.Payload, "subject_id", rawID)
	_, hasSubjectRefs := envelope.Payload["subject_references"]

	if len(digests) == 1 && rawKind == "" && !kindMalformed && rawID == "" && !idMalformed && !hasSubjectRefs {
		return sbomSubjectResolution{
			subjectDigest: digests[0],
			subjectKind:   SubjectKindContainerImage,
			subjectID:     digests[0],
		}
	}
	if len(digests) > 1 {
		return sbomSubjectResolution{ambiguousSubject: true}
	}

	kind := normalizeSubjectKind(rawKind)
	id := strings.TrimSpace(rawID)
	refHosts, refDigests := collectSubjectReferenceCandidates(envelope.Payload)

	if len(digests) == 1 {
		return resolveDigestWithExtras(digests[0], kind, id, kindMalformed, idMalformed, refHosts, refDigests)
	}
	if kindMalformed || idMalformed {
		return sbomSubjectResolution{invalidSubjectReason: "document subject fields are malformed"}
	}
	if kind != "" {
		return resolveExplicitKind(kind, id, refHosts, refDigests)
	}
	if id != "" {
		return resolveImplicitSubjectID(id, refHosts, refDigests)
	}
	return resolveAnchorFallback(refHosts, refDigests, correlationAnchors)
}

func resolveDigestWithExtras(
	digest string,
	kind string,
	id string,
	kindMalformed bool,
	idMalformed bool,
	refHosts []hostSubjectCandidate,
	refDigests []string,
) sbomSubjectResolution {
	if kindMalformed || idMalformed || len(refHosts) > 0 {
		return sbomSubjectResolution{ambiguousSubject: true, conflictingSubject: true}
	}
	for _, refDigest := range refDigests {
		if refDigest != digest {
			return sbomSubjectResolution{ambiguousSubject: true, conflictingSubject: true}
		}
	}
	if id != "" {
		if (kind != "" && !isContainerSubjectKind(kind)) || id != digest {
			return sbomSubjectResolution{ambiguousSubject: true, conflictingSubject: true}
		}
		return sbomSubjectResolution{
			subjectDigest: digest,
			subjectKind:   SubjectKindContainerImage,
			subjectID:     digest,
		}
	}
	if kind == "" || isContainerSubjectKind(kind) {
		return sbomSubjectResolution{
			subjectDigest: digest,
			subjectKind:   SubjectKindContainerImage,
			subjectID:     digest,
		}
	}
	if isHostSBOMSubjectKind(kind) {
		if isDigestToken(digest) {
			return sbomSubjectResolution{digestHostSubject: true, invalidSubjectReason: "host subject cannot be a content digest"}
		}
		return sbomSubjectResolution{
			subjectDigest:     digest,
			subjectKind:       kind,
			digestHostSubject: true,
		}
	}
	return sbomSubjectResolution{
		unrecognizedSubjectKind: true,
		invalidSubjectReason:    "document reports an unrecognized subject_kind " + kind,
	}
}

func resolveExplicitKind(
	kind string,
	id string,
	refHosts []hostSubjectCandidate,
	refDigests []string,
) sbomSubjectResolution {
	if isContainerSubjectKind(kind) {
		return sbomSubjectResolution{invalidSubjectReason: "container_image subject requires non-empty subject_digest"}
	}
	if !isHostSBOMSubjectKind(kind) {
		return sbomSubjectResolution{
			unrecognizedSubjectKind: true,
			invalidSubjectReason:    fmt.Sprintf("unsupported subject_kind %q", kind),
		}
	}
	if !isValidHostSubject(kind, id) {
		return sbomSubjectResolution{
			invalidSubjectReason: fmt.Sprintf("invalid subject_id for subject_kind %q", kind),
		}
	}
	if len(refDigests) > 0 || hasConflictingReference(kind, id, refHosts) {
		return sbomSubjectResolution{ambiguousSubject: true, conflictingSubject: true}
	}
	return sbomSubjectResolution{
		subjectKind: kind,
		subjectID:   id,
	}
}

func resolveImplicitSubjectID(
	id string,
	refHosts []hostSubjectCandidate,
	refDigests []string,
) sbomSubjectResolution {
	kind, _, ok := classifyHostSubjectRef(id)
	if !ok {
		return sbomSubjectResolution{invalidSubjectReason: "subject_id without subject_kind is not a recognized AMI or EC2 instance"}
	}
	if len(refDigests) > 0 || hasConflictingReference(kind, id, refHosts) {
		return sbomSubjectResolution{ambiguousSubject: true, conflictingSubject: true}
	}
	return sbomSubjectResolution{
		subjectKind: kind,
		subjectID:   id,
	}
}

func resolveAnchorFallback(
	refHosts []hostSubjectCandidate,
	refDigests []string,
	correlationAnchors []string,
) sbomSubjectResolution {
	seen := make(map[hostSubjectCandidate]struct{}, len(refHosts)+len(correlationAnchors))
	var unique []hostSubjectCandidate
	addCandidate := func(c hostSubjectCandidate) {
		if _, exists := seen[c]; exists {
			return
		}
		seen[c] = struct{}{}
		unique = append(unique, c)
	}
	for _, c := range refHosts {
		addCandidate(c)
	}
	for _, anchor := range correlationAnchors {
		if kind, canonicalID, ok := classifyHostSubjectRef(anchor); ok {
			addCandidate(hostSubjectCandidate{kind: kind, id: canonicalID})
		}
	}
	if len(refDigests) > 0 && len(unique) > 0 {
		return sbomSubjectResolution{ambiguousSubject: true, conflictingSubject: true}
	}
	if len(unique) > 1 {
		return sbomSubjectResolution{ambiguousSubject: true, conflictingSubject: true}
	}
	if len(unique) == 1 {
		return sbomSubjectResolution{
			subjectKind: unique[0].kind,
			subjectID:   unique[0].id,
		}
	}
	return sbomSubjectResolution{}
}

func hasMalformedStringField(payload map[string]any, key string, decoded string) bool {
	if payload == nil {
		return false
	}
	raw, exists := payload[key]
	if !exists || raw == nil {
		return false
	}
	_, isString := raw.(string)
	return !isString && decoded == ""
}

func hasConflictingReference(kind, id string, refs []hostSubjectCandidate) bool {
	normalizedKind := normalizeSubjectKind(kind)
	canonicalID := canonicalHostSubjectID(normalizedKind, id)
	for _, ref := range refs {
		refKind := normalizeSubjectKind(ref.kind)
		if refKind != normalizedKind || canonicalHostSubjectID(refKind, ref.id) != canonicalID {
			return true
		}
	}
	return false
}

func canonicalHostSubjectID(kind, id string) string {
	if _, canonicalID, ok := classifyHostSubjectRef(id); ok {
		return canonicalID
	}
	return strings.TrimSpace(id)
}

func collectSubjectReferenceCandidates(payload map[string]any) ([]hostSubjectCandidate, []string) {
	if payload == nil {
		return nil, nil
	}
	raw, exists := payload["subject_references"]
	if !exists || raw == nil {
		return nil, nil
	}
	seen := map[hostSubjectCandidate]struct{}{}
	var out []hostSubjectCandidate
	var digests []string
	add := func(c hostSubjectCandidate) {
		if _, ok := seen[c]; ok {
			return
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}

	switch items := raw.(type) {
	case []string:
		for _, item := range items {
			if c, digest, ok := parseSubjectReferenceString(item); digest != "" {
				digests = append(digests, digest)
			} else if ok {
				add(c)
			}
		}
	case []any:
		for _, item := range items {
			switch typed := item.(type) {
			case string:
				if c, digest, ok := parseSubjectReferenceString(typed); digest != "" {
					digests = append(digests, digest)
				} else if ok {
					add(c)
				}
			case map[string]any:
				if c, digest, ok := parseSubjectReferenceMap(typed); digest != "" {
					digests = append(digests, digest)
				} else if ok {
					add(c)
				}
			}
		}
	}
	return out, payloadcore.UniqueSortedStrings(digests)
}

func parseSubjectReferenceString(raw string) (hostSubjectCandidate, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return hostSubjectCandidate{}, "", false
	}
	if isDigestToken(trimmed) {
		return hostSubjectCandidate{}, trimmed, false
	}
	if kind, id, ok := classifyHostSubjectRef(trimmed); ok {
		return hostSubjectCandidate{kind: kind, id: id}, "", true
	}
	return hostSubjectCandidate{}, "", false
}

func parseSubjectReferenceMap(m map[string]any) (hostSubjectCandidate, string, bool) {
	if digest := payloadcore.SemanticPayloadString(m, "subject_digest"); digest != "" {
		return hostSubjectCandidate{}, digest, false
	}
	kind := normalizeSubjectKind(payloadcore.FirstNonBlank(
		payloadcore.SemanticPayloadString(m, "subject_kind"),
		payloadcore.SemanticPayloadString(m, "kind"),
	))
	id := strings.TrimSpace(payloadcore.FirstNonBlank(
		payloadcore.SemanticPayloadString(m, "subject_id"),
		payloadcore.SemanticPayloadString(m, "id"),
	))
	if kind != "" {
		if !IsHostSubjectKind(kind) || !isValidHostSubject(kind, id) {
			return hostSubjectCandidate{}, "", false
		}
		return hostSubjectCandidate{kind: kind, id: id}, "", true
	}
	if inferredKind, canonicalID, ok := classifyHostSubjectRef(id); ok {
		return hostSubjectCandidate{kind: inferredKind, id: canonicalID}, "", true
	}
	return hostSubjectCandidate{}, "", false
}

func classifyHostSubjectRef(raw string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if isValidPrefixToken(trimmed, "ami-") {
		return SubjectKindAMI, trimmed, true
	}
	if isValidPrefixToken(trimmed, "i-") {
		return SubjectKindEC2Instance, trimmed, true
	}
	if rest, ok := strings.CutPrefix(trimmed, "ami:"); ok && isValidPrefixToken(rest, "ami-") {
		return SubjectKindAMI, rest, true
	}
	if rest, ok := strings.CutPrefix(trimmed, "ec2_instance:"); ok && isValidPrefixToken(rest, "i-") {
		return SubjectKindEC2Instance, rest, true
	}
	if rest, ok := strings.CutPrefix(trimmed, "ec2:"); ok && isValidPrefixToken(rest, "i-") {
		return SubjectKindEC2Instance, rest, true
	}
	if strings.HasPrefix(trimmed, "arn:") {
		if idx := strings.LastIndex(trimmed, ":image/"); idx >= 0 {
			id := trimmed[idx+len(":image/"):]
			if isValidPrefixToken(id, "ami-") {
				return SubjectKindAMI, id, true
			}
		}
		if idx := strings.LastIndex(trimmed, ":instance/"); idx >= 0 {
			id := trimmed[idx+len(":instance/"):]
			if isValidPrefixToken(id, "i-") {
				return SubjectKindEC2Instance, id, true
			}
		}
	}
	return "", "", false
}
