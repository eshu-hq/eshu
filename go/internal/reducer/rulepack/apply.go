// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// groupKey batches admitted intents that share one writer spec and one truth
// level (the generic writers stamp one truth level per batch).
type groupKey struct {
	kind  evaluator.IntentKind
	label string
	truth pack.TruthLevel
}

// genericTruth maps the pack scale onto the generic writers' three levels.
// The pack never emits exact (CoreTruthCeiling is derived).
func genericTruth(l pack.TruthLevel) generic.TruthLevel {
	switch l {
	case pack.TruthLevelExact:
		return generic.TruthLevelExact
	case pack.TruthLevelDerived:
		return generic.TruthLevelDerived
	default:
		return generic.TruthLevelHeuristic
	}
}

func (h Handler) provenance(intent reducercontract.Intent, truth pack.TruthLevel) generic.Provenance {
	return generic.Provenance{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, EvidenceSource: h.Pack.EvidenceSource,
		TruthLevel: genericTruth(truth), RulePack: h.Pack.Pack.Metadata.Name, RulePackVersion: h.Pack.Pack.Metadata.Version,
	}
}

// outputProps returns the sorted union of property names the pack declares for
// every output of kind and label, minus the output's identity keys. Identity
// keys are row keys the writers MATCH on; a writer rejects one listed as a
// property, and a retract would REMOVE it from the node.
func (h Handler) outputProps(kind pack.OutputKind, label string) []string {
	set := map[string]struct{}{}
	for _, o := range h.Pack.Pack.Outputs {
		if o.Kind == kind && o.Label == label {
			for name := range o.Properties {
				set[name] = struct{}{}
			}
			for name := range o.OptionalProperties {
				set[name] = struct{}{}
			}
		}
	}
	var keys []string
	if kind != pack.OutputEdge {
		keys = h.outputIdentityKeys(kind, label)
	}
	return slices.DeleteFunc(slices.Sorted(maps.Keys(set)), func(p string) bool { return slices.Contains(keys, p) })
}

func (h Handler) outputIdentityKeys(kind pack.OutputKind, label string) []string {
	for _, o := range h.Pack.Pack.Outputs {
		if o.Kind == kind && o.Label == label {
			return identityKeys(o)
		}
	}
	return []string{"uid"}
}

func (h Handler) outputEdgeIdentityKeys(label string) []string {
	for _, o := range h.Pack.Pack.Outputs {
		if o.Kind == pack.OutputEdge && o.Label == label {
			return o.EdgeIdentityKeys
		}
	}
	return nil
}

func retractKindOrder(k pack.OutputKind) int {
	switch k {
	case pack.OutputEdge:
		return 0
	case pack.OutputNodeProperties:
		return 1
	case pack.OutputNode:
		return 2
	default:
		return 3
	}
}

func writeKindOrder(k evaluator.IntentKind) int {
	switch k {
	case evaluator.IntentNode:
		return 0
	case evaluator.IntentNodeProperties:
		return 1
	default:
		return 2
	}
}

// retract removes this pack's earlier outputs for the scope before the write,
// fenced by scope (or repository/path when delta_retraction is configured),
// evidence source, and rule_pack so foreign writers and other packs are
// untouched. Edges retract before node_properties and nodes so a pack that
// owns both never deletes a node before its edges. node_properties retracts
// under the mandatory prefix, so a node's primary provenance is never erased.
// It runs even when this generation admits nothing, which is how stale outputs
// disappear.
func (h Handler) adoptLegacyOwner() bool {
	return h.Pack.Source == SourceEmbedded && h.Pack.AdoptLegacyOwner
}

func (h Handler) adoptUnownedStub(label string) bool {
	return h.adoptLegacyOwner() && slices.Contains(h.Pack.AdoptUnownedStubLabels, label)
}

