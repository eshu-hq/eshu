// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/security/exposure"
	"go.opentelemetry.io/otel/attribute"
)

// ErrECRRuntimeReferencesTruncated reports that a batched runtime-reference
// graph read hit its row limit, so partial inheritance would be unsafe.
var ErrECRRuntimeReferencesTruncated = errors.New("ecr runtime references truncated")

const (
	ecrRuntimeDigestChunkSize   = 100
	ecrRuntimeMaxRowsPerQuery   = 2000
	ecrRuntimeGraphQueryName    = "security.compute_posture.ecr_runtime_references"
	ecrRuntimeSpanName          = "security.compute_posture.ecr_runtime_references"
	ecrRuntimeCloudResourceType = "aws_ecs_task"
	ecrRuntimeK8sEvidenceSource = "reducer/kubernetes-correlation"
	ecrRuntimeK8sResolutionMode = "digest"
)

// ecrRuntimeCloudCypher batch-resolves ECS task and Lambda references for a
// whole digest chunk in one statement (never one query per digest).
// Anchors: ContainerImage {digest} (index-backed digest identity used by the
// RUNS_IMAGE writers) and CloudResource.running_image_digest. Scope filtering
// binds the posture handler's granted scope IDs; $scoped=false is the
// all-scopes path the handler uses only for unscoped callers. Expected input
// cardinality is at most ecrRuntimeDigestChunkSize digests (one posture page
// holds at most MaxListLimit rows); output is bounded by $limit and the Go
// decoder fails closed when the limit is reached.
const ecrRuntimeCloudCypher = `CALL {
  UNWIND $digests AS candidate_digest
  MATCH (r:CloudResource)
  WHERE r.running_image_digest = candidate_digest
    AND r.resource_type IN $resource_types
    AND (NOT $scoped OR r.scope_id IN $scope_ids)
  RETURN r.resource_type AS kind, r.uid AS workload_uid,
         candidate_digest AS image_digest, r.running_image_ref AS image_ref,
         r.exposure_tier AS exposure_tier, r.open_internet_ports AS open_internet_ports,
         r.state AS state, coalesce(r.retracted, false) AS retracted
  UNION
  UNWIND $digests AS candidate_digest
  MATCH (img:ContainerImage {digest: candidate_digest})<-[rel:RUNS_IMAGE|AWS_lambda_function_uses_image]-(r:CloudResource)
  WHERE r.resource_type IN $resource_types
    AND (NOT $scoped OR r.scope_id IN $scope_ids OR rel.scope_id IN $scope_ids)
  RETURN r.resource_type AS kind, r.uid AS workload_uid,
         candidate_digest AS image_digest, r.running_image_ref AS image_ref,
         r.exposure_tier AS exposure_tier, r.open_internet_ports AS open_internet_ports,
         r.state AS state, coalesce(r.retracted, false) AS retracted
}
RETURN kind, workload_uid, image_digest, image_ref, exposure_tier, open_internet_ports, state, retracted
ORDER BY image_digest, workload_uid, kind
LIMIT $limit`

// ecrRuntimeKubernetesCypher batch-resolves Kubernetes references through
// exact digest-bound RUNS_IMAGE edges (the same three OCI label branches and
// evidence_source/resolution_mode/source_digest guards that the supply-chain
// Kubernetes runtime probe enforces). KubernetesWorkload nodes carry no node
// scope_id, so the scope predicate binds the RUNS_IMAGE edge scope_id.
const ecrRuntimeKubernetesCypher = `CALL {
  UNWIND $digests AS candidate_digest
  MATCH (img:ContainerImage {digest: candidate_digest})<-[rel:RUNS_IMAGE]-(w:KubernetesWorkload)
  WHERE rel.evidence_source = $evidence_source
    AND rel.resolution_mode = $resolution_mode
    AND rel.source_digest = candidate_digest
    AND (NOT $scoped OR rel.scope_id IN $scope_ids)
  RETURN 'WorkloadInstance' AS kind, w.uid AS workload_uid,
         candidate_digest AS image_digest, '' AS image_ref,
         w.exposure_tier AS exposure_tier, w.open_internet_ports AS open_internet_ports,
         '' AS state, coalesce(w.retracted, false) AS retracted
  UNION
  UNWIND $digests AS candidate_digest
  MATCH (img:ContainerImageIndex {digest: candidate_digest})<-[rel:RUNS_IMAGE]-(w:KubernetesWorkload)
  WHERE rel.evidence_source = $evidence_source
    AND rel.resolution_mode = $resolution_mode
    AND rel.source_digest = candidate_digest
    AND (NOT $scoped OR rel.scope_id IN $scope_ids)
  RETURN 'WorkloadInstance' AS kind, w.uid AS workload_uid,
         candidate_digest AS image_digest, '' AS image_ref,
         w.exposure_tier AS exposure_tier, w.open_internet_ports AS open_internet_ports,
         '' AS state, coalesce(w.retracted, false) AS retracted
  UNION
  UNWIND $digests AS candidate_digest
  MATCH (img:ContainerImageDescriptor {digest: candidate_digest})<-[rel:RUNS_IMAGE]-(w:KubernetesWorkload)
  WHERE rel.evidence_source = $evidence_source
    AND rel.resolution_mode = $resolution_mode
    AND rel.source_digest = candidate_digest
    AND (NOT $scoped OR rel.scope_id IN $scope_ids)
  RETURN 'WorkloadInstance' AS kind, w.uid AS workload_uid,
         candidate_digest AS image_digest, '' AS image_ref,
         w.exposure_tier AS exposure_tier, w.open_internet_ports AS open_internet_ports,
         '' AS state, coalesce(w.retracted, false) AS retracted
}
RETURN kind, workload_uid, image_digest, image_ref, exposure_tier, open_internet_ports, state, retracted
ORDER BY image_digest, workload_uid, kind
LIMIT $limit`

