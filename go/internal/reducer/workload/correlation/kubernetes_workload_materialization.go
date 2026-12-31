// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// KubernetesWorkloadMaterializationDomainDefinition returns the additive
// definition for live KubernetesWorkload node materialization. It is additive
// (not part of DefaultDomainDefinitions) because the handler requires an
// explicitly wired KubernetesWorkloadNodeWriter and FactLoader; registering it
// without them would silently drop every intent. The live-workload edge slice
// (#388 PR3) joins against the nodes this domain commits. See issue #388 and
// #388.
func KubernetesWorkloadMaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainKubernetesWorkloadMaterialization,
		Summary: "materialize kubernetes_live.pod_template facts into canonical KubernetesWorkload graph nodes",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "kubernetes_workload_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// kubernetesWorkloadEvidenceSource tags KubernetesWorkload nodes written by this
// reducer so the prior-generation retract path (and the future edge projection)
// can scope its writes to reducer-owned live-workload materialization.
const kubernetesWorkloadEvidenceSource = "reducer/kubernetes-workloads"

// KubernetesWorkloadNodeWriter persists canonical KubernetesWorkload graph nodes
// from extracted node rows and retracts absent prior-generation workload nodes
// on complete and warning-gated partial cluster snapshots. Implementations MUST
// be idempotent by node uid (the collector-emitted object_id) so reducer
// retries and duplicate facts converge on one node rather than duplicating or
// fabricating graph state.
type KubernetesWorkloadNodeWriter interface {
	WriteKubernetesWorkloadNodes(ctx context.Context, rows []map[string]any, evidenceSource string) error
	RetractStaleKubernetesWorkloadNodes(ctx context.Context, clusterID, scopeID, generationID, maxSourceOrderKey, evidenceSource string) error
}

// KubernetesWorkloadMaterializationHandler reduces one live Kubernetes workload
// materialization follow-up into canonical KubernetesWorkload node writes. It
// loads the cluster scope generation's kubernetes_live.pod_template facts,
// projects them into deterministic node rows keyed by the collector-emitted
// object_id, and hands the bounded batch to the node writer.
//
// This handler is the live-workload node substrate that the #388 edge projection
// (PR3) joins against. It intentionally does not write edges: edges are resolved
// against these nodes in a separate, gated stage, mirroring how the AWS
// relationship edge projection (#805) joins against CloudResource nodes.
//
// After the canonical node write succeeds, the handler publishes the
// GraphProjectionKeyspaceKubernetesWorkloadUID /
// GraphProjectionPhaseCanonicalNodesCommitted readiness phase. The edge slice
// gates its projection on this phase, so edges never resolve against a
// generation whose nodes have not yet committed.
type KubernetesWorkloadMaterializationHandler struct {
	FactLoader load.FactLoader
	NodeWriter KubernetesWorkloadNodeWriter
	// PhasePublisher records the canonical-nodes-committed readiness phase that
	// gates the live-workload edge projection. A nil publisher is a no-op so the
	// additive domain stays safe to register before the edge slice is wired.
	PhasePublisher readiness.PhasePublisher
	// PresenceWriter records uid-exact endpoint presence for committed
	// KubernetesWorkload nodes so the cross-scope secrets/IAM projection gate can
	// prove a specific node committed (issue #1380). It is nil unless the
	// secrets/IAM graph projection feature is enabled, so the default hot path
	// carries no extra write.
	PresenceWriter readiness.EndpointPresenceWriter
	// Instruments records the nodes-materialized counter. Nil-safe.
	Instruments *telemetry.Instruments
}

