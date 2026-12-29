// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// HostSBOMRuntimeReachability names a finding whose SBOM component is
// anchored to an EC2 host through an AMI-baked SBOM attachment, mirroring
// image_sbom for registry-anchored components.
const HostSBOMRuntimeReachability = "host_sbom"

// hostSBOMProductImpactPath is one owned, host-anchored match for a CPE
// product: an SBOM component whose document attachment names an EC2 host
// the SSM platform index proves.
type hostSBOMProductImpactPath struct {
	component       supplychainmodel.SBOMComponent
	attachment      supplychainmodel.Attachment
	hosts           []supplychainmodel.HostInstance
	observedVersion string
	evidenceFactIDs []string
}

// hostSBOMProductImpactFindings builds one finding per host-anchored SBOM
// path, or nil when no component joins through a host attachment. It is the
// host counterpart to the image-anchored SBOM branch in
// classifySupplyChainImpactProducts: image subjects resolve first, host
// subjects resolve here, and only then does the CPE-consumption bridge run.
func hostSBOMProductImpactFindings(
	cve supplychainmodel.ImpactCVE,
	severityObservation supplychainmodel.ImpactCVE,
	publish supplychainmodel.ImpactCVE,
	product supplychainmodel.AffectedProduct,
	index SupplyChainImpactIndex,
) ([]scfinding.SupplyChainImpactFinding, []string) {
	paths, missing := matchingHostSBOMProductImpactPaths(product, index)
	if len(paths) == 0 {
		return nil, missing
	}
	out := make([]scfinding.SupplyChainImpactFinding, 0, len(paths))
	for _, path := range paths {
		finding := baseSupplyChainImpactProductFinding(cve, severityObservation, publish, product, index)
		finding.ObservedVersion = path.observedVersion
		finding.SubjectDigest = path.attachment.SubjectDigest
		finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, path.evidenceFactIDs...)
		finding.EvidencePath = append(finding.EvidencePath, chain.SBOMComponentFactKind, reducercontract.SBOMAttestationAttachmentFactKind, cloud.SSMHostPlatformFactKind)
		finding.Status = scfinding.SupplyChainImpactAffectedDerived
		finding.Confidence = "derived_product"
		finding.RuntimeReachability = HostSBOMRuntimeReachability
		finding.CanonicalWrites = 1
		finalizeSupplyChainImpactFinding(&finding, index, nil, aliasGroupMissingEvidence(finding.CVEID, index))
		out = append(out, finding)
	}
	return out, nil
}

// matchingHostSBOMProductImpactPaths joins NVD CPE products to SBOM
// components whose document attachment names an EC2 host the SSM platform
// index proves. Components already claimed by the image-anchored path stay
// there: a subject naming a container image identity resolves as an image,
// never as a host. Attachments the sbomattest family left unanchored
// (subject_mismatch, unknown_subject) never form a path here either — the
// fail-closed classification there is the admission gate, not a hint.
func matchingHostSBOMProductImpactPaths(
	product supplychainmodel.AffectedProduct,
	index SupplyChainImpactIndex,
) ([]hostSBOMProductImpactPath, []string) {
	var raw []hostSBOMProductImpactPath
	var missing []string
	for _, component := range index.components {
		if !version.ComponentMatchesAffectedProduct(component, product) {
			continue
		}
		attachment := index.attachments[component.DocumentID]
		if attachment.SubjectDigest == "" || attachment.Status == "subject_mismatch" || attachment.Status == "unknown_subject" {
			continue
		}
		if _, isImage := index.Images[attachment.SubjectDigest]; isImage {
			continue
		}
		hosts := index.hosts[attachment.SubjectDigest]
		if len(hosts) == 0 {
			missing = append(missing, "host platform evidence missing")
			continue
		}
		obsVer := payloadcore.FirstNonBlank(component.Version, version.VersionFromCPE23Criteria(component.CPE), version.VersionFromCPE23Criteria(product.Criteria))
		path := hostSBOMProductImpactPath{
			component:       component,
			attachment:      attachment,
			hosts:           hosts,
			observedVersion: obsVer,
			evidenceFactIDs: []string{component.FactID, attachment.FactID},
		}
		for _, host := range hosts {
			path.evidenceFactIDs = append(path.evidenceFactIDs, host.FactID)
		}
		raw = append(raw, path)
	}
	if len(raw) == 0 {
		return nil, payloadcore.UniqueSortedStrings(missing)
	}
	slices.SortFunc(raw, func(a, b hostSBOMProductImpactPath) int {
		return cmp.Or(
			cmp.Compare(a.attachment.SubjectDigest, b.attachment.SubjectDigest),
			cmp.Compare(a.observedVersion, b.observedVersion),
			cmp.Compare(a.component.FactID, b.component.FactID),
			cmp.Compare(a.attachment.FactID, b.attachment.FactID),
		)
	})
	paths := make([]hostSBOMProductImpactPath, 0, len(raw))
	byKey := make(map[string]int, len(raw))
	for _, item := range raw {
		dedupeKey := item.attachment.SubjectDigest + "\x00" + item.observedVersion
		if idx, dup := byKey[dedupeKey]; dup {
			paths[idx].evidenceFactIDs = append(paths[idx].evidenceFactIDs, item.evidenceFactIDs...)
			continue
		}
		byKey[dedupeKey] = len(paths)
		paths = append(paths, item)
	}
	return paths, nil
}

// supplyChainHostInstanceFromEnvelope decodes one aws_ssm_host_platform
// envelope into a HostInstance. It reads the aws_ssm_host family's wire
// kind raw (payloadcore), mirroring how supplyChainHostAppFromEnvelope
// reads aws_ssm_host_application: the supply_chain_impact domain keeps its
// own quarantine contract on this read rather than importing the ssmhost
// family. A fact missing a required host-tuple identity field, or naming a
// non-EC2 resource, is a per-fact input_invalid dead-letter, never a blank
// row that would join every host subject.
func supplyChainHostInstanceFromEnvelope(envelope facts.Envelope) (supplychainmodel.HostInstance, error) {
	const kind = cloud.SSMHostPlatformFactKind
	payload := envelope.Payload
	required := func(key string) (string, error) {
		value := payloadcore.PayloadStr(payload, key)
		if strings.TrimSpace(value) == "" {
			return "", factdecode.NewFactDecodeError(kind, &factschema.DecodeError{
				FactKind:       kind,
				Classification: factschema.ClassificationInputInvalid,
				Field:          key,
				Err:            fmt.Errorf("ssm host platform is missing required field %q", key),
			})
		}
		return value, nil
	}
	var host supplychainmodel.HostInstance
	var err error
	for _, key := range []string{"partition", "account_id", "region", "instance_id", "resource_type"} {
		if _, err = required(key); err != nil {
			return supplychainmodel.HostInstance{}, err
		}
	}
	if resourceType := payloadcore.PayloadStr(payload, "resource_type"); resourceType != "AWS::EC2::Instance" {
		return supplychainmodel.HostInstance{}, factdecode.NewFactDecodeError(kind, &factschema.DecodeError{
			FactKind:       kind,
			Classification: factschema.ClassificationInputInvalid,
			Field:          "resource_type",
			Err:            fmt.Errorf("ssm host platform resource type %q is not EC2", resourceType),
		})
	}
	host.FactID = envelope.FactID
	host.InstanceID = payloadcore.PayloadStr(payload, "instance_id")
	return host, nil
}
