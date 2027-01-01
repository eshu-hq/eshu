// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// ErrConflictingClusters reports a generation whose facts name more than one
// cluster while the intent names none, so no single cluster can own the
// rows. It is a typed input error, not a transient one.
var ErrConflictingClusters = errors.New("kubernetes live objects generation names more than one cluster_id")

// Writer persists one cluster generation's rows.
// *pgkubernetes.Store implements it.
type Writer interface {
	ReplaceClusterGeneration(ctx context.Context, write pgkubernetes.GenerationWrite) (pgkubernetes.WriteResult, error)
}

// Request is one cluster scope generation to project.
type Request struct {
	ScopeID      string
	GenerationID string
	// ClusterID is the intent's cluster_id (scope metadata). When blank, the
	// single cluster_id the facts name is used.
	ClusterID string
	// ReconcileComplete reports that the collector marked the snapshot
	// complete. Pruning additionally requires no blocking warning and no
	// quarantined fact.
	ReconcileComplete bool
	// Envelopes are the generation's loaded facts; kinds outside FactKinds
	// are ignored.
	Envelopes []facts.Envelope
	// NamespaceEnvironments maps a namespace name to the canonical
	// environment its alias-recognized label binds, as decided by the
	// namespace materialization domain. Unbound namespaces are absent.
	NamespaceEnvironments map[string]string
}

// Result reports one projection.
type Result struct {
	pgkubernetes.WriteResult
	ClusterID string
	// Built counts rows handed to the writer.
	Built int
	// Complete reports whether the generation was treated as a complete
	// snapshot (and so allowed to prune every absent row).
	Complete bool
	// PruneKinds lists the observed static Kubernetes kinds pruned on a
	// partial snapshot when Complete is false.
	PruneKinds []string
	// BlockingWarnings counts warnings that made the snapshot partial.
	BlockingWarnings int
	// Quarantined lists input_invalid facts; the caller records them.
	Quarantined []decode.QuarantinedFact
}

// Projector projects kubernetes_live object facts into
// kubernetes_live_objects_current.
type Projector struct {
	Writer      Writer
	Instruments *telemetry.Instruments
}

// NewProjector builds a Projector over writer.
func NewProjector(writer Writer, instruments *telemetry.Instruments) *Projector {
	return &Projector{Writer: writer, Instruments: instruments}
}

// Project decodes the generation's object facts, quarantines malformed ones,
// decides completeness, and writes the rows in one store transaction.
func (p *Projector) Project(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.Writer == nil {
		return Result{}, fmt.Errorf("kubernetes live objects projector writer is required")
	}
	start := time.Now()
	in, err := collect(req.Envelopes)
	if err != nil {
		return Result{}, err
	}
	clusterID, err := resolveCluster(req.ClusterID, in.objects, in.deletions)
	if err != nil {
		return Result{}, err
	}
	result := Result{ClusterID: clusterID, Quarantined: in.quarantined, BlockingWarnings: in.blocking}
	if clusterID == "" {
		// Nothing names a cluster, so no row can be keyed: every object and
		// tombstone is input_invalid on cluster_id, and nothing is written.
		for _, o := range in.objects {
			result.Quarantined = append(result.Quarantined, clusterQuarantine(o.factID, o.factKind))
		}
		for _, d := range in.deletions {
			result.Quarantined = append(result.Quarantined, clusterQuarantine(d.factID, d.factKind))
		}
		result.PruneStatus = PruneStatusNoCluster
		p.record(ctx, req, result, time.Since(start))
		return result, nil
	}
	rows := make([]pgkubernetes.Object, 0, len(in.objects))
	for _, b := range in.objects {
		if b.claimedClust != "" && b.claimedClust != clusterID {
			result.Quarantined = append(result.Quarantined, clusterQuarantine(b.factID, b.factKind))
			continue
		}
		b.object.ClusterID = clusterID
		rows = append(rows, b.object)
	}
	joinContext(rows, req.NamespaceEnvironments)
	result.Built = len(rows)
	// A tombstone naming another cluster is isolated exactly like a
	// foreign object: quarantined, never deleted, and it blocks the prune.
	deletions := make([]pgkubernetes.Deletion, 0, len(in.deletions))
	for _, d := range in.deletions {
		if d.claimedClust != "" && d.claimedClust != clusterID {
			result.Quarantined = append(result.Quarantined, clusterQuarantine(d.factID, d.factKind))
			continue
		}
		deletions = append(deletions, d.Deletion)
	}
	result.Complete = req.ReconcileComplete && in.blocking == 0 && len(result.Quarantined) == 0
	if !result.Complete && len(result.Quarantined) == 0 {
		result.PruneKinds = computePartialPruneKinds(clusterID, in.warnings, rows)
	}

	write := pgkubernetes.GenerationWrite{
		ScopeID: req.ScopeID, GenerationID: req.GenerationID, ClusterID: clusterID,
		Objects: rows, Deletions: deletions, Complete: result.Complete, PruneKinds: result.PruneKinds,
		FencingToken: in.maxToken, HasFencingToken: in.hasToken, PruneWatermark: in.minObserved,
	}
	written, err := p.Writer.ReplaceClusterGeneration(ctx, write)
	if err != nil {
		return Result{}, fmt.Errorf("write kubernetes_live_objects_current: %w", err)
	}
	result.WriteResult = written
	p.record(ctx, req, result, time.Since(start))
	return result, nil
}