// Handle executes one live Kubernetes workload materialization intent.
func (h KubernetesWorkloadMaterializationHandler) Handle(
	ctx context.Context,
	intent reducercontract.Intent,
) (reducercontract.Result, error) {
	totalStart := clock.System().Now()
	if intent.Domain != reducercontract.DomainKubernetesWorkloadMaterialization {
		return reducercontract.Result{}, fmt.Errorf(
			"kubernetes workload materialization handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("kubernetes workload materialization fact loader is required")
	}
	if h.NodeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("kubernetes workload materialization node writer is required")
	}

	reconcileComplete, _ := intent.Payload["reconcile_complete"].(bool)
	clusterID, _ := intent.Payload["cluster_id"].(string)
	clusterID = strings.TrimSpace(clusterID)
	if reconcileComplete && clusterID == "" {
		return reducercontract.Result{}, fmt.Errorf("reconcile complete kubernetes workload snapshot requires cluster_id")
	}

	inspectPartialWarnings := !reconcileComplete && clusterID != ""
	loadKinds := []string{cloud.KubernetesPodTemplateFactKind}
	if inspectPartialWarnings {
		loadKinds = append(loadKinds, cloud.KubernetesWarningFactKind)
	}

	loadStart := clock.System().Now()
	envelopes, err := load.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		loadKinds,
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load facts for kubernetes workload materialization: %w", err)
	}
	loadDuration := clock.System().Now().Sub(loadStart)

	extractStart := clock.System().Now()
	rows, quarantined, err := ExtractKubernetesWorkloadNodeRows(envelopes)
	if err != nil {
		// A non-decode error (transient fact-load or other fatal condition
		// factdecode.PartitionDecodeFailures did NOT quarantine) fails the whole intent so
		// the durable queue triages it correctly.
		return reducercontract.Result{}, err
	}
	var warnings []workloadCollectionWarning
	if inspectPartialWarnings {
		var warningQuarantined []decode.QuarantinedFact
		warnings, warningQuarantined, err = extractKubernetesWorkloadWarnings(envelopes)
		if err != nil {
			return reducercontract.Result{}, err
		}
		quarantined = append(quarantined, warningQuarantined...)
	}
	// Per-fact isolation: a malformed kubernetes_live.pod_template or
	// kubernetes_live.warning fact is quarantined as a visible input_invalid
	// dead-letter — counter + structured error log — while every valid fact
	// still materializes its node below, so one bad fact never stalls the
	// scope generation's node substrate (retraction fails closed whenever any
	// fact in the generation was quarantined).
	inputInvalidCount := decode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainKubernetesWorkloadMaterialization, intent.ScopeID, intent.GenerationID, quarantined)
	if err := validateWorkloadClusterID(clusterID, rows); err != nil {
		return reducercontract.Result{}, err
	}
	for _, row := range rows {
		row["scope_id"] = intent.ScopeID
		row["generation_id"] = intent.GenerationID
	}
	podTemplateFactCount := countPodTemplateFacts(envelopes)
	maxSourceOrderKey := workloadRetractOrderKeyFence(envelopes, intent.EnqueuedAt)
	extractDuration := clock.System().Now().Sub(extractStart)

	var writeDuration time.Duration
	if len(rows) > 0 {
		writeStart := clock.System().Now()
		if err := h.NodeWriter.WriteKubernetesWorkloadNodes(ctx, rows, kubernetesWorkloadEvidenceSource); err != nil {
			return reducercontract.Result{}, fmt.Errorf("write canonical kubernetes workload nodes: %w", err)
		}
		writeDuration = clock.System().Now().Sub(writeStart)

		// Record uid-exact presence for the committed KubernetesWorkload nodes so
		// the cross-scope secrets/IAM projection gate can prove these endpoints
		// exist. Flag-gated: a nil PresenceWriter (the default) makes this a no-op.
		if err := readiness.PublishEndpointPresence(
			ctx, h.PresenceWriter,
			readiness.KeyspaceKubernetesWorkloadUID, intent.ScopeID, rows, clock.System().Now().UTC(),
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("record kubernetes workload endpoint presence: %w", err)
		}
	}
	shouldRetract, reconciliationStatus := decideWorkloadReconciliation(
		reconcileComplete,
		clusterID,
		len(rows),
		inputInvalidCount,
		warnings,
	)
	if shouldRetract {
		retractStart := clock.System().Now()
		if err := h.NodeWriter.RetractStaleKubernetesWorkloadNodes(
			ctx,
			clusterID,
			intent.ScopeID,
			intent.GenerationID,
			maxSourceOrderKey,
			kubernetesWorkloadEvidenceSource,
		); err != nil {
			return reducercontract.Result{}, fmt.Errorf("retract stale canonical kubernetes workload nodes: %w", err)
		}
		writeDuration += clock.System().Now().Sub(retractStart)
	}

	// Publish the canonical-nodes-committed readiness phase only after the node
	// write succeeds (or is a legitimate no-op for an empty generation). The edge
	// slice gates its projection on this phase: publishing before a successful
	// write would let edges resolve against nodes that never committed, and not
	// publishing on an empty generation would block the edge slice forever.
	phasePublishStart := clock.System().Now()
	if err := readiness.PublishIntentGraphPhase(
		ctx,
		h.PhasePublisher,
		intent,
		readiness.KeyspaceKubernetesWorkloadUID,
		readiness.PhaseCanonicalNodesCommitted,
		clock.System().Now().UTC(),
	); err != nil {
		return reducercontract.Result{}, fmt.Errorf("publish canonical kubernetes workload nodes phase: %w", err)
	}
	phasePublishDuration := clock.System().Now().Sub(phasePublishStart)

	h.recordNodesMaterialized(ctx, len(rows))
	logKubernetesWorkloadMaterializationCompleted(ctx, kubernetesWorkloadMaterializationTiming{
		intent:               intent,
		factCount:            podTemplateFactCount,
		nodeCount:            len(rows),
		reconciliation:       reconciliationStatus,
		loadDuration:         loadDuration,
		extractDuration:      extractDuration,
		writeDuration:        writeDuration,
		phasePublishDuration: phasePublishDuration,
		totalDuration:        clock.System().Now().Sub(totalStart),
	})

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainKubernetesWorkloadMaterialization,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d canonical kubernetes workload node(s) from %d pod-template fact(s); %d input_invalid fact(s) quarantined; reconciliation=%s",
			len(rows),
			podTemplateFactCount,
			inputInvalidCount,
			reconciliationStatus,
		),
		CanonicalWrites: len(rows),
		SubSignals:      decode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// recordNodesMaterialized emits the KubernetesWorkloadNodes counter so an