func (h Handler) retract(ctx context.Context, intent reducercontract.Intent, deltaScope repoDeltaScope) error {
	scopes := []string{intent.ScopeID}
	name := h.Pack.Pack.Metadata.Name
	adoptLegacy := h.adoptLegacyOwner()
	ordered := slices.Clone(h.Pack.Pack.Outputs)
	slices.SortStableFunc(ordered, func(a, b pack.Output) int {
		return retractKindOrder(a.Kind) - retractKindOrder(b.Kind)
	})
	useDelta := h.Pack.DeltaRetraction != nil && (len(deltaScope.wholeRepos) > 0 || len(deltaScope.deltaRepos) > 0)
	done := map[string]struct{}{}
	for _, o := range ordered {
		id := string(o.Kind) + "\x00" + o.Label
		if _, ok := done[id]; ok {
			continue
		}
		done[id] = struct{}{}
		var err error
		// retract_nodes: false keeps shared identity nodes (CidrBlock,
		// PrefixList, SecurityGroupRule) that another scope may still reference.
		if o.Kind == pack.OutputNode && !h.Pack.RetractNodes {
			continue
		}
		if useDelta {
			err = h.retractDeltaOutput(ctx, intent, o, deltaScope, adoptLegacy)
		} else {
			err = h.retractScopeOutput(ctx, intent, o, scopes, adoptLegacy)
		}
		if err != nil {
			return fmt.Errorf("retract rule pack %s %s outputs: %w", name, o.Kind, err)
		}
		// One retract operation per output definition, not per row removed.
		h.recordOutput(ctx, "retracted", string(o.Kind), 1)
	}
	return nil
}

func (h Handler) retractScopeOutput(ctx context.Context, intent reducercontract.Intent, o pack.Output, scopes []string, adoptLegacy bool) error {
	name := h.Pack.Pack.Metadata.Name
	switch o.Kind {
	case pack.OutputNode:
		if h.Nodes == nil {
			return fmt.Errorf("rule pack domain %s writes nodes but has no node writer", h.Pack.Domain)
		}
		return h.Nodes.RetractNodesByScope(ctx, generic.NodeRetractSpec{
			Label: o.Label, IdentityKeys: identityKeys(o), ScopeIDs: scopes,
			EvidenceSource: h.Pack.EvidenceSource, RulePack: name, GenerationID: intent.GenerationID,
			AdoptLegacyUnpackedOwner: adoptLegacy,
			// Edges retract first; OrphanOnly ensures a shared node still
			// referenced by another scope or writer is never DETACH DELETEd.
			OrphanOnly: true,
		})
	case pack.OutputEdge:
		if h.Edges == nil {
			return fmt.Errorf("rule pack domain %s writes edges but has no edge writer", h.Pack.Domain)
		}
		b := h.Pack.Edges[o.Label]
		return h.Edges.RetractEdges(ctx, generic.EdgeRetractSpec{
			SourceLabel: b.SourceLabel, TargetLabel: b.TargetLabel, EdgeTypes: []string{o.Label},
			ScopeIDs: scopes, EvidenceSource: h.Pack.EvidenceSource, RulePack: name, GenerationID: intent.GenerationID,
			AdoptLegacyUnpackedOwner: adoptLegacy,
		})
	case pack.OutputNodeProperties:
		if h.Properties == nil {
			return fmt.Errorf("rule pack domain %s writes node properties but has no property writer", h.Pack.Domain)
		}
		return h.Properties.RetractNodeProperties(ctx, generic.NodePropertyRetractSpec{
			Label: o.Label, IdentityKey: identityKeys(o)[0], Properties: h.outputProps(o.Kind, o.Label),
			ProvenancePrefix: h.Pack.ProvenancePrefix, ScopeIDs: scopes, EvidenceSource: h.Pack.EvidenceSource,
			RulePack: name, GenerationID: intent.GenerationID, AdoptLegacyUnpackedOwner: adoptLegacy,
		})
	default:
		return nil
	}
}