// PruneStatusNoCluster is Result.PruneStatus when no cluster_id could key
// the generation's rows, so nothing was written.
const PruneStatusNoCluster = "no_cluster"

// trackedObject is a built row with the fact identity needed to quarantine it.
type trackedObject struct {
	built
	factID   string
	factKind string
}

// trackedDeletion is a tombstone with the fact identity needed to quarantine it.
type trackedDeletion struct {
	pgkubernetes.Deletion
	claimedClust string
	factID       string
	factKind     string
}

func clusterQuarantine(factID, factKind string) decode.QuarantinedFact {
	return decode.QuarantinedFact{FactID: factID, FactKind: factKind, Field: "cluster_id", Classification: factschema.ClassificationInputInvalid}
}

type collected struct {
	objects     []trackedObject
	deletions   []trackedDeletion
	warnings    []collectionWarning
	quarantined []decode.QuarantinedFact
	blocking    int
	maxToken    int64
	// hasToken reports that at least one fenced fact was loaded, so
	// maxToken (even 0) is the generation's prune fence.
	hasToken    bool
	minObserved time.Time
}

func collect(envelopes []facts.Envelope) (collected, error) {
	var out collected
	for _, env := range envelopes {
		isObject := IsObjectFactKind(env.FactKind)
		if !isObject && env.FactKind != cloud.KubernetesWarningFactKind {
			continue
		}
		out.maxToken = max(out.maxToken, env.FencingToken)
		out.hasToken = true
		if !env.ObservedAt.IsZero() && (out.minObserved.IsZero() || env.ObservedAt.Before(out.minObserved)) {
			out.minObserved = env.ObservedAt
		}
		if !isObject {
			if env.IsTombstone {
				continue
			}
			warning, err := schema.DecodeKubernetesLiveWarning(env)
			if err != nil {
				if err := out.quarantine(env, err); err != nil {
					return collected{}, err
				}
				continue
			}
			scope := ""
			if warning.ResourceScope != nil {
				scope = strings.TrimSpace(*warning.ResourceScope)
			}
			out.warnings = append(out.warnings, collectionWarning{
				clusterID:     strings.TrimSpace(warning.ClusterID),
				reason:        strings.TrimSpace(warning.Reason),
				resourceScope: scope,
			})
			if blockingWarning(warning.Reason) {
				out.blocking++
			}
			continue
		}
		if env.IsTombstone {
			objectID, _ := env.Payload["object_id"].(string)
			objectID = strings.TrimSpace(objectID)
			if objectID == "" || env.ObservedAt.IsZero() {
				field := "object_id"
				if objectID != "" {
					field = "observed_at"
				}
				out.quarantined = append(out.quarantined, decode.QuarantinedFact{
					FactID: env.FactID, FactKind: env.FactKind, Field: field, Classification: factschema.ClassificationInputInvalid,
				})
				continue
			}
			// A present, non-string cluster_id is malformed, not unclaimed:
			// treating it as unclaimed would let it delete in any cluster.
			rawClaim := env.Payload["cluster_id"]
			claimed, isString := rawClaim.(string)
			if rawClaim != nil && !isString {
				out.quarantined = append(out.quarantined, clusterQuarantine(env.FactID, env.FactKind))
				continue
			}
			out.deletions = append(out.deletions, trackedDeletion{
				Deletion: pgkubernetes.Deletion{
					ObjectID: objectID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt,
				},
				claimedClust: strings.TrimSpace(claimed),
				factID:       env.FactID, factKind: env.FactKind,
			})
			continue
		}
		b, err := buildObject(env)
		if err != nil {
			if err := out.quarantine(env, err); err != nil {
				return collected{}, err
			}
			continue
		}
		if b.object.ObjectID == "" || b.object.ObservedAt.IsZero() {
			field := "object_id"
			if b.object.ObjectID != "" {
				field = "observed_at"
			}
			out.quarantined = append(out.quarantined, decode.QuarantinedFact{
				FactID: env.FactID, FactKind: env.FactKind, Field: field, Classification: factschema.ClassificationInputInvalid,
			})
			continue
		}
		out.objects = append(out.objects, trackedObject{built: b, factID: env.FactID, factKind: env.FactKind})
	}
	return out, nil
}

