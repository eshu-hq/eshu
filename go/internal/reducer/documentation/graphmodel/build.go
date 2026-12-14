// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"net/url"
	"sort"
	"strings"

	documentationv1 "github.com/eshu-hq/eshu-sdk/factschema/documentation/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
)

// TargetKindRepositoryRemoteURL is the target kind of a documentation
// repository link row: its target_entity_id is the normalized https remote
// URL, never a canonical node id. Entity mention rows carry the candidate's
// own kind instead.
const TargetKindRepositoryRemoteURL = "repository_remote_url"

// linkKindRepository is the only collector link classification this package
// resolves. Every other target_kind (work_item, external_uri,
// confluence_reference, ...) writes nothing. A work_item link stays
// unrouted until the work item side can re-trigger its resolution, so a
// WorkItem that lands after the documentation generation is never missed
// (#12263).
const linkKindRepository = "repository"

// DeltaDocuments describes a delta generation's document set. A complete
// generation leaves Delta false.
type DeltaDocuments struct {
	Delta bool
	// DocumentIDs are the documents the delta changed or deleted.
	DocumentIDs []string
}

// DocumentUID is the DocumentationDocument uid. It is derived from the
// collector's stable document id alone, like the section uid, so a document
// keeps one node across revisions and generations.
func DocumentUID(documentID string) string {
	return "docdocument:" + documentID
}

// SectionUID is the DocumentationSection uid for a (document, section) pair.
// The DOCUMENTS edge templates MERGE the section on it.
func SectionUID(documentID, sectionID string) string {
	return "docsection:" + documentID + "|" + sectionID
}

// BuildWrite builds one scope's document graph write from its
// documentation_document facts. Per document id the fact with the winning
// fence (#12769) decides: a live fact projects a node, a tombstone deletes
// it. A complete generation also sweeps the scope's documents it no longer
// carries; a delta generation instead deletes the changed documents that
// have no live fact. Sweeps and delta deletions carry the generation's
// winning fence over every fact it loaded, documents or not, so a
// deleted-only delta still has a fence and a late replay of an older
// generation never removes a newer node. A generation with no fact at all
// writes nothing.
func BuildWrite(envelopes []facts.Envelope, scopeID, generationID string, delta DeltaDocuments) (Write, BuildStats) {
	type candidate struct {
		fence     Fence
		tombstone bool
		document  documentationv1.Document
	}
	stats := BuildStats{}
	winners := map[string]candidate{}
	var generationFence Fence
	haveFence := false
	for _, env := range envelopes {
		fence := Fence{GenerationID: env.GenerationID, Token: env.FencingToken, ObservedAt: env.ObservedAt}.OrGeneration(generationID)
		if !haveFence || fence.After(generationFence) {
			generationFence, haveFence = fence, true
		}
		if env.FactKind != docs.DocumentFactKind {
			continue
		}
		document, err := schemadecode.DecodeDocumentationDocument(env)
		if err != nil {
			stats.UndecodableSkipped++
			continue
		}
		documentID := strings.TrimSpace(document.DocumentID)
		if documentID == "" {
			stats.UndecodableSkipped++
			continue
		}
		if current, ok := winners[documentID]; ok && !fence.After(current.fence) {
			continue
		}
		winners[documentID] = candidate{fence: fence, tombstone: env.IsTombstone, document: document}
	}

	write := Write{ScopeID: scopeID, GenerationID: generationID}
	keep := []string{}
	for documentID, c := range winners {
		uid := DocumentUID(documentID)
		if c.tombstone {
			write.Deletions = append(write.Deletions, Deletion{UID: uid, Fence: c.fence})
			continue
		}
		sourceURL := strings.TrimSpace(deref(c.document.CanonicalURI))
		write.Documents = append(write.Documents, Document{
			UID: uid, DocumentID: documentID, SourceURL: sourceURL, Fence: c.fence,
			Properties: documentProperties(documentID, sourceURL, c.document),
		})
		keep = append(keep, uid)
	}
	if delta.Delta && haveFence {
		for _, documentID := range delta.DocumentIDs {
			documentID = strings.TrimSpace(documentID)
			if _, ok := winners[documentID]; ok || documentID == "" {
				continue
			}
			write.Deletions = append(write.Deletions, Deletion{UID: DocumentUID(documentID), Fence: generationFence})
		}
	}
	if !delta.Delta && haveFence {
		sort.Strings(keep)
		write.Sweep = &Sweep{Keep: keep, Fence: generationFence}
	}
	sort.Slice(write.Documents, func(i, j int) bool { return write.Documents[i].UID < write.Documents[j].UID })
	sort.Slice(write.Deletions, func(i, j int) bool { return write.Deletions[i].UID < write.Deletions[j].UID })
	return write, stats
}