func (h Handler) retractDeltaOutput(ctx context.Context, intent reducercontract.Intent, o pack.Output, deltaScope repoDeltaScope, adoptLegacy bool) error {
	dr := h.Pack.DeltaRetraction
	name := h.Pack.Pack.Metadata.Name
	switch dr.Mode {
	case DeltaRetractionRepoPathFenced:
		wholeRepos := deltaScope.wholeRepoIDs()
		switch o.Kind {
		case pack.OutputEdge:
			if h.Edges == nil {
				return fmt.Errorf("rule pack domain %s writes edges but has no edge writer", h.Pack.Domain)
			}
			repoEdges, ok := h.Edges.(RepoEdgeRetracter)
			if !ok {
				return fmt.Errorf("rule pack domain %s uses delta_retraction but edge writer does not support repo retracts", h.Pack.Domain)
			}
			b := h.Pack.Edges[o.Label]
			srcKeys := b.SourceIdentityKeys()
			if len(srcKeys) != 1 {
				return fmt.Errorf("rule pack domain %s delta_retraction requires a single source identity key on edge %q", h.Pack.Domain, o.Label)
			}
			spec := generic.EdgeRepoRetractSpec{
				SourceLabel: b.SourceLabel, SourceIdentityKey: srcKeys[0],
				TargetLabel: b.TargetLabel, TargetPathProperty: dr.PathProperty,
				EdgeTypes: []string{o.Label}, EvidenceSource: h.Pack.EvidenceSource,
				RulePack: name, AdoptLegacyUnpackedOwner: adoptLegacy, GenerationID: intent.GenerationID,
			}
			if err := repoEdges.RetractEdgesByRepoIDs(ctx, spec, wholeRepos); err != nil {
				return err
			}
			return repoEdges.RetractEdgesByTargetRepoPaths(ctx, spec, deltaScope.deltaPaths)
		case pack.OutputNode:
			if h.Nodes == nil {
				return fmt.Errorf("rule pack domain %s writes nodes but has no node writer", h.Pack.Domain)
			}
			repoNodes, ok := h.Nodes.(RepoNodeRetracter)
			if !ok {
				return fmt.Errorf("rule pack domain %s uses delta_retraction but node writer does not support repo retracts", h.Pack.Domain)
			}
			spec := generic.NodeRepoRetractSpec{
				Label: o.Label, RepoProperty: dr.RepoProperty, PathProperty: dr.PathProperty,
				EvidenceSource: h.Pack.EvidenceSource, RulePack: name,
				AdoptLegacyUnpackedOwner: adoptLegacy, OrphanOnly: true, GenerationID: intent.GenerationID,
			}
			if err := repoNodes.RetractNodesByRepoIDs(ctx, spec, wholeRepos); err != nil {
				return err
			}
			return repoNodes.RetractNodesByRepoPaths(ctx, spec, deltaScope.deltaPaths)
		default:
			return h.retractScopeOutput(ctx, intent, o, []string{intent.ScopeID}, adoptLegacy)
		}
	case DeltaRetractionCandidatePathsWholeRepo:
		repoIDs := deltaScope.candidateTouchedRepoIDs(dr.CandidatePaths)
		if len(repoIDs) == 0 {
			return nil
		}
		switch o.Kind {
		case pack.OutputEdge:
			if h.Edges == nil {
				return fmt.Errorf("rule pack domain %s writes edges but has no edge writer", h.Pack.Domain)
			}
			repoEdges, ok := h.Edges.(RepoEdgeRetracter)
			if !ok {
				return fmt.Errorf("rule pack domain %s uses delta_retraction but edge writer does not support repo retracts", h.Pack.Domain)
			}
			b := h.Pack.Edges[o.Label]
			srcKeys := b.SourceIdentityKeys()
			if len(srcKeys) != 1 {
				return fmt.Errorf("rule pack domain %s delta_retraction requires a single source identity key on edge %q", h.Pack.Domain, o.Label)
			}
			return repoEdges.RetractEdgesByRepoIDs(ctx, generic.EdgeRepoRetractSpec{
				SourceLabel: b.SourceLabel, SourceIdentityKey: srcKeys[0],
				TargetLabel: b.TargetLabel, EdgeTypes: []string{o.Label},
				EvidenceSource: h.Pack.EvidenceSource, RulePack: name,
				AdoptLegacyUnpackedOwner: adoptLegacy, GenerationID: intent.GenerationID,
			}, repoIDs)
		case pack.OutputNode:
			return h.retractScopeOutput(ctx, intent, o, []string{intent.ScopeID}, adoptLegacy)
		default:
			return h.retractScopeOutput(ctx, intent, o, []string{intent.ScopeID}, adoptLegacy)
		}
	default:
		return fmt.Errorf("unsupported delta_retraction mode %q", dr.Mode)
	}
}

