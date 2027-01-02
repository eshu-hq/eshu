// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	pgrulepack "github.com/eshu-hq/eshu/go/internal/storage/postgres/rulepack"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type rulePackRegistryStore interface {
	List(context.Context) ([]pgrulepack.Record, error)
	UpsertActive(context.Context, pgrulepack.Record) error
	MarkRetired(context.Context, string, time.Time) error
	ListActiveScopes(context.Context) ([]pgrulepack.ActiveScope, error)
	ListActiveScopesForFactKinds(context.Context, []string) ([]pgrulepack.ActiveScope, error)
}

type rulePackReconcileQueue interface {
	ReplayDomain(context.Context, string, string, reducercontract.Domain, telemetry.RequeueReason) (bool, error)
	Enqueue(context.Context, []projectorcontract.ReducerIntent[reducercontract.Domain]) (projectorcontract.IntentResult, error)
}

type rulePackEdgeRetracter interface {
	RetractEdges(context.Context, generic.EdgeRetractSpec) error
}

type rulePackNodePropertyRetracter interface {
	RetractNodeProperties(context.Context, generic.NodePropertyRetractSpec) error
}

type rulePackNodeRetracter interface {
	RetractNodesByScope(context.Context, generic.NodeRetractSpec) error
}

type rulePackRetracter struct {
	Edges      rulePackEdgeRetracter
	Properties rulePackNodePropertyRetracter
	Nodes      rulePackNodeRetracter
}

type rulePackReconcileSummary struct {
	Added     int
	Changed   int
	Retired   int
	Reopened  int
	Enqueued  int
	Retracted int
}

func reconcileStartupRulePacks(
	ctx context.Context,
	database db.ExecQueryer,
	packs []rulepack.CompiledPack,
	claimDomains []reducercontract.Domain,
	workQueue reducerqueue.ReducerQueue,
	graphWriters appgraph.CanonicalWriters,
	clk clock.Clock,
	logger *slog.Logger,
) error {
	if database == nil {
		return nil
	}
	_, err := reconcileRulePackRegistry(
		ctx,
		packs,
		claimDomains,
		pgrulepack.NewStore(database),
		workQueue,
		rulePackRetracter{
			Edges:      graphWriters.GenericEdge,
			Properties: graphWriters.GenericNodeProperty,
			Nodes:      graphWriters.GenericNode,
		},
		clk.Now().UTC(),
		logger,
	)
	if err != nil {
		return fmt.Errorf("reconcile rule pack registry: %w", err)
	}
	return nil
}