var ecrRuntimeInactiveStates = map[string]struct{}{
	"STOPPED": {}, "TERMINATED": {}, "DELETED": {}, "INACTIVE": {},
	"FAILED": {}, "ARCHIVED": {}, "DISABLED": {}, "DEPROVISIONING": {},
}

// GraphECRRuntimeReferenceReader implements ECRRuntimeReferenceReader over
// the canonical Neo4j graph reader. It is safe for concurrent use when the
// underlying GraphQuery is.
type GraphECRRuntimeReferenceReader struct {
	Graph  querycontract.GraphQuery
	Logger *slog.Logger
}

var _ ECRRuntimeReferenceReader = (*GraphECRRuntimeReferenceReader)(nil)

// NewGraphECRRuntimeReferenceReader returns a graph-backed reader, or a
// literal nil ECRRuntimeReferenceReader when graph is absent or reports
// itself unconfigured, so the handler keeps its enrichment_unconfigured
// degraded behavior in unit harnesses without a graph.
func NewGraphECRRuntimeReferenceReader(graph querycontract.GraphQuery, logger *slog.Logger) ECRRuntimeReferenceReader {
	if !querycontract.GraphConfigured(graph) {
		return nil
	}
	return &GraphECRRuntimeReferenceReader{Graph: graph, Logger: logger}
}

// ListECRRuntimeReferences batch-resolves active ECS, Lambda, and Kubernetes
// runtime references for imageDigests, keyed by normalized digest. Unknown
// exposure tiers pass through verbatim so exposure.DeriveECRImageExposure
// fails closed as Ambiguous; this reader never fabricates a tier.
func (r *GraphECRRuntimeReferenceReader) ListECRRuntimeReferences(
	ctx context.Context,
	scopeIDs []string,
	imageDigests []string,
) (map[string][]exposure.ECRRuntimeReference, error) {
	if r == nil || !querycontract.GraphConfigured(r.Graph) {
		return nil, fmt.Errorf("ecr runtime references: %w", querycontract.ErrGraphUnavailable)
	}
	digests := normalizeECRDigests(imageDigests)
	if len(digests) == 0 {
		return map[string][]exposure.ECRRuntimeReference{}, nil
	}
	scoped := len(scopeIDs) > 0
	cleanScopes := cleanScopeIDs(scopeIDs)
	// A caller the handler marked scoped always passes at least one grant;
	// an empty cleaned set with a non-empty input must not widen to all scopes.
	if scoped && len(cleanScopes) == 0 {
		return nil, fmt.Errorf("list ecr runtime references: scoped call with no usable scope ids: %w", querycontract.ErrGraphUnavailable)
	}
	scoped = len(cleanScopes) > 0

	ctx, span := handlerTracer.Start(ctx, ecrRuntimeSpanName)
	defer span.End()
	span.SetAttributes(
		attribute.Int("eshu.digest_count", len(digests)),
		attribute.Bool("eshu.scoped", scoped),
		attribute.Int("eshu.scope_count", len(cleanScopes)),
	)
	ctx = querycontract.WithGraphQueryName(ctx, ecrRuntimeGraphQueryName)

	out := make(map[string][]exposure.ECRRuntimeReference, len(digests))
	allowed := make(map[string]struct{}, len(digests))
	for _, d := range digests {
		allowed[d] = struct{}{}
	}
	seen := make(map[string]struct{})
	queries := []string{ecrRuntimeCloudCypher, ecrRuntimeKubernetesCypher}
	for start := 0; start < len(digests); start += ecrRuntimeDigestChunkSize {
		chunk := digests[start:min(start+ecrRuntimeDigestChunkSize, len(digests))]
		params := map[string]any{
			"digests": chunk, "scope_ids": cleanScopes, "scoped": scoped,
			"resource_types":  []string{ecrRuntimeCloudResourceType, "aws_lambda_function"},
			"evidence_source": ecrRuntimeK8sEvidenceSource,
			"resolution_mode": ecrRuntimeK8sResolutionMode,
			"limit":           ecrRuntimeMaxRowsPerQuery,
		}
		for _, cypher := range queries {
			rows, err := r.Graph.Run(ctx, cypher, params)
			if err != nil {
				span.RecordError(err)
				if r.Logger != nil {
					r.Logger.WarnContext(ctx, "ecr runtime reference graph read failed", "error", err, "digest_count", len(chunk))
				}
				return nil, fmt.Errorf("list ecr runtime references: %w", err)
			}
			if len(rows) >= ecrRuntimeMaxRowsPerQuery {
				return nil, fmt.Errorf("list ecr runtime references: %w (limit %d)", ErrECRRuntimeReferencesTruncated, ecrRuntimeMaxRowsPerQuery)
			}
			for _, row := range rows {
				ref, ok := decodeECRRuntimeReferenceRow(row, allowed)
				if !ok {
					continue
				}
				key := ref.ImageDigest + "|" + string(ref.Kind) + "|" + ref.WorkloadUID
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				out[ref.ImageDigest] = append(out[ref.ImageDigest], ref)
			}
		}
	}
	total := 0
	for _, refs := range out {
		sort.Slice(refs, func(i, j int) bool {
			if refs[i].Kind != refs[j].Kind {
				return refs[i].Kind < refs[j].Kind
			}
			return refs[i].WorkloadUID < refs[j].WorkloadUID
		})
		total += len(refs)
	}
	span.SetAttributes(attribute.Int("eshu.reference_count", total))
	return out, nil
}

