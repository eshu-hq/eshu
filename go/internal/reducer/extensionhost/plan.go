// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu-sdk/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// WriterKeyProperty is the relationship property every plugin core-edge upsert
// MERGEs on. The host stamps it with the plugin's evidence source,
// "reducer/plugin/<producer id>", and a plugin may never supply it. A core
// writer of the same edge type that keys on its own writer_key (a bundled
// pack uses its pack name, which never carries that prefix) therefore never
// lands on, or suppresses, a plugin edge between the same endpoints, and the
// reverse holds too, whatever id a plugin picks.
const WriterKeyProperty = "writer_key"

// planConfig carries the host-owned facts the plan stamps on every write. None
// of it comes from the plugin.
type planConfig struct {
	Producer     producerIdent
	ScopeID      string
	GenerationID string
	// Ceiling optionally clamps every write's truth level; see effectiveTruth.
	Ceiling generic.TruthLevel
}

func (c planConfig) evidenceSource() string { return "reducer/plugin/" + c.Producer.ID }

type nodeUpsertBatch struct {
	Spec generic.NodeWriteSpec
	Rows []map[string]any
	Prov generic.Provenance
}

type nodeRetractBatch struct {
	Spec generic.NodeRetractSpec
	Rows []map[string]any
}

type edgeUpsertBatch struct {
	Spec generic.EdgeWriteSpec
	Rows []map[string]any
	Prov generic.Provenance
}

type edgeRetractBatch struct {
	Spec generic.EdgePairRetractSpec
	Rows []map[string]any
}

// unroutedKey labels admission-only counts. Only the intent type and surface
// class are used, so the metric stays bounded.
type unroutedKey struct {
	IntentType reducer.IntentType
	Class      SurfaceClass
}

// writePlan is the fully validated, deterministically ordered set of writes for
// one claim. Building it performs no I/O; it either succeeds completely or the
// claim commits nothing.
type writePlan struct {
	EdgeRetracts []edgeRetractBatch
	NodeRetracts []nodeRetractBatch
	NodeUpserts  []nodeUpsertBatch
	EdgeUpserts  []edgeUpsertBatch
	// Unrouted counts intents admitted but routed to no writer (namespaced
	// nodes and edges, and every finding) because no writer exists for them yet.
	Unrouted map[unroutedKey]int
	// Admitted is the total number of intents that passed admission.
	Admitted int
}

type planBuilder struct {
	cfg planConfig
	out *writePlan

	nodeUpsertIdx  map[string]int
	nodeRetractIdx map[string]int
	edgeUpsertIdx  map[string]int
	edgeRetractIdx map[string]int

	nodeTargets map[string]struct{}
	// edgeTargets holds one key per exact (type, source, target) edge named by
	// any edge intent, upsert or retract, so two intents on one edge collide.
	edgeTargets map[string]struct{}
}

// buildPlan sorts intents by idempotency key, classifies every surface they
// touch, validates each intent against the writer contracts, and groups the
// writes into deterministic batches. Output is independent of input order.
func buildPlan(cfg planConfig, intents []reducer.Intent) (*writePlan, error) {
	if cfg.Ceiling == generic.TruthLevelExact {
		return nil, fmt.Errorf("%w: a plugin truth ceiling can never be exact", ErrConfig)
	}
	sorted := slices.Clone(intents)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Meta().IdempotencyKey < sorted[j].Meta().IdempotencyKey
	})
	for i := 1; i < len(sorted); i++ {
		if sorted[i].Meta().IdempotencyKey == sorted[i-1].Meta().IdempotencyKey {
			return nil, fmt.Errorf("%w: %w: %q", ErrProtocol, reducer.ErrDuplicateIdempotencyKey, sorted[i].Meta().IdempotencyKey)
		}
	}
	b := &planBuilder{
		cfg:            cfg,
		out:            &writePlan{Unrouted: map[unroutedKey]int{}},
		nodeUpsertIdx:  map[string]int{},
		nodeRetractIdx: map[string]int{},
		edgeUpsertIdx:  map[string]int{},
		edgeRetractIdx: map[string]int{},
		nodeTargets:    map[string]struct{}{},
		edgeTargets:    map[string]struct{}{},
	}
	for _, in := range sorted {
		var err error
		switch typed := in.(type) {
		case reducer.NodeIntent:
			err = b.node(typed)
		case reducer.EdgeIntent:
			err = b.edge(typed)
		case reducer.FindingIntent:
			err = b.finding(typed)
		default:
			err = fmt.Errorf("%w: unknown intent type %T", ErrAdmission, in)
		}
		if err != nil {
			return nil, err
		}
		b.out.Admitted++
	}
	return b.out, nil
}

func (b *planBuilder) classify(surface reducercontract.ReducerSurface, name string) (SurfaceClass, error) {
	class := ClassifySurface(b.cfg.Producer.ID, surface, name)
	if class == SurfaceDenied {
		return class, fmt.Errorf("%w: %s %q is neither core nor under the producer namespace", ErrAdmission, surface, name)
	}
	return class, nil
}

