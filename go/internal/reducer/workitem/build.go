// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

// factKinds are the kinds the projection loads.
var factKinds = []string{facts.WorkItemRecordFactKind, facts.WorkItemExternalLinkFactKind}

// built is one scope generation's write plus the facts it quarantined.
type built struct {
	write       pgworkitem.Write
	quarantined []factdecode.QuarantinedFact
	// orphanLinks counts external links whose work item record is not in the
	// generation; they are not stored (the record's own generation already
	// wrote its links).
	orphanLinks int
}

// buildWrite decodes the generation's own work_item.record and
// work_item.external_link facts into one work_items_current write. Facts of
// other scopes or generations are ignored: the Jira collector is incremental,
// so a generation's records are exactly the issues that changed, and their
// external links arrive in the same generation. A malformed fact is
// quarantined; any other error fails the intent.
func buildWrite(envelopes []facts.Envelope, scopeID, generationID string) (built, error) {
	out := built{write: pgworkitem.Write{ScopeID: scopeID, GenerationID: generationID}}
	links := map[string][]pgworkitem.ExternalLink{}
	for _, env := range envelopes {
		if env.ScopeID != scopeID || env.GenerationID != generationID {
			continue
		}
		var err error
		switch env.FactKind {
		case facts.WorkItemRecordFactKind:
			err = appendRecord(&out.write, env)
		case facts.WorkItemExternalLinkFactKind:
			err = collectLink(links, env)
		default:
			continue
		}
		if err == nil {
			continue
		}
		q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
		if fatal != nil {
			return built{}, fatal
		}
		if ok {
			out.quarantined = append(out.quarantined, q)
		}
	}
	// Collapse retried records to one item per key before links attach:
	// attachLinks hands each owner's links to the first item it meets, so a
	// losing duplicate would take them and leave the winner with none.
	out.write.Items = winningItems(out.write.Items)
	// Alias work_item_key only for the winners, so a superseded retry with a
	// different key cannot leave a stale alias that pulls links onto them.
	keyAlias := make(map[string]string, len(out.write.Items))
	for _, item := range out.write.Items {
		keyAlias[aliasKey(item.Provider, item.WorkItemKey)] = linkKey(item.Key)
	}
	out.orphanLinks = attachLinks(out.write.Items, links, keyAlias)
	return out, nil
}

// winningItems keeps one item per key: the greater fence, then the greater
// fact id, so the result does not depend on fact order. The result is sorted
// by key.
func winningItems(items []pgworkitem.WorkItem) []pgworkitem.WorkItem {
	byKey := make(map[string]pgworkitem.WorkItem, len(items))
	for _, item := range items {
		k := linkKey(item.Key)
		if prior, seen := byKey[k]; !seen || wins(item, prior) {
			byKey[k] = item
		}
	}
	out := make([]pgworkitem.WorkItem, 0, len(byKey))
	for _, item := range byKey {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return linkKey(out[i].Key) < linkKey(out[j].Key) })
	return out
}

// wins reports whether item replaces prior for the same key: the greater
// fence, then the greater fact id.
func wins(item, prior pgworkitem.WorkItem) bool {
	if item.After(prior.Fence) {
		return true
	}
	if prior.After(item.Fence) {
		return false
	}
	return item.FactID > prior.FactID
}

func appendRecord(write *pgworkitem.Write, env facts.Envelope) error {
	record, err := schemadecode.DecodeWorkItemRecord(env)
	if err != nil {
		return err
	}
	key := pgworkitem.Key{Provider: strings.TrimSpace(record.Provider), ProviderWorkItemID: strings.TrimSpace(record.ProviderWorkItemID)}
	workItemKey := strings.TrimSpace(record.WorkItemKey)
	switch {
	case key.Provider == "":
		return factdecode.BlankIdentityError(env.FactKind, "provider")
	case key.ProviderWorkItemID == "":
		return factdecode.BlankIdentityError(env.FactKind, "provider_work_item_id")
	case workItemKey == "":
		return factdecode.BlankIdentityError(env.FactKind, "work_item_key")
	}
	fence := fenced.Fence{GenerationID: env.GenerationID, Token: env.FencingToken, ObservedAt: env.ObservedAt}
	if env.IsTombstone {
		write.Deletions = append(write.Deletions, pgworkitem.Deletion{Fence: fence, Key: key})
		return nil
	}
	created, err := parseOptionalTime(env.FactKind, "created_at", record.CreatedAt)
	if err != nil {
		return err
	}
	updated, err := parseOptionalTime(env.FactKind, "updated_at", record.UpdatedAt)
	if err != nil {
		return err
	}
	resolved, err := parseOptionalTime(env.FactKind, "resolved_at", record.ResolvedAt)
	if err != nil {
		return err
	}
	write.Items = append(write.Items, pgworkitem.WorkItem{
		Fence: fence, Key: key, WorkItemKey: workItemKey, FactID: env.FactID,
		ProjectKey: deref(record.ProjectKey), ProjectName: deref(record.ProjectName),
		IssueType: deref(record.IssueTypeName), Status: deref(record.StatusName),
		Priority: deref(record.Priority), Resolution: deref(record.Resolution),
		Summary: deref(record.Summary), SourceURL: deref(record.SourceURL),
		ParentKey: deref(record.ParentKey), EpicKey: deref(record.EpicKey),
		SprintName: deref(record.SprintName), SprintState: deref(record.SprintState),
		Labels: cleanSorted(record.Labels), Components: cleanSorted(record.Components),
		FixVersions: cleanSorted(record.FixVersions), SubtaskKeys: cleanSorted(record.SubtaskKeys),
		IssueLinks: issueLinks(record.IssueLinks),
		CreatedAt:  created, UpdatedAt: updated, ResolvedAt: resolved,
	})
	return nil
}

