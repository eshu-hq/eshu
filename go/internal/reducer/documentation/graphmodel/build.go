// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"net/url"
	"slices"
	"sort"
	"strings"

	documentationv1 "github.com/eshu-hq/eshu-sdk/factschema/documentation/v1"
	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// TargetKindRepositoryRemoteURL is the target kind of a documentation
// repository link row: its target_entity_id is the normalized https remote
// URL, never a canonical node id. Entity mention rows carry the candidate's
// own kind instead.
const TargetKindRepositoryRemoteURL = "repository_remote_url"

// linkKindRepository and linkKindWorkItem are the structured collector link
// classifications this package resolves (#12263). Repository links project
// DOCUMENTS_REPO through LinkEdgeRows; work_item links populate
// DocumentationDocument.referenced_work_item_keys so the two-sided
// REFERENCES_WORK_ITEM bridge converges whichever of the document and the
// WorkItem lands last.
const (
	linkKindRepository = "repository"
	linkKindWorkItem   = "work_item"
)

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
	workItemKeysByDoc := map[string]map[string]struct{}{}
	var generationFence Fence
	haveFence := false
	for _, env := range envelopes {
		fence := Fence{GenerationID: env.GenerationID, Token: env.FencingToken, ObservedAt: env.ObservedAt}.OrGeneration(generationID)
		if !haveFence || fence.After(generationFence) {
			generationFence, haveFence = fence, true
		}
		if env.FactKind == docs.LinkFactKind && !env.IsTombstone {
			if link, err := schemadecode.DecodeDocumentationLink(env); err == nil {
				docID := strings.TrimSpace(link.DocumentID)
				if docID != "" {
					if key := workItemKeyFromLink(link); key != "" {
						if workItemKeysByDoc[docID] == nil {
							workItemKeysByDoc[docID] = map[string]struct{}{}
						}
						workItemKeysByDoc[docID][key] = struct{}{}
					}
				}
			}
			continue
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
		refKeys := sortedStringSet(workItemKeysByDoc[documentID])
		props := documentProperties(documentID, sourceURL, c.document)
		props["referenced_work_item_keys"] = refKeys
		write.Documents = append(write.Documents, Document{
			UID: uid, DocumentID: documentID, SourceURL: sourceURL,
			ReferencedWorkItemKeys: refKeys, Fence: c.fence,
			Properties: props,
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

// twoSegmentForgeHosts names forges whose repository paths always have exactly
// two segments (owner/repo), so every trailing web-UI path segment (settings,
// security, blob, issues, pull, wiki, etc.) can be stripped unconditionally.
var twoSegmentForgeHosts = map[string]struct{}{
	"github.com":    {},
	"bitbucket.org": {},
}

// repoWebUISubpaths names forge web-UI path segments that follow a repository
// path on multi-segment hosts without a canonical /-/ separator. They are
// stripped only when followed by at least one further segment so a bare
// subgroup repository named blob/tree/issues/src is preserved.
var repoWebUISubpaths = map[string]struct{}{
	"blob":           {},
	"tree":           {},
	"raw":            {},
	"issues":         {},
	"pull":           {},
	"pulls":          {},
	"merge_requests": {},
	"commit":         {},
	"commits":        {},
	"releases":       {},
	"tags":           {},
	"wiki":           {},
	"actions":        {},
	"pipelines":      {},
	"src":            {},
	"compare":        {},
	"branches":       {},
	"settings":       {},
}

// repositoryRemoteURL reduces an http(s) repository link to the normalized
// remote URL of its repository path (including multi-segment GitLab subgroups),
// the form Repository.normalized_remote_url holds. A link with fewer than two
// repository path segments returns "".
func repositoryRemoteURL(uri string) string {
	parsed, err := url.Parse(uri)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
		return ""
	}
	segments := make([]string, 0, 4)
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == "" {
			continue
		}
		segments = append(segments, segment)
	}
	if len(segments) < 2 {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if _, fixedTwo := twoSegmentForgeHosts[host]; fixedTwo {
		segments = segments[:2]
	} else if dashIdx := slices.Index(segments, "-"); dashIdx >= 0 {
		segments = segments[:dashIdx]
	} else {
		for i := 2; i+1 < len(segments); i++ {
			if _, isSubpath := repoWebUISubpaths[strings.ToLower(segments[i])]; isSubpath {
				segments = segments[:i]
				break
			}
		}
	}
	if len(segments) < 2 {
		return ""
	}
	return repositoryidentity.NormalizeRemoteURL("https://" + parsed.Hostname() + "/" + strings.Join(segments, "/"))
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func sortedStringSet(set map[string]struct{}) []string {
	if len(set) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// workItemKeyFromLink extracts an exact work item key (e.g. "OPS-12") from a
// structured documentation_link fact classified as work_item.
func workItemKeyFromLink(link documentationv1.Link) string {
	if !strings.EqualFold(strings.TrimSpace(deref(link.TargetKind)), linkKindWorkItem) {
		return ""
	}
	for _, metaKey := range []string{"work_item_key", "issue_key"} {
		if k := normalizeWorkItemKey(link.SourceMetadata[metaKey]); k != "" {
			return k
		}
	}
	rawURI := strings.TrimSpace(link.TargetURI)
	if rawURI == "" {
		return ""
	}
	if k := normalizeWorkItemKey(rawURI); k != "" {
		return k
	}
	parsed, err := url.Parse(rawURI)
	if err != nil {
		return ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "jira":
		if path := strings.Trim(parsed.Path, "/"); path != "" {
			if k := normalizeWorkItemKey(path); k != "" {
				return k
			}
		}
		return normalizeWorkItemKey(parsed.Host)
	case "http", "https":
		segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		for i := 0; i+1 < len(segments); i++ {
			if strings.EqualFold(segments[i], "browse") {
				if k := normalizeWorkItemKey(segments[i+1]); k != "" {
					return k
				}
			}
		}
		if sel := parsed.Query().Get("selectedIssue"); sel != "" {
			return normalizeWorkItemKey(sel)
		}
	}
	return ""
}

// normalizeWorkItemKey validates and uppercases a standard issue key of the
// form <PROJECT>-<NUMBER> (e.g. "OPS-12", "ENG_CORE-404").
func normalizeWorkItemKey(raw string) string {
	key := strings.ToUpper(strings.TrimSpace(raw))
	dash := strings.IndexByte(key, '-')
	if dash <= 0 || dash == len(key)-1 {
		return ""
	}
	prefix, num := key[:dash], key[dash+1:]
	if prefix[0] < 'A' || prefix[0] > 'Z' {
		return ""
	}
	for i := 1; i < len(prefix); i++ {
		c := prefix[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return ""
		}
	}
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return ""
		}
	}
	return key
}