// operator can see how many live-workload nodes one generation committed, which
// is the substrate the later edge slice resolves against. A zero count for a
// non-empty generation is itself a signal (every pod template lacked an
// object_id), so the counter is recorded even when no rows materialized.
func (h KubernetesWorkloadMaterializationHandler) recordNodesMaterialized(ctx context.Context, count int) {
	if h.Instruments == nil || h.Instruments.KubernetesWorkloadNodes == nil {
		return
	}
	h.Instruments.KubernetesWorkloadNodes.Add(ctx, int64(count), metric.WithAttributes(
		telemetry.AttrDomain(string(reducercontract.DomainKubernetesWorkloadMaterialization)),
	))
}

// ExtractKubernetesWorkloadNodeRows projects kubernetes_live.pod_template fact
// envelopes into deterministic KubernetesWorkload node rows keyed by the stable
// collector-emitted object_id. Each fact is decoded through the factschema
// seam, so a payload missing the required object_id key is quarantined as a
// per-fact input_invalid dead-letter (returned in the []factdecode.QuarantinedFact slice)
// rather than fabricating a node with an empty-string uid OR aborting the
// whole batch: every valid fact still projects. Rows are deduplicated by
// object_id so duplicate facts (retries, overlapping snapshots) converge on a
// single node; tombstoned pod templates (a deleted workload no longer
// running) are dropped rather than asserting a phantom node. The returned
// rows are sorted by uid for deterministic batch output. Mirrors
// ExtractGCPCloudResourceNodeRows (gcp_resource_materialization.go).
func ExtractKubernetesWorkloadNodeRows(envelopes []facts.Envelope) ([]map[string]any, []decode.QuarantinedFact, error) {
	if len(envelopes) == 0 {
		return nil, nil, nil
	}

	var quarantined []decode.QuarantinedFact
	byUID := make(map[string]map[string]any, len(envelopes))
	for _, env := range envelopes {
		if env.FactKind != cloud.KubernetesPodTemplateFactKind {
			continue
		}
		// A tombstoned live workload no longer runs, so it materializes no node;
		// reading it would assert a graph node for a workload that no longer exists.
		if env.IsTombstone {
			continue
		}
		row, uid, ok, err := kubernetesWorkloadNodeRow(env)
		if err != nil {
			q, isQuarantine, fatal := decode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if !ok {
			continue
		}
		// #5007 Stage 1: the max-source_order_key contributor wins (latest
		// observation, source_fact_id tie-break), not the last fact by slice
		// order, so within-scope duplicate-uid resolution uses the identical
		// rule the owner ledger applies across scopes.
		if payload.PreferMaxSourceOrderKey(byUID[uid], row) {
			byUID[uid] = row
		}
	}

	if len(byUID) == 0 {
		return nil, quarantined, nil
	}

	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)

	rows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		rows = append(rows, byUID[uid])
	}
	return rows, quarantined, nil
}