func (b *planBuilder) unrouted(t reducer.IntentType, class SurfaceClass) {
	b.out.Unrouted[unroutedKey{IntentType: t, Class: class}]++
}

func (b *planBuilder) provenance(confidence float64) generic.Provenance {
	return generic.Provenance{
		ScopeID:         b.cfg.ScopeID,
		GenerationID:    b.cfg.GenerationID,
		EvidenceSource:  b.cfg.evidenceSource(),
		TruthLevel:      effectiveTruth(confidence, b.cfg.Ceiling),
		RulePack:        b.cfg.Producer.ID,
		RulePackVersion: b.cfg.Producer.Version,
	}
}

// identityKey encodes one node identity for collision checks. Identity values
// are plugin-supplied text, so no delimiter is safe: each token carries its
// length and the identity carries its entry count. Two keys are equal only when
// label and identity are equal, also when an edge key joins several of them.
func identityKey(label string, identity map[string]string) string {
	keys := sortedStringKeys(identity)
	var sb strings.Builder
	writeToken(&sb, label)
	sb.WriteString(strconv.Itoa(len(keys)) + ";")
	for _, key := range keys {
		writeToken(&sb, key)
		writeToken(&sb, identity[key])
	}
	return sb.String()
}

// edgeKey encodes one exact (type, source, target) edge for collision checks.
func edgeKey(in reducer.EdgeIntent) string {
	var sb strings.Builder
	writeToken(&sb, in.RelType)
	sb.WriteString(identityKey(in.From.Label, in.From.Identity))
	sb.WriteString(identityKey(in.To.Label, in.To.Identity))
	return sb.String()
}

// writeToken appends text prefixed with its byte length.
func writeToken(sb *strings.Builder, text string) {
	sb.WriteString(strconv.Itoa(len(text)) + ":" + text)
}

func (b *planBuilder) node(in reducer.NodeIntent) error {
	class, err := b.classify(reducercontract.ReducerSurfaceLabel, in.Label)
	if err != nil {
		return err
	}
	target := identityKey(in.Label, in.Identity)
	if _, dup := b.nodeTargets[target]; dup {
		return fmt.Errorf("%w: two intents target node %s", ErrIntentCollision, in.Label)
	}
	b.nodeTargets[target] = struct{}{}
	if class != SurfaceCore {
		b.unrouted(reducer.IntentNode, class)
		return nil
	}
	keys := sortedStringKeys(in.Identity)
	if err := validateWriterIdentity(in.Label, keys); err != nil {
		return err
	}
	if in.Op == reducer.OpRetract {
		row := make(map[string]any, len(keys))
		for _, key := range keys {
			row[key] = in.Identity[key]
		}
		sigKey := in.Label + "|" + strings.Join(keys, ",")
		idx, ok := b.nodeRetractIdx[sigKey]
		if !ok {
			idx = len(b.out.NodeRetracts)
			b.nodeRetractIdx[sigKey] = idx
			b.out.NodeRetracts = append(b.out.NodeRetracts, nodeRetractBatch{Spec: generic.NodeRetractSpec{
				Label: in.Label, IdentityKeys: keys, ScopeIDs: []string{b.cfg.ScopeID},
				EvidenceSource: b.cfg.evidenceSource(), RulePack: b.cfg.Producer.ID,
				OrphanOnly: true, GenerationID: b.cfg.GenerationID,
			}})
		}
		b.out.NodeRetracts[idx].Rows = append(b.out.NodeRetracts[idx].Rows, row)
		return nil
	}
	propNames, values, err := propertyRow(in.Properties, keys)
	if err != nil {
		return err
	}
	prov := b.provenance(in.Confidence)
	sigKey := strings.Join([]string{in.Label, strings.Join(keys, ","), strings.Join(propNames, ","), string(prov.TruthLevel)}, "|")
	idx, ok := b.nodeUpsertIdx[sigKey]
	if !ok {
		idx = len(b.out.NodeUpserts)
		b.nodeUpsertIdx[sigKey] = idx
		b.out.NodeUpserts = append(b.out.NodeUpserts, nodeUpsertBatch{
			Spec: generic.NodeWriteSpec{Label: in.Label, IdentityKeys: keys, Properties: propNames, PreserveForeignOwner: true},
			Prov: prov,
		})
	}
	row := make(map[string]any, len(keys)+len(propNames))
	for _, key := range keys {
		row[key] = in.Identity[key]
	}
	for name, value := range values {
		row[name] = value
	}
	b.out.NodeUpserts[idx].Rows = append(b.out.NodeUpserts[idx].Rows, row)
	return nil
}

