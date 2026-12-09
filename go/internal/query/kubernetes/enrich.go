// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// LiveEnrichmentMaxObjects bounds the live objects one enrichment section
// carries. The full set stays reachable through GET
// /api/v0/kubernetes/resources?repo_id=.
const LiveEnrichmentMaxObjects = 25

// LiveSectionStatus says why a live Kubernetes enrichment section holds the
// objects it holds.
type LiveSectionStatus string

// Live enrichment section states.
const (
	// LiveSectionAttached means the graph binding resolved and the bound live
	// objects visible to the caller are attached (possibly zero after the
	// scope grant).
	LiveSectionAttached LiveSectionStatus = "attached"
	// LiveSectionNoBinding means no GitOps application deploys from the
	// repository, so no live objects are bound to it.
	LiveSectionNoBinding LiveSectionStatus = "no_binding"
	// LiveSectionNotGranted means a scoped caller has no grants, or its grant
	// does not include the repository; nothing was read.
	LiveSectionNotGranted LiveSectionStatus = "not_granted"
	// LiveSectionUnavailable means the live object store or the graph binder
	// is not wired in this runtime.
	LiveSectionUnavailable LiveSectionStatus = "unavailable"
	// LiveSectionReadFailed means the binding or the live object lookup
	// failed; the caller keeps serving its own answer.
	LiveSectionReadFailed LiveSectionStatus = "read_failed"
)

// LiveSectionSource names the read model a live section comes from.
const LiveSectionSource = "kubernetes_live_objects_current"

// LiveSection is the bounded live Kubernetes block a repository-, service-, or
// resource-shaped answer attaches. Objects is never nil.
type LiveSection struct {
	Status  LiveSectionStatus `json:"status"`
	Source  string            `json:"source"`
	Objects []ResourceRow     `json:"objects"`
	Count   int               `json:"count"`
	Limit   int               `json:"limit"`
	// Truncated reports more bound, granted live objects than Limit.
	Truncated bool `json:"truncated"`
	// BindingTruncated reports that the graph binding itself hit
	// RepoBindingMaxObjects, so objects past that bound were never looked up.
	BindingTruncated bool `json:"binding_truncated"`
}

// Map returns the section as a JSON-ready map for map-shaped payloads.
func (s LiveSection) Map() map[string]any {
	return map[string]any{
		"status":            string(s.Status),
		"source":            s.Source,
		"objects":           s.Objects,
		"count":             s.Count,
		"limit":             s.Limit,
		"truncated":         s.Truncated,
		"binding_truncated": s.BindingTruncated,
	}
}

func newLiveSection(status LiveSectionStatus) LiveSection {
	return LiveSection{Status: status, Source: LiveSectionSource, Objects: []ResourceRow{}, Limit: LiveEnrichmentMaxObjects}
}

// LiveEnricher attaches the live Kubernetes objects a repository deploys to
// another answer. It costs one graph binding read and at most one keyed
// Postgres lookup per call. The zero value reports LiveSectionUnavailable.
type LiveEnricher struct {
	Store  LiveObjectStore
	Binder RepoLiveObjectBinder
	// TargetBinder serves ForGraphTarget; nil reports LiveSectionUnavailable
	// there.
	TargetBinder TargetLiveObjectBinder
}

// NewLiveEnricher builds the enricher over the guarded live object reader and
// the graph binding readers. A nil graph leaves both binders nil, which
// reports LiveSectionUnavailable rather than failing the parent answer.
func NewLiveEnricher(reader db.Queryer, graph querycontract.GraphQuery) LiveEnricher {
	var enricher LiveEnricher
	if reader != nil {
		enricher.Store = NewPostgresLiveObjectStoreWithReadStore(reader)
	}
	if graph != nil {
		g := GraphTopologyReader{Graph: graph}
		enricher.Binder, enricher.TargetBinder = g, g
	}
	return enricher
}

// ForRepository returns the live objects bound to repoID and visible under
// grant. A non-nil error comes with a LiveSectionReadFailed section; callers
// record the error and keep serving their own answer.
func (e LiveEnricher) ForRepository(ctx context.Context, repoID string, grant ResourceGrant) (LiveSection, error) {
	if e.Store == nil || e.Binder == nil {
		return newLiveSection(LiveSectionUnavailable), nil
	}
	if grant.empty() {
		return newLiveSection(LiveSectionNotGranted), nil
	}
	binding, err := e.Binder.BindRepoLiveObjects(ctx, repoID, grant, RepoBindingMaxObjects)
	if err != nil {
		return newLiveSection(LiveSectionReadFailed), fmt.Errorf("bind live kubernetes objects for repository: %w", err)
	}
	return e.lookupBound(ctx, binding, grant)
}

// lookupBound reads the granted live rows for a resolved binding.
func (e LiveEnricher) lookupBound(ctx context.Context, binding RepoBinding, grant ResourceGrant) (LiveSection, error) {
	if binding.NotGranted {
		return newLiveSection(LiveSectionNotGranted), nil
	}
	if len(binding.Keys) == 0 {
		return newLiveSection(LiveSectionNoBinding), nil
	}
	rows, err := e.Store.LookupLiveObjects(ctx, LiveObjectLookup{
		Keys: binding.Keys, Grant: grant, Limit: LiveEnrichmentMaxObjects + 1,
	})
	if err != nil {
		section := newLiveSection(LiveSectionReadFailed)
		section.BindingTruncated = binding.Truncated
		return section, fmt.Errorf("lookup bound live kubernetes objects: %w", err)
	}
	section := newLiveSection(LiveSectionAttached)
	section.BindingTruncated = binding.Truncated
	if len(rows) > LiveEnrichmentMaxObjects {
		rows = rows[:LiveEnrichmentMaxObjects]
		section.Truncated = true
	}
	if rows != nil {
		section.Objects = rows
	}
	section.Count = len(section.Objects)
	return section, nil
}

// GrantFromAccess maps the caller's repository access filter onto the live
// object scope grant. A scoped caller with no grants maps to an empty grant.
func GrantFromAccess(access querycontract.RepositoryAccessFilter) ResourceGrant {
	if access.Empty() {
		return ResourceGrant{}
	}
	return ResourceGrant{
		AllScopes:            !access.Scoped(),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
	}
}
