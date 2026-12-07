// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"strings"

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

// normalizeSBOMSubjectKind canonicalizes the additive subject_kind payload
// key. Blank (a collector that predates the key) means "image". Any other
// value is preserved verbatim so the classifier can fail closed on an
// unrecognized kind instead of attaching it as an image.
func normalizeSBOMSubjectKind(raw string) string {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "" {
		return "image"
	}
	return kind
}

// isHostSBOMSubjectKind reports whether a normalized subject kind resolves
// its subject against SSM host platform anchors rather than container
// image digests.
func isHostSBOMSubjectKind(kind string) bool {
	switch kind {
	case "ami", "host", "ec2":
		return true
	default:
		return false
	}
}