// write applies admitted node, edge, and node_properties intents through the
// generic writers and returns how many rows the graph wrote, how many node rows
// a foreign-owned node suppressed, and how many node_properties rows matched no
// node. Non-admitted decisions and finding intents never reach the graph.
func (h Handler) write(ctx context.Context, intent reducercontract.Intent, res evaluator.Result) (written, suppressed, unmatched int, err error) {
	groups := map[groupKey][]evaluator.Intent{}
	for _, in := range res.Intents {
		if in.State != model.CandidateStateAdmitted {
			continue
		}
		switch in.Kind {
		case evaluator.IntentNode, evaluator.IntentEdge, evaluator.IntentNodeProperties:
			k := groupKey{in.Kind, in.Label, in.TruthLevel}
			groups[k] = append(groups[k], in)
		case evaluator.IntentFinding, evaluator.IntentAdmissionDecision:
			// Findings and admission records are admission-only.
		}
	}
	keys := slices.SortedFunc(maps.Keys(groups), func(a, b groupKey) int {
		return cmp.Or(
			cmp.Compare(writeKindOrder(a.kind), writeKindOrder(b.kind)),
			cmp.Compare(a.label, b.label),
			cmp.Compare(a.truth, b.truth),
		)
	})
	for _, k := range keys {
		batch := groups[k]
		n, err := h.writeGroup(ctx, intent, k, batch)
		if err != nil {
			return written, suppressed, unmatched, fmt.Errorf("write rule pack %s %s %s outputs: %w", h.Pack.Pack.Metadata.Name, k.kind, k.label, err)
		}
		skipped := max(int64(len(batch))-n, 0)
		written += int(n)
		h.recordOutput(ctx, "written", string(k.kind), n)
		if skipped == 0 {
			continue
		}
		if k.kind == evaluator.IntentNodeProperties {
			unmatched += int(skipped)
			h.recordOutput(ctx, "unmatched_target", string(k.kind), skipped)
			h.logger().WarnContext(ctx, "rule pack node property writes unmatched: no node matched the identity, so nothing was written",
				slog.String("domain", string(h.Pack.Domain)),
				slog.String("rule_pack", h.Pack.Pack.Metadata.Name),
				slog.String("label", k.label),
				slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
				slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
				slog.Int("submitted", len(batch)), slog.Int64("unmatched_target", skipped))
			continue
		}
		suppressed += int(skipped)
		h.recordOutput(ctx, "suppressed_foreign_owner", string(k.kind), skipped)
		h.logger().WarnContext(ctx, "rule pack node writes suppressed: node owned by another writer kept its properties and provenance",
			slog.String("domain", string(h.Pack.Domain)),
			slog.String("rule_pack", h.Pack.Pack.Metadata.Name),
			slog.String("label", k.label),
			slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
			slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			slog.Int("submitted", len(batch)), slog.Int64("suppressed_foreign_owner", skipped))
	}
	return written, suppressed, unmatched, nil
}