// documentProperties is the DocumentationDocument property set: bounded
// identity and descriptive fields only. Owner references, ACL summaries,
// version authors, and source metadata are never stored on the node.
func documentProperties(documentID, sourceURL string, d documentationv1.Document) map[string]any {
	title := strings.TrimSpace(deref(d.Title))
	name := title
	if name == "" {
		name = documentID
	}
	labels := d.Labels
	if labels == nil {
		labels = []string{}
	}
	return map[string]any{
		"name":                name,
		"document_id":         documentID,
		"title":               title,
		"source_url":          sourceURL,
		"source_id":           deref(d.SourceID),
		"external_id":         deref(d.ExternalID),
		"revision_id":         deref(d.RevisionID),
		"parent_document_id":  deref(d.ParentDocumentID),
		"document_type":       deref(d.DocumentType),
		"format":              deref(d.Format),
		"language":            deref(d.Language),
		"labels":              labels,
		"document_updated_at": deref(d.DocumentUpdatedAt),
	}
}

// LinkEdgeRows builds DOCUMENTS_REPO rows from documentation_link facts.
// Only the collector's own classification counts: a repository link becomes
// the normalized https remote URL of its owner/repository pair. A link
// outside a section and every other kind write nothing. A malformed link is
// quarantined; an unsupported schema major is returned as a fatal error.
func LinkEdgeRows(envelopes []facts.Envelope, scopeID string) ([]map[string]any, []factdecode.QuarantinedFact, error) {
	rows := make([]map[string]any, 0)
	var quarantined []factdecode.QuarantinedFact
	seen := map[string]struct{}{}
	for _, env := range envelopes {
		if env.FactKind != docs.LinkFactKind || env.IsTombstone {
			continue
		}
		link, err := schemadecode.DecodeDocumentationLink(env)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		documentID := strings.TrimSpace(link.DocumentID)
		sectionID := strings.TrimSpace(deref(link.SectionID))
		if documentID == "" || sectionID == "" {
			continue
		}
		targetKind, target := resolveLinkTarget(strings.TrimSpace(deref(link.TargetKind)), strings.TrimSpace(link.TargetURI))
		if target == "" {
			continue
		}
		sectionUID := SectionUID(documentID, sectionID)
		key := sectionUID + "->" + targetKind + ":" + target
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		rows = append(rows, map[string]any{
			"section_uid":      sectionUID,
			"scope_id":         scopeID,
			"document_id":      documentID,
			"section_id":       sectionID,
			"target_entity_id": target,
			"target_kind":      targetKind,
			"link_id":          strings.TrimSpace(link.LinkID),
			"action":           "upsert",
		})
	}
	return rows, quarantined, nil
}

// resolveLinkTarget maps a classified link to its row target kind and key,
// or returns an empty target when the link names no exact graph anchor.
func resolveLinkTarget(kind, uri string) (string, string) {
	if kind != linkKindRepository {
		return "", ""
	}
	return TargetKindRepositoryRemoteURL, repositoryRemoteURL(uri)
}

// repositoryRemoteURL reduces an http(s) repository link to the normalized
// remote URL of its owner/repository pair, the form
// Repository.normalized_remote_url holds. A link with fewer than two path
// segments returns "".
func repositoryRemoteURL(uri string) string {
	parsed, err := url.Parse(uri)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
		return ""
	}
	segments := make([]string, 0, 2)
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == "" {
			continue
		}
		segments = append(segments, segment)
		if len(segments) == 2 {
			break
		}
	}
	if len(segments) < 2 {
		return ""
	}
	return repositoryidentity.NormalizeRemoteURL("https://" + parsed.Hostname() + "/" + segments[0] + "/" + segments[1])
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