func (b *planBuilder) edge(in reducer.EdgeIntent) error {
	relClass, err := b.classify(reducercontract.ReducerSurfaceEdgeType, in.RelType)
	if err != nil {
		return err
	}
	fromClass, err := b.classify(reducercontract.ReducerSurfaceLabel, in.From.Label)
	if err != nil {
		return err
	}
	toClass, err := b.classify(reducercontract.ReducerSurfaceLabel, in.To.Label)
	if err != nil {
		return err
	}
	target := edgeKey(in)
	if _, dup := b.edgeTargets[target]; dup {
		return fmt.Errorf("%w: two edge intents share one source, type, and target", ErrIntentCollision)
	}
	b.edgeTargets[target] = struct{}{}
	if relClass != SurfaceCore || fromClass != SurfaceCore || toClass != SurfaceCore {
		class := SurfaceNamespaced
		b.unrouted(reducer.IntentEdge, class)
		return nil
	}
	fromKeys, toKeys := sortedStringKeys(in.From.Identity), sortedStringKeys(in.To.Identity)
	if err := validateWriterIdentity(in.From.Label, fromKeys); err != nil {
		return err
	}
	if err := validateWriterIdentity(in.To.Label, toKeys); err != nil {
		return err
	}
	if in.Op == reducer.OpRetract {
		b.edgeRetract(in, fromKeys, toKeys)
		return nil
	}
	// Passing the writer key as a reserved identity key makes propertyRow
	// refuse a plugin that tries to choose its own owner key.
	propNames, values, err := propertyRow(in.Properties, []string{WriterKeyProperty})
	if err != nil {
		return err
	}
	prov := b.provenance(in.Confidence)
	sigKey := strings.Join([]string{
		in.RelType, in.From.Label, strings.Join(fromKeys, ","), in.To.Label,
		strings.Join(toKeys, ","), strings.Join(propNames, ","), string(prov.TruthLevel),
	}, "|")
	idx, ok := b.edgeUpsertIdx[sigKey]
	if !ok {
		idx = len(b.out.EdgeUpserts)
		b.edgeUpsertIdx[sigKey] = idx
		b.out.EdgeUpserts = append(b.out.EdgeUpserts, edgeUpsertBatch{
			Spec: generic.EdgeWriteSpec{
				SourceLabel: in.From.Label, TargetLabel: in.To.Label,
				SourceIdentityKeys: fromKeys, TargetIdentityKeys: toKeys,
				EdgeType: in.RelType, Properties: propNames,
				RelationshipIdentityKeys: []string{WriterKeyProperty},
				// A plugin upsert must never overwrite or re-own a relationship
				// another writer created between the same endpoints.
				PreserveForeignOwner: true,
			},
			Prov: prov,
		})
	}
	row := make(map[string]any, len(fromKeys)+len(toKeys)+len(propNames)+1)
	row[WriterKeyProperty] = b.cfg.evidenceSource()
	for _, key := range fromKeys {
		row["source_"+key] = in.From.Identity[key]
	}
	for _, key := range toKeys {
		row["target_"+key] = in.To.Identity[key]
	}
	for name, value := range values {
		row[name] = value
	}
	b.out.EdgeUpserts[idx].Rows = append(b.out.EdgeUpserts[idx].Rows, row)
	return nil
}

// edgeRetract plans an exact-pair edge retraction. The row names the source
// and target endpoints, so retracting c->d never reaches a sibling edge c->e.
// Ownership (scope, evidence source, rule pack) is fenced by the host.
func (b *planBuilder) edgeRetract(in reducer.EdgeIntent, fromKeys, toKeys []string) {
	sigKey := strings.Join([]string{
		in.RelType, in.From.Label, strings.Join(fromKeys, ","), in.To.Label, strings.Join(toKeys, ","),
	}, "|")
	idx, ok := b.edgeRetractIdx[sigKey]
	if !ok {
		idx = len(b.out.EdgeRetracts)
		b.edgeRetractIdx[sigKey] = idx
		b.out.EdgeRetracts = append(b.out.EdgeRetracts, edgeRetractBatch{Spec: generic.EdgePairRetractSpec{
			SourceLabel: in.From.Label, TargetLabel: in.To.Label,
			SourceIdentityKeys: fromKeys, TargetIdentityKeys: toKeys, EdgeType: in.RelType,
			ScopeIDs: []string{b.cfg.ScopeID}, EvidenceSource: b.cfg.evidenceSource(),
			RulePack: b.cfg.Producer.ID, GenerationID: b.cfg.GenerationID,
		}})
	}
	row := map[string]any{}
	for _, key := range fromKeys {
		row["source_"+key] = in.From.Identity[key]
	}
	for _, key := range toKeys {
		row["target_"+key] = in.To.Identity[key]
	}
	b.out.EdgeRetracts[idx].Rows = append(b.out.EdgeRetracts[idx].Rows, row)
}

// finding admits a finding. Findings have no writer yet, so an admitted
// finding is counted and dropped from the write plan.
func (b *planBuilder) finding(in reducer.FindingIntent) error {
	class, err := b.classify(reducercontract.ReducerSurfaceFindingKind, in.Kind)
	if err != nil {
		return err
	}
	if _, err := b.classify(reducercontract.ReducerSurfaceLabel, in.Subject.Label); err != nil {
		return err
	}
	b.unrouted(reducer.IntentFinding, class)
	return nil
}