// writeGroup writes one batch and returns how many rows the graph wrote. Node
// writes can write fewer than the batch (PreserveForeignOwner) and property
// writes can match fewer nodes than rows. Edge writes are owner-fenced
// (PreserveForeignOwner, optionally PreserveForeignTargetOwner), so a
// foreign-owned edge or target is left untouched. With require_edge_endpoints
// they run through WriteEdgesCounted and report the matched endpoint pairs,
// deferring with NodesNotReadyError when any endpoint is missing; otherwise
// they report the whole batch.
func (h Handler) writeGroup(ctx context.Context, intent reducercontract.Intent, k groupKey, batch []evaluator.Intent) (int64, error) {
	prov := h.provenance(intent, k.truth)
	switch k.kind {
	case evaluator.IntentNode:
		if h.Nodes == nil {
			return 0, fmt.Errorf("no node writer")
		}
		keys := h.outputIdentityKeys(pack.OutputNode, k.label)
		rows, err := nodeRows(batch, keys, h.Pack.PropertyTypes)
		if err != nil {
			return 0, err
		}
		return h.Nodes.WriteNodesCounted(ctx, generic.NodeWriteSpec{
			Label: k.label, IdentityKeys: keys, Properties: h.outputProps(pack.OutputNode, k.label),
			// A node another writer owns keeps its properties and provenance;
			// only embedded packs that explicitly opt in adopt legacy unpacked
			// nodes (and bare-NULL stubs only for opted-in allow-listed labels).
			PreserveForeignOwner:     true,
			AdoptLegacyUnpackedOwner: h.adoptLegacyOwner(),
			AdoptUnownedStubOwner:    h.adoptUnownedStub(k.label),
		}, rows, prov)
	case evaluator.IntentNodeProperties:
		if h.Properties == nil {
			return 0, fmt.Errorf("no property writer")
		}
		keys := h.outputIdentityKeys(pack.OutputNodeProperties, k.label)
		rows, err := nodeRows(batch, keys, h.Pack.PropertyTypes)
		if err != nil {
			return 0, err
		}
		return h.Properties.WriteNodePropertiesCounted(ctx, generic.NodePropertyWriteSpec{
			Label: k.label, IdentityKeys: keys, Properties: h.outputProps(pack.OutputNodeProperties, k.label),
			ProvenancePrefix: h.Pack.ProvenancePrefix,
		}, rows, prov)
	default:
		if h.Edges == nil {
			return 0, fmt.Errorf("no edge writer")
		}
		b := h.Pack.Edges[k.label]
		srcKeys := b.SourceIdentityKeys()
		tgtKeys := b.TargetIdentityKeys()
		rows := make([]map[string]any, 0, len(batch))
		for _, in := range batch {
			row := make(map[string]any, len(srcKeys)+len(tgtKeys)+len(in.Properties))
			if len(in.FromKeys) > 0 {
				for _, key := range srcKeys {
					coerced, err := coercePropertyValue(key, in.FromKeys[key], h.Pack.PropertyTypes)
					if err != nil {
						return 0, err
					}
					row["source_"+key] = coerced
				}
			} else {
				coerced, err := coercePropertyValue(srcKeys[0], in.From, h.Pack.PropertyTypes)
				if err != nil {
					return 0, err
				}
				row["source_"+srcKeys[0]] = coerced
			}
			if len(in.ToKeys) > 0 {
				for _, key := range tgtKeys {
					coerced, err := coercePropertyValue(key, in.ToKeys[key], h.Pack.PropertyTypes)
					if err != nil {
						return 0, err
					}
					row["target_"+key] = coerced
				}
			} else {
				coerced, err := coercePropertyValue(tgtKeys[0], in.To, h.Pack.PropertyTypes)
				if err != nil {
					return 0, err
				}
				row["target_"+tgtKeys[0]] = coerced
			}
			for name, v := range in.Properties {
				if items, ok := in.ListProperties[name]; ok {
					row[name] = items
					continue
				}
				coerced, err := coercePropertyValue(name, v, h.Pack.PropertyTypes)
				if err != nil {
					return 0, err
				}
				row[name] = coerced
			}
			rows = append(rows, row)
		}
		spec := generic.EdgeWriteSpec{
			SourceLabel: b.SourceLabel, TargetLabel: b.TargetLabel,
			SourceIdentityKeys: srcKeys, TargetIdentityKeys: tgtKeys,
			EdgeType: k.label, RelationshipIdentityKeys: h.outputEdgeIdentityKeys(k.label),
			Properties:                 h.outputProps(pack.OutputEdge, k.label),
			PreserveForeignOwner:       true,
			AdoptLegacyUnpackedOwner:   h.adoptLegacyOwner(),
			PreserveForeignTargetOwner: b.PreserveForeignTargetOwner,
		}
		if h.Pack.RequireEdgeEndpoints {
			counted, ok := h.Edges.(CountedEdgeWriter)
			if !ok {
				return 0, fmt.Errorf("rule pack domain %s sets require_edge_endpoints but edge writer does not support counted edge writes", h.Pack.Domain)
			}
			matched, err := counted.WriteEdgesCounted(ctx, spec, rows, prov)
			if err != nil {
				return 0, err
			}
			if matched < int64(len(batch)) {
				missing := int64(len(batch)) - matched
				h.logger().WarnContext(ctx, "rule pack edge writes deferred: missing endpoint node(s), failing closed until endpoints commit",
					slog.String("domain", string(h.Pack.Domain)),
					slog.String("rule_pack", h.Pack.Pack.Metadata.Name),
					slog.String("edge_type", k.label),
					slog.String("source_label", b.SourceLabel),
					slog.String("target_label", b.TargetLabel),
					slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
					slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
					slog.Int("submitted", len(batch)), slog.Int64("matched", matched), slog.Int64("missing", missing))
				return matched, NodesNotReadyError{
					Domain:       string(h.Pack.Domain),
					MissingPhase: string(phase.PhaseCanonicalNodesCommitted),
					ScopeID:      intent.ScopeID,
					GenerationID: intent.GenerationID,
				}
			}
			return matched, nil
		}
		return int64(len(batch)), h.Edges.WriteEdges(ctx, spec, rows, prov)
	}
}