// collectLink decodes one external link and files it under its work item:
// by (provider, provider_work_item_id) when the link carries the id, else by
// (provider, work_item_key). A tombstoned link is dropped: the issue's
// record re-projects its full link set from the same generation.
func collectLink(links map[string][]pgworkitem.ExternalLink, env facts.Envelope) error {
	link, err := schemadecode.DecodeWorkItemExternalLink(env)
	if err != nil {
		return err
	}
	provider := strings.TrimSpace(link.Provider)
	if provider == "" {
		return factdecode.BlankIdentityError(env.FactKind, "provider")
	}
	id, key := deref(link.ProviderWorkItemID), deref(link.WorkItemKey)
	if id == "" && key == "" {
		return factdecode.BlankIdentityError(env.FactKind, "provider_work_item_id")
	}
	if env.IsTombstone {
		return nil
	}
	owner := aliasKey(provider, key)
	if id != "" {
		owner = linkKey(pgworkitem.Key{Provider: provider, ProviderWorkItemID: id})
	}
	links[owner] = appendUniqueLinks(links[owner], pgworkitem.ExternalLink{
		ApplicationName: deref(link.ApplicationName), ApplicationType: deref(link.ApplicationType),
		Relationship: deref(link.Relationship), Title: deref(link.Title),
		SanitizedURL: deref(link.SanitizedURL), LinkedRepositoryID: deref(link.LinkedRepositoryID),
		RepositoryURL: deref(link.RepositoryURL), CommitSHA: deref(link.CommitSHA),
		BranchName: deref(link.BranchName), PullRequestURL: deref(link.PullRequestURL),
		LinkSource:     deref(link.LinkSource),
		URLFingerprint: graphmodel.TrackingFingerprint(deref(link.SanitizedURL), deref(link.URLFingerprint)),
	})
	return nil
}

// attachLinks sets every item's external links and linked repository ids in
// a deterministic order and returns how many links had no record.
func attachLinks(items []pgworkitem.WorkItem, links map[string][]pgworkitem.ExternalLink, keyAlias map[string]string) int {
	for alias, owner := range keyAlias {
		if extra, ok := links[alias]; ok {
			links[owner] = appendUniqueLinks(links[owner], extra...)
			delete(links, alias)
		}
	}
	for i := range items {
		owner := linkKey(items[i].Key)
		found := links[owner]
		delete(links, owner)
		sort.Slice(found, func(a, b int) bool { return externalLinkSortKey(found[a]) < externalLinkSortKey(found[b]) })
		items[i].ExternalLinks = found
		repos := make([]string, 0, len(found))
		for _, l := range found {
			if l.LinkedRepositoryID != "" {
				repos = append(repos, l.LinkedRepositoryID)
			}
		}
		items[i].LinkedRepositoryIDs = cleanSorted(repos)
	}
	orphans := 0
	for _, rest := range links {
		orphans += len(rest)
	}
	return orphans
}

// appendUniqueLinks appends each link not already in dst, so a retried
// work_item.external_link, or the same link reported by id and by key, is
// stored once.
func appendUniqueLinks(dst []pgworkitem.ExternalLink, links ...pgworkitem.ExternalLink) []pgworkitem.ExternalLink {
	for _, l := range links {
		if !slices.Contains(dst, l) {
			dst = append(dst, l)
		}
	}
	return dst
}

func linkKey(k pgworkitem.Key) string      { return "id\x00" + k.Provider + "\x00" + k.ProviderWorkItemID }
func aliasKey(provider, key string) string { return "key\x00" + provider + "\x00" + key }
func externalLinkSortKey(l pgworkitem.ExternalLink) string {
	return strings.Join([]string{
		l.LinkedRepositoryID, l.SanitizedURL, l.PullRequestURL, l.CommitSHA, l.BranchName, l.Relationship, l.Title,
		// The remaining fields make the order total, so links that differ
		// only here still sort the same way on every replay.
		l.ApplicationName, l.ApplicationType, l.RepositoryURL, l.LinkSource,
	}, "\x00")
}

func issueLinks(in []workitemv1.WorkItemIssueLink) []pgworkitem.IssueLink {
	out := make([]pgworkitem.IssueLink, 0, len(in))
	for _, l := range in {
		out = append(out, pgworkitem.IssueLink{
			LinkType: deref(l.LinkType), Direction: deref(l.Direction),
			TargetWorkItemKey: deref(l.TargetWorkItemKey), TargetSummary: deref(l.TargetSummary),
		})
	}
	sort.SliceStable(out, func(a, b int) bool {
		return out[a].TargetWorkItemKey+"\x00"+out[a].LinkType+"\x00"+out[a].Direction <
			out[b].TargetWorkItemKey+"\x00"+out[b].LinkType+"\x00"+out[b].Direction
	})
	return out
}

// cleanSorted trims, drops blanks, deduplicates, and sorts values so array
// columns compare equal across replays.
func cleanSorted(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

// timestampError marks an optional timestamp the payload carries but that is
// not RFC 3339; the fact is quarantined rather than stored with a silently
// dropped time.
type timestampError struct{ field string }

func (e timestampError) Error() string {
	return fmt.Sprintf("payload field %q is not an RFC 3339 timestamp", e.field)
}

func parseOptionalTime(kind, field string, value *string) (*time.Time, error) {
	raw := deref(value)
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return nil, factdecode.NewFactDecodeError(kind, &factschema.DecodeError{
			FactKind:       kind,
			Classification: factschema.ClassificationInputInvalid,
			Field:          field,
			Err:            timestampError{field: field},
		})
	}
	utc := parsed.UTC()
	return &utc, nil
}
