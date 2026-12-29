// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"sort"
	"strings"

	sbomv1 "github.com/eshu-hq/eshu-sdk/factschema/sbom/v1"
	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// Artifact kinds of an attachment decision.
const (
	ArtifactKindSBOM        = "sbom"
	ArtifactKindAttestation = "attestation"
)

// SBOMAttachment is one sbom_attestation_attachment decision, copied field by
// field by the hosting handler.
type SBOMAttachment struct {
	DocumentID         string
	ArtifactKind       string
	SubjectDigest      string
	SubjectKind        string
	Attached           bool
	Status             string
	DocumentDigest     string
	Format             string
	SpecVersion        string
	VerificationStatus string
	ParseStatus        string
	PredicateType      string
	BuilderID          string
}

// SBOMInput is one scope generation's SBOM and attestation evidence.
type SBOMInput struct {
	ScopeID      string
	GenerationID string
	// Envelopes are the handler's loaded facts. Only sbom.document,
	// attestation.statement, and sbom.component facts of this scope
	// generation are projected; cross-scope evidence is ignored.
	Envelopes   []facts.Envelope
	Attachments []SBOMAttachment
}

type ownDocument struct {
	label     string
	fence     Fence
	tombstone bool
}

// BuildSBOMAttestationGraph builds the SBOMDocument and Attestation nodes of
// the generation's own documents, each owning a HAS_SBOM or HAS_ATTESTATION
// edge from the one ContainerImage digest its attached decisions agree on,
// and an SBOM document's CONTAINS_COMPONENT edges from that image to the
// Package (exact package_id) and PackageVersion (exact package_id and
// version) of each decoded component.
//
// Fail closed: a document whose attached decisions name two digests, a host
// subject, or a non-sha256 subject owns no image edge and no component edge;
// a document none of whose decisions attached owns none either, so a
// previously attached edge is retracted. A tombstoned document becomes a
// deletion.
func BuildSBOMAttestationGraph(in SBOMInput) (Write, BuildStats) {
	write := Write{Family: FamilySBOMAttestation, ScopeID: in.ScopeID, GenerationID: in.GenerationID}
	var stats BuildStats
	docs := map[string]ownDocument{}
	for _, env := range ownEnvelopes(in.Envelopes, in.ScopeID, in.GenerationID, chain.SBOMDocumentFactKind, chain.AttestationStatementFactKind) {
		id, label, ok := documentIdentity(env)
		if !ok {
			stats.UndecodableSkipped++
			continue
		}
		candidate := ownDocument{label: label, fence: FenceOf(env), tombstone: env.IsTombstone}
		if existing, seen := docs[id]; seen && !candidate.fence.After(existing.fence) &&
			(!candidate.fence.Equal(existing.fence) || !candidate.tombstone) {
			continue
		}
		docs[id] = candidate
	}

	attachments := map[string][]SBOMAttachment{}
	for _, a := range in.Attachments {
		if id := strings.TrimSpace(a.DocumentID); id != "" {
			attachments[id] = append(attachments[id], a)
		}
	}
	components, incomplete, allIncomplete := ownComponents(in, &stats)

	ids := make([]string, 0, len(docs))
	for id := range docs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		doc := docs[id]
		if doc.tombstone {
			write.Deletions = append(write.Deletions, Deletion{Label: doc.label, ID: id, Fence: doc.fence})
			continue
		}
		decided := attachments[id]
		digest, ambiguous := attachedDigest(decided)
		if ambiguous {
			stats.AmbiguousSkipped++
		}
		node := Node{Label: doc.label, ID: id, Fence: doc.fence, Properties: documentProperties(doc.label, decided, digest)}
		if digest != "" {
			rel := RelHasSBOM
			if doc.label == LabelAttestation {
				rel = RelHasAttestation
			}
			node.Edges = append(node.Edges, Edge{Type: rel, TargetLabel: AnchorContainerImage, TargetKey: digest})
			if doc.label == LabelSBOMDocument {
				node.Edges = append(node.Edges, componentEdges(components[id], digest)...)
			}
		}
		node.ComponentsComplete = doc.label == LabelSBOMDocument && !allIncomplete && !incomplete[id]
		stats.Edges += len(node.Edges)
		write.Nodes = append(write.Nodes, node)
	}
	return write, stats
}

// documentIdentity mirrors the attachment domain's identity rule: the
// document_id or statement_id, else the fact id. A tombstone whose payload no
// longer decodes still names its id from the raw payload.
func documentIdentity(env facts.Envelope) (string, string, bool) {
	if env.FactKind == chain.AttestationStatementFactKind {
		if statement, err := schemadecode.DecodeAttestationStatement(env); err == nil {
			return payloadcore.FirstNonBlank(statement.StatementID, env.FactID), LabelAttestation, true
		}
		if id := payloadcore.PayloadStr(env.Payload, "statement_id"); env.IsTombstone && id != "" {
			return id, LabelAttestation, true
		}
		return "", "", false
	}
	if document, err := schemadecode.DecodeSBOMDocument(env); err == nil {
		return payloadcore.FirstNonBlank(document.DocumentID, env.FactID), LabelSBOMDocument, true
	}
	if id := payloadcore.PayloadStr(env.Payload, "document_id"); env.IsTombstone && id != "" {
		return id, LabelSBOMDocument, true
	}
	return "", "", false
}