// reconcileRulePackRegistry diffs compiled rule packs against Postgres
// rule_pack_registry at reducer startup:
//   - when claimDomains is non-empty, only packs whose domain is claimed by
//     this reducer instance are reconciled, reprojected, or retired;
//   - unchanged active packs are a no-op;
//   - added, re-activated, or digest-changed packs upsert active and reopen
//     succeeded work items (or enqueue missing work items) only across active
//     scopes that have matching input facts;
//   - metadata-only changes upsert active without reopening scopes;
//   - removed active packs retract Neo4j outputs across all active scopes in
//     strict edge -> node_properties -> node (OrphanOnly) order before
//     MarkRetired.
//
// Any retraction failure fails closed and leaves the pack active in Postgres so
// the next startup retries retraction cleanly.
func reconcileRulePackRegistry(
	ctx context.Context,
	packs []rulepack.CompiledPack,
	claimDomains []reducercontract.Domain,
	store rulePackRegistryStore,
	queue rulePackReconcileQueue,
	retracter rulePackRetracter,
	now time.Time,
	logger *slog.Logger,
) (rulePackReconcileSummary, error) {
	if store == nil {
		return rulePackReconcileSummary{}, fmt.Errorf("rule pack registry store is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	domainClaimed := claimedDomainFilter(claimDomains)

	existingList, err := store.List(ctx)
	if err != nil {
		return rulePackReconcileSummary{}, fmt.Errorf("list rule pack registry: %w", err)
	}
	existingByName := make(map[string]pgrulepack.Record, len(existingList))
	for _, rec := range existingList {
		existingByName[rec.Name] = rec
	}

	scopesByKindsKey := make(map[string][]pgrulepack.ActiveScope)
	loadActiveScopesForKinds := func(factKinds []string) ([]pgrulepack.ActiveScope, error) {
		if len(factKinds) == 0 {
			return nil, nil
		}
		cacheKey := strings.Join(factKinds, "\x00")
		if cached, ok := scopesByKindsKey[cacheKey]; ok {
			return cached, nil
		}
		scopes, loadErr := store.ListActiveScopesForFactKinds(ctx, factKinds)
		if loadErr != nil {
			return nil, fmt.Errorf("list active scopes for rule pack fact kinds: %w", loadErr)
		}
		scopesByKindsKey[cacheKey] = scopes
		return scopes, nil
	}

	orderedPacks := filterAndSortRulePacks(packs, domainClaimed)

	var summary rulePackReconcileSummary
	compiledNames := make(map[string]struct{}, len(orderedPacks))

	for _, cp := range orderedPacks {
		desired := compiledPackToRegistryRecord(cp, now)
		compiledNames[desired.Name] = struct{}{}

		prev, exists := existingByName[desired.Name]
		if exists && registryRecordMatches(prev, desired) {
			continue
		}

		if err := store.UpsertActive(ctx, desired); err != nil {
			return summary, fmt.Errorf("upsert active rule pack %q: %w", desired.Name, err)
		}
		if !exists {
			summary.Added++
		} else {
			summary.Changed++
		}

		needsReproject := !exists || prev.Status != pgrulepack.StatusActive || prev.PackDigest != desired.PackDigest
		if !needsReproject {
			continue
		}
		inputKinds := packInputFactKinds(cp)
		reopened, enqueued, err := reprojectRulePackForActiveScopes(ctx, cp, desired.Name, queue, func() ([]pgrulepack.ActiveScope, error) {
			return loadActiveScopesForKinds(inputKinds)
		})
		if err != nil {
			return summary, err
		}
		summary.Reopened += reopened
		summary.Enqueued += enqueued
	}

	retired, retracted, err := retireRemovedRulePacks(ctx, existingList, compiledNames, domainClaimed, store, retracter, now)
	summary.Retired += retired
	summary.Retracted += retracted
	if err != nil {
		return summary, err
	}

	if logger != nil {
		logger.InfoContext(
			ctx,
			"rule_pack_registry_reconciled",
			slog.Int("compiled_packs", len(orderedPacks)),
			slog.Int("added", summary.Added),
			slog.Int("changed", summary.Changed),
			slog.Int("retired", summary.Retired),
			slog.Int("reopened", summary.Reopened),
			slog.Int("enqueued", summary.Enqueued),
			slog.Int("retracted", summary.Retracted),
		)
	}
	return summary, nil
}

func claimedDomainFilter(claimDomains []reducercontract.Domain) func(string) bool {
	claimedSet := make(map[string]struct{}, len(claimDomains))
	for _, d := range claimDomains {
		if domain := strings.TrimSpace(string(d)); domain != "" {
			claimedSet[domain] = struct{}{}
		}
	}
	return func(domain string) bool {
		if len(claimedSet) == 0 {
			return true
		}
		_, ok := claimedSet[strings.TrimSpace(domain)]
		return ok
	}
}

func filterAndSortRulePacks(packs []rulepack.CompiledPack, domainClaimed func(string) bool) []rulepack.CompiledPack {
	ordered := make([]rulepack.CompiledPack, 0, len(packs))
	for _, cp := range packs {
		if domainClaimed(string(cp.Domain)) {
			ordered = append(ordered, cp)
		}
	}
	slices.SortFunc(ordered, func(a, b rulepack.CompiledPack) int {
		return cmp.Compare(a.Pack.Metadata.Name, b.Pack.Metadata.Name)
	})
	return ordered
}

func retireRemovedRulePacks(
	ctx context.Context,
	existingList []pgrulepack.Record,
	compiledNames map[string]struct{},
	domainClaimed func(string) bool,
	store rulePackRegistryStore,
	retracter rulePackRetracter,
	now time.Time,
) (retiredCount, retractedCount int, err error) {
	var (
		activeScopesLoaded bool
		activeScopes       []pgrulepack.ActiveScope
	)
	loadActiveScopes := func() ([]pgrulepack.ActiveScope, error) {
		if activeScopesLoaded {
			return activeScopes, nil
		}
		scopes, loadErr := store.ListActiveScopes(ctx)
		if loadErr != nil {
			return nil, fmt.Errorf("list active scopes for rule pack reconcile: %w", loadErr)
		}
		activeScopes = scopes
		activeScopesLoaded = true
		return activeScopes, nil
	}

	for _, prev := range existingList {
		if prev.Status != pgrulepack.StatusActive || !domainClaimed(prev.Domain) {
			continue
		}
		if _, present := compiledNames[prev.Name]; present {
			continue
		}
		scopes, loadErr := loadActiveScopes()
		if loadErr != nil {
			return retiredCount, retractedCount, loadErr
		}
		if len(scopes) > 0 {
			retracted, retractErr := retractRemovedRulePack(ctx, prev, uniqueScopeIDs(scopes), retracter)
			if retractErr != nil {
				return retiredCount, retractedCount, retractErr
			}
			retractedCount += retracted
		}
		if markErr := store.MarkRetired(ctx, prev.Name, now); markErr != nil {
			return retiredCount, retractedCount, fmt.Errorf("mark removed rule pack %q retired: %w", prev.Name, markErr)
		}
		retiredCount++
	}
	return retiredCount, retractedCount, nil
}

func reprojectRulePackForActiveScopes(
	ctx context.Context,
	cp rulepack.CompiledPack,
	packName string,
	queue rulePackReconcileQueue,
	loadActiveScopes func() ([]pgrulepack.ActiveScope, error),
) (reopenedCount, enqueuedCount int, err error) {
	if queue == nil {
		return 0, 0, fmt.Errorf("reconcile rule pack %q: reducer queue is required", packName)
	}
	scopes, err := loadActiveScopes()
	if err != nil {
		return 0, 0, err
	}
	for _, scope := range scopes {
		reopened, replayErr := queue.ReplayDomain(
			ctx,
			scope.ScopeID,
			scope.ActiveGenerationID,
			cp.Domain,
			telemetry.RequeueReasonMaintenanceReopen,
		)
		if replayErr != nil {
			return reopenedCount, enqueuedCount, fmt.Errorf("replay rule pack %q domain %s for scope %s: %w", packName, cp.Domain, scope.ScopeID, replayErr)
		}
		if reopened {
			reopenedCount++
			continue
		}
		res, enqueueErr := queue.Enqueue(ctx, []projectorcontract.ReducerIntent[reducercontract.Domain]{
			{
				ScopeID:      scope.ScopeID,
				GenerationID: scope.ActiveGenerationID,
				Domain:       cp.Domain,
				EntityKey:    fmt.Sprintf("%s:%s", cp.Domain, scope.ScopeID),
				Reason:       "rule_pack_registry_reconcile",
				SourceSystem: "rule_pack_registry",
			},
		})
		if enqueueErr != nil {
			return reopenedCount, enqueuedCount, fmt.Errorf("enqueue rule pack %q domain %s for scope %s: %w", packName, cp.Domain, scope.ScopeID, enqueueErr)
		}
		enqueuedCount += res.Count
	}
	return reopenedCount, enqueuedCount, nil
}

func retractRemovedRulePack(
	ctx context.Context,
	rec pgrulepack.Record,
	scopeIDs []string,
	retracter rulePackRetracter,
) (int, error) {
	if len(scopeIDs) == 0 {
		return 0, nil
	}
	granted := rec.GrantedOutputs.Normalized()
	adoptLegacy := rec.Source == pgrulepack.SourceEmbedded && granted.AdoptLegacyOwner
	retracted := 0

	// Strict retraction order: edge -> node_properties -> node (OrphanOnly).
	for _, edge := range granted.Edges {
		if retracter.Edges == nil {
			return retracted, fmt.Errorf("retract removed rule pack %q edge %s: generic edge writer is nil", rec.Name, edge.EdgeType)
		}
		if err := retracter.Edges.RetractEdges(ctx, generic.EdgeRetractSpec{
			SourceLabel:              edge.SourceLabel,
			TargetLabel:              edge.TargetLabel,
			EdgeTypes:                []string{edge.EdgeType},
			ScopeIDs:                 scopeIDs,
			EvidenceSource:           rec.EvidenceSource,
			RulePack:                 rec.Name,
			AdoptLegacyUnpackedOwner: adoptLegacy,
		}); err != nil {
			return retracted, fmt.Errorf("retract removed rule pack %q edge %s: %w", rec.Name, edge.EdgeType, err)
		}
		retracted++
	}

	for _, np := range granted.NodeProperties {
		if retracter.Properties == nil {
			return retracted, fmt.Errorf("retract removed rule pack %q node_properties %s: generic property writer is nil", rec.Name, np.Label)
		}
		if err := retracter.Properties.RetractNodeProperties(ctx, generic.NodePropertyRetractSpec{
			Label:                    np.Label,
			IdentityKey:              np.IdentityKey,
			Properties:               slices.Clone(np.Properties),
			ProvenancePrefix:         rec.ProvenancePrefix,
			ScopeIDs:                 scopeIDs,
			EvidenceSource:           rec.EvidenceSource,
			RulePack:                 rec.Name,
			AdoptLegacyUnpackedOwner: adoptLegacy,
		}); err != nil {
			return retracted, fmt.Errorf("retract removed rule pack %q node_properties %s: %w", rec.Name, np.Label, err)
		}
		retracted++
	}

	if granted.RetractNodes {
		for _, node := range granted.Nodes {
			if retracter.Nodes == nil {
				return retracted, fmt.Errorf("retract removed rule pack %q node %s: generic node writer is nil", rec.Name, node.Label)
			}
			if err := retracter.Nodes.RetractNodesByScope(ctx, generic.NodeRetractSpec{
				Label:                    node.Label,
				IdentityKeys:             slices.Clone(node.IdentityKeys),
				ScopeIDs:                 scopeIDs,
				EvidenceSource:           rec.EvidenceSource,
				RulePack:                 rec.Name,
				AdoptLegacyUnpackedOwner: adoptLegacy,
				OrphanOnly:               true,
			}); err != nil {
				return retracted, fmt.Errorf("retract removed rule pack %q node %s: %w", rec.Name, node.Label, err)
			}
			retracted++
		}
	}

	return retracted, nil
}

func compiledPackToRegistryRecord(cp rulepack.CompiledPack, now time.Time) pgrulepack.Record {
	return pgrulepack.Record{
		Name:             cp.Pack.Metadata.Name,
		Domain:           string(cp.Domain),
		Source:           string(cp.Source),
		Version:          cp.Pack.Metadata.Version,
		PackDigest:       cp.Digest,
		EvidenceSource:   cp.EvidenceSource,
		WorkerLane:       cp.WorkerLane,
		ProvenancePrefix: cp.ProvenancePrefix,
		GrantedOutputs:   buildGrantedOutputs(cp),
		PackMetadata:     buildPackMetadata(cp),
		Status:           pgrulepack.StatusActive,
		RegisteredAt:     now,
		UpdatedAt:        now,
	}
}

func buildGrantedOutputs(cp rulepack.CompiledPack) pgrulepack.GrantedOutputs {
	edgeSeen := make(map[string]struct{})
	edges := make([]pgrulepack.GrantedEdge, 0)

	type nodePropAgg struct {
		identityKey string
		identitySet map[string]struct{}
		props       map[string]struct{}
	}
	nodePropByLabel := make(map[string]*nodePropAgg)

	nodeSeen := make(map[string]struct{})
	nodes := make([]pgrulepack.GrantedNode, 0)

	for _, o := range cp.Pack.Outputs {
		switch o.Kind {
		case pack.OutputEdge:
			if _, ok := edgeSeen[o.Label]; ok {
				continue
			}
			edgeSeen[o.Label] = struct{}{}
			binding := cp.Edges[o.Label]
			edges = append(edges, pgrulepack.GrantedEdge{
				EdgeType:    o.Label,
				SourceLabel: binding.SourceLabel,
				TargetLabel: binding.TargetLabel,
			})
		case pack.OutputNodeProperties:
			idKeys := outputIdentityKeysForRegistry(o)
			agg, ok := nodePropByLabel[o.Label]
			if !ok {
				idSet := make(map[string]struct{}, len(idKeys))
				for _, k := range idKeys {
					idSet[k] = struct{}{}
				}
				agg = &nodePropAgg{
					identityKey: idKeys[0],
					identitySet: idSet,
					props:       make(map[string]struct{}),
				}
				nodePropByLabel[o.Label] = agg
			}
			for propName := range o.Properties {
				if _, isID := agg.identitySet[propName]; !isID {
					agg.props[propName] = struct{}{}
				}
			}
			for propName := range o.OptionalProperties {
				if _, isID := agg.identitySet[propName]; !isID {
					agg.props[propName] = struct{}{}
				}
			}
		case pack.OutputNode:
			if _, ok := nodeSeen[o.Label]; ok {
				continue
			}
			nodeSeen[o.Label] = struct{}{}
			nodes = append(nodes, pgrulepack.GrantedNode{
				Label:        o.Label,
				IdentityKeys: outputIdentityKeysForRegistry(o),
			})
		case pack.OutputFinding:
			// Findings are admission-only and write nothing to the graph.
		}
	}

	nodeProps := make([]pgrulepack.GrantedNodeProperty, 0, len(nodePropByLabel))
	for _, label := range slices.Sorted(maps.Keys(nodePropByLabel)) {
		agg := nodePropByLabel[label]
		nodeProps = append(nodeProps, pgrulepack.GrantedNodeProperty{
			Label:       label,
			IdentityKey: agg.identityKey,
			Properties:  slices.Sorted(maps.Keys(agg.props)),
		})
	}

	return pgrulepack.GrantedOutputs{
		Edges:            edges,
		NodeProperties:   nodeProps,
		Nodes:            nodes,
		RetractNodes:     cp.RetractNodes,
		AdoptLegacyOwner: cp.Source == rulepack.SourceEmbedded && cp.AdoptLegacyOwner,
	}.Normalized()
}

func buildPackMetadata(cp rulepack.CompiledPack) pgrulepack.PackMetadata {
	inputs := make([]pgrulepack.PackInputMetadata, 0, len(cp.Pack.Inputs))
	for _, in := range cp.Pack.Inputs {
		inputs = append(inputs, pgrulepack.PackInputMetadata{
			Name:          in.Name,
			FactKind:      in.FactKind,
			SchemaVersion: in.SchemaVersion,
			Scope:         string(in.Scope),
		})
	}
	rules := make([]pgrulepack.PackRuleMetadata, 0, len(cp.Pack.Rules))
	for _, r := range cp.Pack.Rules {
		rules = append(rules, pgrulepack.PackRuleMetadata{
			Name: r.Name,
			Kind: string(r.Kind),
		})
	}
	return pgrulepack.PackMetadata{
		Description:    strings.TrimSpace(cp.Pack.Metadata.Description),
		ReadinessPhase: string(cp.ReadinessPhase),
		Inputs:         inputs,
		Rules:          rules,
	}.Normalized()
}

func outputIdentityKeysForRegistry(o pack.Output) []string {
	if len(o.IdentityKeys) == 0 {
		return []string{"uid"}
	}
	return slices.Clone(o.IdentityKeys)
}

func registryRecordMatches(existing, desired pgrulepack.Record) bool {
	return existing.Status == pgrulepack.StatusActive &&
		existing.Name == desired.Name &&
		existing.Domain == desired.Domain &&
		existing.Source == desired.Source &&
		existing.Version == desired.Version &&
		existing.PackDigest == desired.PackDigest &&
		existing.EvidenceSource == desired.EvidenceSource &&
		existing.WorkerLane == desired.WorkerLane &&
		existing.ProvenancePrefix == desired.ProvenancePrefix &&
		existing.GrantedOutputs.Equal(desired.GrantedOutputs) &&
		existing.PackMetadata.Equal(desired.PackMetadata)
}

func uniqueScopeIDs(scopes []pgrulepack.ActiveScope) []string {
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		id := strings.TrimSpace(s.ScopeID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func packInputFactKinds(cp rulepack.CompiledPack) []string {
	seen := make(map[string]struct{}, len(cp.Pack.Inputs))
	out := make([]string, 0, len(cp.Pack.Inputs))
	for _, in := range cp.Pack.Inputs {
		kind := strings.TrimSpace(in.FactKind)
		if kind == "" {
			continue
		}
		if _, dup := seen[kind]; dup {
			continue
		}
		seen[kind] = struct{}{}
		out = append(out, kind)
	}
	slices.Sort(out)
	return out
}