func normalizeECRDigests(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, d := range raw {
		norm, ok := exposure.NormalizeSHA256Digest(d)
		if !ok {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

func cleanScopeIDs(scopeIDs []string) []string {
	seen := make(map[string]struct{}, len(scopeIDs))
	out := make([]string, 0, len(scopeIDs))
	for _, s := range scopeIDs {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func decodeECRRuntimeReferenceRow(
	row map[string]any,
	allowed map[string]struct{},
) (exposure.ECRRuntimeReference, bool) {
	digest, ok := exposure.NormalizeSHA256Digest(querycontract.StringVal(row, "image_digest"))
	if !ok {
		return exposure.ECRRuntimeReference{}, false
	}
	if _, want := allowed[digest]; !want {
		return exposure.ECRRuntimeReference{}, false
	}
	uid := strings.TrimSpace(querycontract.StringVal(row, "workload_uid"))
	if uid == "" {
		return exposure.ECRRuntimeReference{}, false
	}
	var kind exposure.ECRRuntimeRefKind
	switch strings.TrimSpace(querycontract.StringVal(row, "kind")) {
	case string(exposure.ECRRuntimeRefECSTask):
		kind = exposure.ECRRuntimeRefECSTask
	case string(exposure.ECRRuntimeRefLambda):
		kind = exposure.ECRRuntimeRefLambda
	case string(exposure.ECRRuntimeRefKubernetes), "KubernetesWorkload":
		kind = exposure.ECRRuntimeRefKubernetes
	default:
		return exposure.ECRRuntimeReference{}, false
	}
	state := strings.ToUpper(strings.TrimSpace(querycontract.StringVal(row, "state")))
	_, inactive := ecrRuntimeInactiveStates[state]
	return exposure.ECRRuntimeReference{
		Kind:              kind,
		WorkloadUID:       uid,
		ImageDigest:       digest,
		ImageRef:          strings.TrimSpace(querycontract.StringVal(row, "image_ref")),
		Active:            !inactive,
		Retracted:         querycontract.BoolVal(row, "retracted"),
		ExposureTier:      internetexposure.ExposureTier(strings.TrimSpace(querycontract.StringVal(row, "exposure_tier"))),
		OpenInternetPorts: decodeOpenInternetPorts(row["open_internet_ports"]),
	}, true
}

func decodeOpenInternetPorts(raw any) []int {
	var ports []int
	appendPort := func(v any) {
		switch p := v.(type) {
		case int:
			ports = append(ports, p)
		case int32:
			ports = append(ports, int(p))
		case int64:
			ports = append(ports, int(p))
		case float64:
			ports = append(ports, int(p))
		case float32:
			ports = append(ports, int(p))
		}
	}
	switch values := raw.(type) {
	case []any:
		for _, v := range values {
			appendPort(v)
		}
	case []int:
		ports = append(ports, values...)
	case []int64:
		for _, v := range values {
			ports = append(ports, int(v))
		}
	case []int32:
		for _, v := range values {
			ports = append(ports, int(v))
		}
	}
	return internetexposure.NormalizeOpenInternetPorts(ports)
}