// nodeRows builds one row per intent, coercing properties declared in
// propTypes to their native Neo4j types. A single identity key takes the intent
// id; composite keys come from the intent's own properties (the pack validator
// requires them there).
func nodeRows(batch []evaluator.Intent, keys []string, propTypes map[string]PropertyType) ([]map[string]any, error) {
	rows := make([]map[string]any, 0, len(batch))
	for _, in := range batch {
		row := make(map[string]any, len(in.Properties))
		for name, v := range in.Properties {
			if items, ok := in.ListProperties[name]; ok {
				row[name] = slices.Clone(items)
				continue
			}
			coerced, err := coercePropertyValue(name, v, propTypes)
			if err != nil {
				return nil, err
			}
			row[name] = coerced
		}
		if len(keys) == 1 {
			row[keys[0]] = in.ID
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// recordSkips counts every decision and intent that did not become a graph
// write, by bounded reason: the pack state of each non-admitted decision,
// shadowed candidates, and finding outputs (admission-only, never written).
func (h Handler) recordSkips(ctx context.Context, res evaluator.Result) {
	for state, n := range res.Stats.ByState {
		if state != model.CandidateStateAdmitted {
			h.recordSkip(ctx, string(state), int64(n))
		}
	}
	h.recordSkip(ctx, "shadowed", int64(res.Stats.Shadowed))
	findings := 0
	for _, in := range res.Intents {
		if in.Kind == evaluator.IntentFinding && in.State == model.CandidateStateAdmitted {
			findings++
		}
	}
	h.recordSkip(ctx, "finding_unwritten", int64(findings))
}

func (h Handler) logCompleted(ctx context.Context, intent reducercontract.Intent, res evaluator.Result, written, suppressed, unmatched int, skipRetract bool, total time.Duration) {
	s := res.Stats
	h.logger().InfoContext(ctx, "rule pack completed",
		slog.String("domain", string(h.Pack.Domain)),
		slog.String("rule_pack", h.Pack.Pack.Metadata.Name),
		slog.String("pack_version", h.Pack.Pack.Metadata.Version),
		slog.String("pack_digest", h.Pack.Digest),
		slog.String("pack_source", string(h.Pack.Source)),
		slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
		slog.Int("facts", s.Facts), slog.Int("records", s.Records), slog.Int("decisions", s.Decisions),
		slog.Int("intents", s.Intents), slog.Int("shadowed", s.Shadowed), slog.Int("truth_clamped", s.Clamped),
		slog.Any("by_state", s.ByState), slog.Any("by_reason", s.ByReason),
		slog.Int("written", written), slog.Int("suppressed_foreign_owner", suppressed), slog.Int("unmatched_targets", unmatched), slog.Bool("skip_retract", skipRetract),
		slog.Float64("duration_seconds", total.Seconds()))
}