// kubernetesWorkloadNodeRow builds one KubernetesWorkload node row from a
// pod-template fact envelope, decoding the payload through the factschema
// seam. It returns ok=false (with a nil error) only for a decoded-but-empty
// object_id (present-but-empty is a valid decode, distinct from an absent
// required key, which the decode seam already rejects as a classified error).
// The node uid is the object_id exactly; the raw Kubernetes metadata.uid is
// carried as the workload_uid property only, never the node identity (the
// object_id already folds metadata.uid into its identity tuple).
func kubernetesWorkloadNodeRow(env facts.Envelope) (map[string]any, string, bool, error) {
	podTemplate, err := schema.DecodeKubernetesLivePodTemplate(env)
	if err != nil {
		return nil, "", false, err
	}

	objectID := podTemplate.ObjectID
	if objectID == "" {
		return nil, "", false, nil
	}
	row := map[string]any{
		"uid":                       objectID,
		"cluster_id":                payload.DerefString(podTemplate.ClusterID),
		"namespace":                 payload.DerefString(podTemplate.Namespace),
		"name":                      payload.DerefString(podTemplate.Name),
		"workload_uid":              payload.DerefString(podTemplate.WorkloadUID),
		"group_version_resource":    payload.DerefString(podTemplate.GroupVersionResource),
		"service_account":           payload.DerefString(podTemplate.ServiceAccount),
		"image_refs":                payload.UniqueSortedStrings(podTemplate.ImageRefs),
		"selector":                  flattenSelectorMap(podTemplate.Selector),
		"correlation_anchors":       payload.UniqueSortedStrings(podTemplate.CorrelationAnchors),
		"source_fact_id":            env.FactID,
		"stable_fact_key":           env.StableFactKey,
		"source_system":             env.SourceRef.SourceSystem,
		"source_record_id":          env.SourceRef.SourceRecordID,
		"source_confidence":         string(env.SourceConfidence),
		"collector_kind":            env.CollectorKind,
		payload.SourceOrderKeyField: payload.SourceOrderKey(env),
	}
	return row, objectID, true, nil
}

