// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"strings"
	"unicode"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// sbomAttachmentHostAnchor is one admitted aws_ssm_host_platform observation
// an AMI/EC2 host subject resolves against. The instance ID is the join key:
// an AMI-baked SBOM names the host it was baked for, and the platform
// observation proves that host exists in this scope's inventory.
type sbomAttachmentHostAnchor struct {
	factID     string
	instanceID string
}

// sbomAttachmentHostAnchorFromEnvelope reads one aws_ssm_host_platform
// envelope raw into a host anchor. A blank instance_id never anchors: it
// would join every empty host subject, so the fact is skipped the way a
// blank-digest image anchor is.
func sbomAttachmentHostAnchorFromEnvelope(envelope facts.Envelope) sbomAttachmentHostAnchor {
	return sbomAttachmentHostAnchor{
		factID:     envelope.FactID,
		instanceID: payloadcore.PayloadString(envelope.Payload, "instance_id"),
	}
}

// indexSBOMHostPlatformAnchor appends one aws_ssm_host_platform envelope's
// host anchor to index.hosts. Split out of buildSBOMAttachmentIndex's
// switch to keep that function under the package's function-length limit;
// index's maps are reference types, so mutations here are visible to the
// caller.
func indexSBOMHostPlatformAnchor(index sbomAttachmentIndex, envelope facts.Envelope) {
	host := sbomAttachmentHostAnchorFromEnvelope(envelope)
	if host.instanceID != "" {
		index.hosts[host.instanceID] = append(index.hosts[host.instanceID], host)
	}
}

// indexSBOMComponent decodes one sbom.component envelope and, when it
// carries a non-empty document_id, appends it to index.components. Split
// out of buildSBOMAttachmentIndex's switch to keep that function under the
// package's function-length limit, mirroring indexSBOMDependencyRelationship
// and indexSBOMExternalReference; index's maps are reference types, so
// mutations here are visible to the caller. Returns the same
// (quarantinedFact, isQuarantine, fatal) triple as partitionDecodeFailures
// for the caller to fold into its own quarantine slice and fatal-error
// short-circuit.
func indexSBOMComponent(
	index sbomAttachmentIndex,
	envelope facts.Envelope,
) (factdecode.QuarantinedFact, bool, error) {
	component, err := schemadecode.DecodeSBOMComponent(envelope)
	if err != nil {
		return factdecode.PartitionDecodeFailures(envelope, err)
	}
	if component.DocumentID != "" {
		index.components[component.DocumentID] = append(index.components[component.DocumentID], sbomAttachmentComponentEvidence{
			factID:           envelope.FactID,
			componentID:      derefString(component.ComponentID),
			name:             derefString(component.Name),
			version:          derefString(component.Version),
			purl:             derefString(component.PURL),
			cpe:              derefString(component.CPE),
			ecosystem:        derefString(component.Ecosystem),
			lockfilePath:     derefString(component.LockfilePath),
			dependencyScope:  derefString(component.DependencyScope),
			dependencyType:   derefString(component.DependencyType),
			extractionReason: derefString(component.ExtractionReason),
		})
	}
	return factdecode.QuarantinedFact{}, false, nil
}

// isHostSBOMSubjectKind reports whether a normalized subject kind resolves
// its subject against SSM host platform anchors rather than container
// image digests.
func isHostSBOMSubjectKind(kind string) bool {
	return IsHostSubjectKind(kind)
}

func isValidHostSubject(kind, id string) bool {
	if id == "" || hasWhitespaceOrControl(id) {
		return false
	}
	switch normalizeSubjectKind(kind) {
	case SubjectKindAMI:
		return isValidAMIID(id)
	case SubjectKindEC2Instance:
		return isValidEC2InstanceID(id)
	case SubjectKindVMHost, SubjectKindHost:
		return !isDigestToken(id)
	default:
		return false
	}
}

func isValidAMIID(id string) bool {
	if isValidPrefixToken(id, "ami-") {
		return true
	}
	if strings.HasPrefix(id, "arn:") {
		if idx := strings.LastIndex(id, ":image/"); idx >= 0 {
			return isValidPrefixToken(id[idx+len(":image/"):], "ami-")
		}
	}
	return false
}

func isValidEC2InstanceID(id string) bool {
	if isValidPrefixToken(id, "i-") {
		return true
	}
	if strings.HasPrefix(id, "arn:") {
		if idx := strings.LastIndex(id, ":instance/"); idx >= 0 {
			return isValidPrefixToken(id[idx+len(":instance/"):], "i-")
		}
	}
	return false
}

func isValidPrefixToken(value, prefix string) bool {
	rest, ok := strings.CutPrefix(value, prefix)
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if !isHostIDTokenRune(r) {
			return false
		}
	}
	return true
}

func isHostIDTokenRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '-'
}

func isDigestToken(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(lower, "sha256:") ||
		strings.HasPrefix(lower, "sha512:") ||
		strings.HasPrefix(lower, "sha384:")
}

func hasWhitespaceOrControl(value string) bool {
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func hostSubjectAttachmentReason(status SBOMAttachmentStatus) string {
	switch status {
	case SBOMAttachmentAttachedVerified:
		return "host subject matched and verification passed"
	case SBOMAttachmentAttachedUnverified:
		return "host subject matched but verification did not pass"
	default:
		return "host subject matched with parse-only evidence"
	}
}

func hostSubjectAttachmentScope(status SBOMAttachmentStatus) (string, []string) {
	switch status {
	case SBOMAttachmentAttachedParseOnly:
		return "parse_only_unanchored", nil
	case SBOMAttachmentAttachedVerified, SBOMAttachmentAttachedUnverified:
		return "subject_only_unanchored", nil
	default:
		return "unanchored", nil
	}
}