// quarantine records an input_invalid decode failure and returns any other
// decode failure as fatal, matching every reducer batch extractor.
func (c *collected) quarantine(env facts.Envelope, err error) error {
	q, isQuarantine, fatal := decode.PartitionDecodeFailures(env, err)
	if fatal != nil {
		return fatal
	}
	if isQuarantine {
		c.quarantined = append(c.quarantined, q)
	}
	return nil
}

// resolveCluster returns the intent cluster when set, otherwise the single
// cluster the objects and tombstones name.
func resolveCluster(intentCluster string, objects []trackedObject, deletions []trackedDeletion) (string, error) {
	if cluster := strings.TrimSpace(intentCluster); cluster != "" {
		return cluster, nil
	}
	seen := map[string]struct{}{}
	for _, o := range objects {
		if o.claimedClust != "" {
			seen[o.claimedClust] = struct{}{}
		}
	}
	for _, d := range deletions {
		if d.claimedClust != "" {
			seen[d.claimedClust] = struct{}{}
		}
	}
	if len(seen) > 1 {
		names := make([]string, 0, len(seen))
		for name := range seen {
			names = append(names, name)
		}
		sort.Strings(names)
		return "", fmt.Errorf("%w: %v", ErrConflictingClusters, names)
	}
	for name := range seen {
		return name, nil
	}
	return "", nil
}

// joinContext fills same-generation joins: a namespaced object's
// environment from its namespace's label binding, and a scheduled pod's
// node_instance_type from its Node.
func joinContext(rows []pgkubernetes.Object, namespaceEnvironments map[string]string) {
	nodeTypes := map[string]string{}
	for _, o := range rows {
		if o.Kind == "Node" && o.Name != "" && o.NodeInstanceType != "" {
			nodeTypes[o.Name] = o.NodeInstanceType
		}
	}
	for i := range rows {
		o := &rows[i]
		ns := o.Namespace
		if o.Kind == "Namespace" {
			ns = o.Name
		}
		if env := namespaceEnvironments[ns]; ns != "" && env != "" {
			o.Environment = env
		}
		if o.NodeInstanceType == "" && o.NodeName != "" {
			o.NodeInstanceType = nodeTypes[o.NodeName]
		}
	}
}

func (p *Projector) record(ctx context.Context, req Request, result Result, duration time.Duration) {
	inst := p.Instruments
	inst.RecordKubernetesLiveObjectRows(ctx, "projected", result.Upserted)
	inst.RecordKubernetesLiveObjectRows(ctx, "stale_skipped", result.StaleSkipped)
	inst.RecordKubernetesLiveObjectRows(ctx, "deleted", result.Deleted)
	inst.RecordKubernetesLiveObjectRows(ctx, "pruned", result.Pruned)
	inst.RecordKubernetesLiveObjectRows(ctx, "quarantined", int64(len(result.Quarantined)))
	slog.InfoContext(
		ctx, "kubernetes live objects projection completed",
		log.ScopeID(req.ScopeID),
		log.GenerationID(req.GenerationID),
		slog.String("cluster_id", result.ClusterID),
		slog.Int("built_count", result.Built),
		slog.Int64("upserted_count", result.Upserted),
		slog.Int64("stale_skipped_count", result.StaleSkipped),
		slog.Int64("deleted_count", result.Deleted),
		slog.Int64("pruned_count", result.Pruned),
		slog.Int("quarantined_count", len(result.Quarantined)),
		slog.Int("blocking_warning_count", result.BlockingWarnings),
		slog.Bool("complete", result.Complete),
		slog.Int("prune_kinds_count", len(result.PruneKinds)),
		slog.Bool("superseded", result.Superseded),
		slog.String("prune_status", result.PruneStatus),
		slog.String("prune_fence_source", result.PruneFenceSource),
		slog.Float64("duration_seconds", duration.Seconds()),
	)
}