// attachedDigest returns the one exact container digest every attached
// decision of a document names. Two different digests are ambiguous.
func attachedDigest(decided []SBOMAttachment) (string, bool) {
	digest := ""
	for _, a := range decided {
		if !a.Attached || !containerSubject(a.SubjectKind) || !ExactImageDigest(a.SubjectDigest) {
			continue
		}
		candidate := strings.TrimSpace(a.SubjectDigest)
		if digest != "" && digest != candidate {
			return "", true
		}
		digest = candidate
	}
	return digest, false
}

func containerSubject(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "", "container_image", "image", "oci_image":
		return true
	default:
		return false
	}
}

type component struct {
	packageID string
	version   string
}

// ownComponents decodes the generation's live sbom.component facts by
// document. A component that fails decode marks its document incomplete; one
// whose document cannot be read marks every document incomplete.
func ownComponents(in SBOMInput, stats *BuildStats) (map[string][]component, map[string]bool, bool) {
	byDocument := map[string][]component{}
	incomplete := map[string]bool{}
	allIncomplete := false
	for _, env := range ownEnvelopes(in.Envelopes, in.ScopeID, in.GenerationID, chain.SBOMComponentFactKind) {
		if env.IsTombstone {
			continue
		}
		decoded, err := schemadecode.DecodeSBOMComponent(env)
		documentID := strings.TrimSpace(decoded.DocumentID)
		if err != nil || documentID == "" {
			stats.UndecodableSkipped++
			if doc := strings.TrimSpace(payloadcore.PayloadStr(env.Payload, "document_id")); doc != "" {
				incomplete[doc] = true
			} else {
				allIncomplete = true
			}
			continue
		}
		c, ok := componentIdentity(decoded)
		if !ok {
			// Decoded, but no exact Package identity: no edge is guessed,
			// and the document stays retractable.
			stats.UnresolvedSkipped++
			continue
		}
		byDocument[documentID] = append(byDocument[documentID], c)
	}
	return byDocument, incomplete, allIncomplete
}

// componentIdentity returns the component's Package anchor identity: the
// collector's canonical package_id, else the canonical packageidentity id
// derived from its purl (the same id the package registry writer keys
// Package.uid by). The version is the payload version, else the purl
// version. A component with neither id nor a parseable purl reports false.
func componentIdentity(decoded sbomv1.Component) (component, bool) {
	purl := trimmed(decoded.PURL)
	packageID := trimmed(decoded.PackageID)
	if packageID == "" {
		derived, err := packageidentity.PackageIDFromPURL(purl)
		if err != nil || strings.TrimSpace(derived) == "" {
			return component{}, false
		}
		packageID = strings.TrimSpace(derived)
	}
	return component{
		packageID: packageID,
		version:   payloadcore.FirstNonBlank(trimmed(decoded.Version), purlVersion(purl)),
	}, true
}

// purlVersion returns the version segment of a purl: the text after the last
// '@' that follows the last '/', with qualifiers and subpath cut first. A
// string without the pkg: scheme is not a purl and yields no version.
func purlVersion(purl string) string {
	base := strings.TrimSpace(purl)
	if !strings.HasPrefix(base, "pkg:") {
		return ""
	}
	if cut := strings.IndexAny(base, "?#"); cut >= 0 {
		base = base[:cut]
	}
	at := strings.LastIndex(base, "@")
	if at <= strings.LastIndex(base, "/") {
		return ""
	}
	return strings.TrimSpace(base[at+1:])
}

func componentEdges(components []component, digest string) []Edge {
	seen := map[Edge]struct{}{}
	var out []Edge
	add := func(edge Edge) {
		if _, dup := seen[edge]; !dup {
			seen[edge] = struct{}{}
			out = append(out, edge)
		}
	}
	for _, c := range components {
		if c.packageID == "" {
			continue
		}
		add(Edge{Type: RelContainsComponent, TargetLabel: AnchorPackage, TargetKey: c.packageID, ViaDigest: digest})
		if c.version != "" {
			add(Edge{Type: RelContainsComponent, TargetLabel: AnchorPackageVersion, TargetKey: c.packageID, TargetVersion: c.version, ViaDigest: digest})
		}
	}
	sort.Slice(out, func(i, j int) bool { return edgeLess(out[i], out[j]) })
	return out
}

func documentProperties(label string, decided []SBOMAttachment, digest string) map[string]any {
	var chosen SBOMAttachment
	for _, a := range decided {
		if a.Attached || chosen.DocumentID == "" {
			chosen = a
		}
		if a.Attached {
			break
		}
	}
	props := map[string]any{
		"attachment_status":   nonBlank(chosen.Status),
		"document_digest":     nonBlank(chosen.DocumentDigest),
		"format":              nonBlank(chosen.Format),
		"spec_version":        nonBlank(chosen.SpecVersion),
		"verification_status": nonBlank(chosen.VerificationStatus),
		"parse_status":        nonBlank(chosen.ParseStatus),
		"subject_digest":      nonBlank(digest),
	}
	if label == LabelAttestation {
		props["predicate_type"] = nonBlank(chosen.PredicateType)
		props["builder_id"] = nonBlank(chosen.BuilderID)
	}
	return props
}