// flattenSelectorMap renders a pod-template label selector map into a
// deterministic sorted slice of "key=value" strings. Graph property values
// must be scalar or a homogeneous list, so the selector map is flattened
// rather than stored as a map. The order is sorted so retries and
// reprojections produce a byte-stable row.
func flattenSelectorMap(selector map[string]string) []string {
	if len(selector) == 0 {
		return nil
	}
	pairs := make([]string, 0, len(selector))
	for key, value := range selector {
		if key = strings.TrimSpace(key); key != "" {
			pairs = append(pairs, key+"="+value)
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	sort.Strings(pairs)
	return pairs
}

// workloadRetractOrderKeyFence computes the monotonic upper-bound order key for
// complete-snapshot prior-generation retraction. Using the fixed-width UTC
// timestamp layout followed by "}" (ASCII 0x7D > "|" 0x7C in SourceOrderKey)
// retracts every node observed at or before maxObservedAt regardless of FactID
// while protecting any node written by a strictly newer generation (ObservedAt
// > maxObservedAt) from a late stale-generation replay. Empty snapshots fall
// back to intentEnqueuedAt when non-zero; an empty string leaves the fence open
// only when neither facts nor intent carry a timestamp.
func workloadRetractOrderKeyFence(envelopes []facts.Envelope, intentEnqueuedAt time.Time) string {
	var maxObserved time.Time
	for _, env := range envelopes {
		if env.FactKind != cloud.KubernetesPodTemplateFactKind || env.IsTombstone {
			continue
		}
		if env.ObservedAt.After(maxObserved) {
			maxObserved = env.ObservedAt
		}
	}
	if !maxObserved.IsZero() {
		return maxObserved.UTC().Format(payload.SourceOrderKeyTimestampLayout) + "}"
	}
	if !intentEnqueuedAt.IsZero() {
		return intentEnqueuedAt.UTC().Format(payload.SourceOrderKeyTimestampLayout) + "}"
	}
	return ""
}

type workloadCollectionWarning struct {
	clusterID     string
	reason        string
	resourceScope string
}

// nonWorkloadPartialWarningScopes is the closed allowlist of bare
// kubernetes_live collector warning resource_scope values emitted by
// eshu-collector-kubernetes-live whose RBAC denial, unavailability, or partial
// list cannot affect kubernetes_live.pod_template completeness. All seven
// workload scopes (pods, deployments, replicasets, statefulsets, daemonsets,
// jobs, cronjobs), namespaces, blank scopes, and unknown scopes are
// intentionally absent so partial-snapshot retraction fails closed.
var nonWorkloadPartialWarningScopes = map[string]struct{}{
	"applications":                 {},
	"applicationsets":              {},
	"appprojects":                  {},
	"clusterrolebindings":          {},
	"clusterroles":                 {},
	"clustersecretstores":          {},
	"compositeresourcedefinitions": {},
	"configmaps":                   {},
	"configurations":               {},
	"crossplane_claims":            {},
	"crossplane_composites":        {},
	"crossplane_managed_resources": {},
	"ec2nodeclasses":               {},
	"externalsecrets":              {},
	"gateways":                     {},
	"grafanadashboards":            {},
	"grafanafolders":               {},
	"grpcroutes":                   {},
	"helmreleases":                 {},
	"horizontalpodautoscalers":     {},
	"httproutes":                   {},
	"ingresses":                    {},
	"kustomizations":               {},
	"networkpolicies":              {},
	"nodepools":                    {},
	"nodes":                        {},
	"persistentvolumeclaims":       {},
	"persistentvolumes":            {},
	"poddisruptionbudgets":         {},
	"providerconfigs":              {},
	"rolebindings":                 {},
	"roles":                        {},
	"secretproviderclasses":        {},
	"secretstores":                 {},
	"serviceaccounts":              {},
	"services":                     {},
}

// nonWorkloadPartialWarningGroupResources is the closed allowlist of canonical
// "<group>/<resource>" pairs accepted when a warning resource_scope uses the
// SDK's "<group>/<version>/<resource>" token shape. Standard workload groups
// (core/pods, apps/deployments, apps/replicasets, apps/statefulsets,
// apps/daemonsets, batch/jobs, batch/cronjobs), core/namespaces, and unknown
// API groups are excluded and fail closed.
var nonWorkloadPartialWarningGroupResources = map[string]struct{}{
	"apiextensions.crossplane.io/compositeresourcedefinitions": {},
	"argoproj.io/applications":                                 {},
	"argoproj.io/applicationsets":                              {},
	"argoproj.io/appprojects":                                  {},
	"autoscaling/horizontalpodautoscalers":                     {},
	"core/configmaps":                                          {},
	"core/nodes":                                               {},
	"core/persistentvolumeclaims":                              {},
	"core/persistentvolumes":                                   {},
	"core/serviceaccounts":                                     {},
	"core/services":                                            {},
	"external-secrets.io/clustersecretstores":                  {},
	"external-secrets.io/externalsecrets":                      {},
	"external-secrets.io/secretstores":                         {},
	"gateway.networking.k8s.io/gateways":                       {},
	"gateway.networking.k8s.io/grpcroutes":                     {},
	"gateway.networking.k8s.io/httproutes":                     {},
	"grafana.integreatly.org/grafanadashboards":                {},
	"grafana.integreatly.org/grafanafolders":                   {},
	"helm.toolkit.fluxcd.io/helmreleases":                      {},
	"karpenter.k8s.aws/ec2nodeclasses":                         {},
	"karpenter.sh/nodepools":                                   {},
	"kustomize.toolkit.fluxcd.io/kustomizations":               {},
	"networking.k8s.io/ingresses":                              {},
	"networking.k8s.io/networkpolicies":                        {},
	"pkg.crossplane.io/configurations":                         {},
	"policy/poddisruptionbudgets":                              {},
	"rbac.authorization.k8s.io/clusterrolebindings":            {},
	"rbac.authorization.k8s.io/clusterroles":                   {},
	"rbac.authorization.k8s.io/rolebindings":                   {},
	"rbac.authorization.k8s.io/roles":                          {},
	"secrets-store.csi.x-k8s.io/secretproviderclasses":         {},
}

func validateWorkloadClusterID(clusterID string, rows []map[string]any) error {
	if clusterID == "" {
		return nil
	}
	for _, row := range rows {
		rowClusterID, _ := row["cluster_id"].(string)
		if strings.TrimSpace(rowClusterID) != clusterID {
			return fmt.Errorf(
				"kubernetes workload snapshot cluster_id %q does not match row cluster_id %q",
				clusterID,
				strings.TrimSpace(rowClusterID),
			)
		}
	}
	return nil
}

func countPodTemplateFacts(envelopes []facts.Envelope) int {
	count := 0
	for _, env := range envelopes {
		if env.FactKind == cloud.KubernetesPodTemplateFactKind {
			count++
		}
	}
	return count
}

func extractKubernetesWorkloadWarnings(
	envelopes []facts.Envelope,
) ([]workloadCollectionWarning, []decode.QuarantinedFact, error) {
	var warnings []workloadCollectionWarning
	var quarantined []decode.QuarantinedFact
	for _, env := range envelopes {
		if env.FactKind != cloud.KubernetesWarningFactKind || env.IsTombstone {
			continue
		}
		decoded, err := schema.DecodeKubernetesLiveWarning(env)
		if err != nil {
			q, isQuarantine, fatal := decode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		warnings = append(warnings, workloadCollectionWarning{
			clusterID:     strings.TrimSpace(decoded.ClusterID),
			reason:        strings.TrimSpace(decoded.Reason),
			resourceScope: strings.TrimSpace(payload.DerefString(decoded.ResourceScope)),
		})
	}
	return warnings, quarantined, nil
}

func decideWorkloadReconciliation(
	reconcileComplete bool,
	clusterID string,
	rowCount int,
	inputInvalidCount int,
	warnings []workloadCollectionWarning,
) (bool, string) {
	if reconcileComplete {
		if inputInvalidCount > 0 {
			return false, "suppressed_input_invalid"
		}
		return true, "applied"
	}
	if clusterID == "" || rowCount == 0 {
		return false, "not_requested"
	}
	if inputInvalidCount > 0 {
		return false, "suppressed_input_invalid"
	}
	if len(warnings) == 0 {
		return false, "not_requested"
	}
	if !canRetractPartialWorkloads(clusterID, warnings) {
		return false, "suppressed_partial_warning"
	}
	return true, "applied_partial"
}

func canRetractPartialWorkloads(clusterID string, warnings []workloadCollectionWarning) bool {
	if len(warnings) == 0 {
		return false
	}
	for _, w := range warnings {
		if !warningAllowsPartialWorkloadRetract(clusterID, w) {
			return false
		}
	}
	return true
}

func warningAllowsPartialWorkloadRetract(clusterID string, w workloadCollectionWarning) bool {
	// Every warning in a partial cluster snapshot must belong to this exact
	// cluster before it can authorize retraction of this cluster's workloads.
	if w.clusterID != clusterID {
		return false
	}
	// invalid_owner_reference is emitted by the live collector only after
	// emitting the workload's pod_template fact (for an unindexed controller
	// kind on an owner edge), so it never omits a KubernetesWorkload node.
	if w.reason == "invalid_owner_reference" {
		return true
	}
	return warningScopeIsAllowedNonWorkload(w.resourceScope)
}

func warningScopeIsAllowedNonWorkload(scope string) bool {
	if scope == "" {
		return false
	}
	if !strings.Contains(scope, "/") {
		_, allowed := nonWorkloadPartialWarningScopes[scope]
		return allowed
	}
	parts := strings.Split(scope, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return false
	}
	_, allowed := nonWorkloadPartialWarningGroupResources[parts[0]+"/"+parts[2]]
	return allowed
}

// kubernetesWorkloadMaterializationTiming groups stage durations so the
// completion log can identify whether live-workload node work is fact loading,
// extraction, or graph backend time.
type kubernetesWorkloadMaterializationTiming struct {
	intent               reducercontract.Intent
	factCount            int
	nodeCount            int
	reconciliation       string
	loadDuration         time.Duration
	extractDuration      time.Duration
	writeDuration        time.Duration
	phasePublishDuration time.Duration
	totalDuration        time.Duration
}

func logKubernetesWorkloadMaterializationCompleted(
	ctx context.Context,
	timing kubernetesWorkloadMaterializationTiming,
) {
	slog.InfoContext(
		ctx, "kubernetes workload materialization completed",
		log.ScopeID(timing.intent.ScopeID),
		log.GenerationID(timing.intent.GenerationID),
		log.Domain(string(timing.intent.Domain)),
		slog.Int("fact_count", timing.factCount),
		slog.Int("node_count", timing.nodeCount),
		slog.String("reconciliation", timing.reconciliation),
		slog.Float64("load_facts_duration_seconds", timing.loadDuration.Seconds()),
		slog.Float64("extract_duration_seconds", timing.extractDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.writeDuration.Seconds()),
		slog.Float64("phase_publish_duration_seconds", timing.phasePublishDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}
