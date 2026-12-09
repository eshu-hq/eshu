// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// FactKinds returns the kubernetes_live fact kinds the domain reads.
func FactKinds() []string {
	return []string{
		cloud.KubernetesExternalSecretFactKind,
		cloud.KubernetesGatewayRouteFactKind,
		cloud.KubernetesGitOpsApplicationFactKind,
		cloud.KubernetesIngressFactKind,
		cloud.KubernetesNamespaceFactKind,
		cloud.KubernetesNodeFactKind,
		cloud.KubernetesPersistentVolumeClaimFactKind,
		cloud.KubernetesPersistentVolumeFactKind,
		cloud.KubernetesPodTemplateFactKind,
		cloud.KubernetesRelationshipFactKind,
		cloud.KubernetesSecretMetadataFactKind,
		cloud.KubernetesServiceFactKind,
	}
}

// Snapshot is one generation's topology: node rows per label, resolved edge
// rows, the uids of every observed edge source (for a partial-snapshot
// retract), and the references that resolved to no edge.
type Snapshot struct {
	// Nodes maps a node label to its rows, sorted by uid.
	Nodes map[string][]map[string]any
	// Edges are the resolved edge rows, sorted by type, source, then target.
	Edges []map[string]any
	// Sources maps each edge source label to the uids observed this
	// generation, sorted.
	Sources map[string][]string
	// Skipped counts references that produced no edge, by skip reason.
	Skipped map[string]int
	// Quarantined lists malformed facts that projected nothing.
	Quarantined []factdecode.QuarantinedFact
	// Bridge carries the per-generation identity the cross-domain bridge
	// resolver joins on beyond the node rows.
	Bridge BridgeInputs
}

// workloadRefs are the name references a pod-template fact carries.
type workloadRefs struct {
	cluster, namespace, nodeName string
	secretRefs, pvcRefs          []string
	// name is the workload name; argo is its Argo CD application reference.
	name string
	argo argoAppRef
}

// routeRefs are the backend and TLS references an Ingress or route carries.
type routeRefs struct {
	namespace    string
	backends     []nsName
	tlsNamespace string
	tlsSecrets   []string
}

type nsName struct{ namespace, name string }

type pvInfo struct{ driver, handle string }

// builder accumulates one generation's decoded facts.
type builder struct {
	nodes         map[string]map[string]nodeRow
	workloads     map[string]workloadRefs
	argoApps      map[string]struct{}
	namespaceEnvs map[nsName]string
	ingresses     map[string]routeRefs
	routes        map[string]routeRefs
	targets       map[string]nsName
	relationships []relationship
	pvByName      map[string][]pvInfo
	quarantined   []factdecode.QuarantinedFact
}

type nodeRow struct {
	row      map[string]any
	orderKey string
}

type relationship struct{ kind, from, to string }

// Build decodes one generation's kubernetes_live facts into a Snapshot.
// Tombstoned facts project nothing. A malformed fact is quarantined and every
// valid fact still projects; only a fatal decode error (an unsupported schema
// major) fails the build.
func Build(envelopes []facts.Envelope) (Snapshot, error) {
	b := &builder{
		nodes:     map[string]map[string]nodeRow{},
		workloads: map[string]workloadRefs{},
		argoApps:  map[string]struct{}{},
		ingresses: map[string]routeRefs{},
		routes:    map[string]routeRefs{},
		targets:   map[string]nsName{},
		pvByName:  map[string][]pvInfo{},
	}
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		if err := b.add(env); err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return Snapshot{}, fatal
			}
			if isQuarantine {
				b.quarantined = append(b.quarantined, q)
			}
		}
	}
	b.fillPVCVolumes()
	return b.snapshot(), nil
}

func (b *builder) add(env facts.Envelope) error {
	switch env.FactKind {
	case cloud.KubernetesPodTemplateFactKind:
		return b.addPodTemplate(env)
	case cloud.KubernetesServiceFactKind:
		return b.addService(env)
	case cloud.KubernetesIngressFactKind:
		return b.addIngress(env)
	case cloud.KubernetesNamespaceFactKind:
		return b.addNamespace(env)
	case cloud.KubernetesNodeFactKind:
		return b.addNode(env)
	case cloud.KubernetesPersistentVolumeClaimFactKind:
		return b.addPVC(env)
	case cloud.KubernetesPersistentVolumeFactKind:
		return b.addPV(env)
	case cloud.KubernetesSecretMetadataFactKind:
		return b.addSecret(env)
	case cloud.KubernetesExternalSecretFactKind:
		return b.addExternalSecret(env)
	case cloud.KubernetesGatewayRouteFactKind:
		return b.addGatewayRoute(env)
	case cloud.KubernetesGitOpsApplicationFactKind:
		return b.addGitOpsApplication(env)
	case cloud.KubernetesRelationshipFactKind:
		return b.addRelationship(env)
	}
	return nil
}

func (b *builder) addPodTemplate(env facts.Envelope) error {
	p, err := schemadecode.DecodeKubernetesLivePodTemplate(env)
	if err != nil {
		return err
	}
	uid := strings.TrimSpace(p.ObjectID)
	if uid == "" {
		return nil
	}
	b.workloads[uid] = workloadRefs{
		cluster:    deref(p.ClusterID),
		namespace:  deref(p.Namespace),
		nodeName:   deref(p.NodeName),
		secretRefs: sortedUnique(p.SecretRefs),
		pvcRefs:    sortedUnique(p.PVCRefs),
		name:       deref(p.Name),
		argo:       argoAppRefFrom(p.Annotations, p.Labels),
	}
	return nil
}

func (b *builder) addService(env facts.Envelope) error {
	svc, err := schemadecode.DecodeKubernetesLiveService(env)
	if err != nil {
		return err
	}
	b.putNode(env, serviceLabel, common{svc.ObjectID, svc.ClusterID, svc.Namespace, svc.Name, svc.UID}, map[string]any{
		"service_type":            optional(svc.Type),
		"cluster_ip":              optional(svc.ClusterIP),
		"selector":                flattenSelector(svc.Selector),
		"load_balancer_hostnames": sortedUnique(svc.LoadBalancerIngresses),
	})
	return nil
}

func (b *builder) addIngress(env facts.Envelope) error {
	ing, err := schemadecode.DecodeKubernetesLiveIngress(env)
	if err != nil {
		return err
	}
	uid := b.putNode(env, ingressLabel, common{ing.ObjectID, ing.ClusterID, ing.Namespace, ing.Name, ing.UID}, map[string]any{
		"ingress_class":           optional(ing.IngressClass),
		"hostnames":               sortedUnique(ing.Hostnames),
		"load_balancer_hostnames": sortedUnique(ing.LoadBalancerIngresses),
		"tls_secret_names":        sortedUnique(ing.TLSSecretNames),
	})
	if uid == "" {
		return nil
	}
	namespace := deref(ing.Namespace)
	refs := routeRefs{namespace: namespace, tlsNamespace: namespace, tlsSecrets: sortedUnique(ing.TLSSecretNames)}
	for _, path := range ing.Paths {
		if name := deref(path.BackendService); name != "" {
			refs.backends = append(refs.backends, nsName{namespace, name})
		}
	}
	b.ingresses[uid] = refs
	return nil
}

func (b *builder) addGatewayRoute(env facts.Envelope) error {
	r, err := schemadecode.DecodeKubernetesLiveGatewayRoute(env)
	if err != nil {
		return err
	}
	uid := b.putNode(env, gatewayRouteLabel, common{r.ObjectID, r.ClusterID, r.Namespace, r.Name, r.UID}, map[string]any{
		"route_kind":              optional(r.RouteKind),
		"gateway_class_name":      optional(r.GatewayClassName),
		"hostnames":               sortedUnique(r.Hostnames),
		"load_balancer_hostnames": sortedUnique(r.LoadBalancerIngresses),
		"tls_secret_names":        sortedUnique(r.TLSSecretNames),
	})
	if uid == "" {
		return nil
	}
	namespace := deref(r.Namespace)
	refs := routeRefs{namespace: namespace, tlsSecrets: sortedUnique(r.TLSSecretNames)}
	for _, ref := range r.BackendRefs {
		// Only core Service backends route to a KubernetesService node.
		if group := deref(ref.Group); group != "" && group != "core" {
			continue
		}
		if kind := deref(ref.Kind); kind != "" && kind != "Service" {
			continue
		}
		name := deref(ref.Name)
		if name == "" {
			continue
		}
		ns := deref(ref.Namespace)
		if ns == "" {
			ns = namespace
		}
		refs.backends = append(refs.backends, nsName{ns, name})
	}
	// TLS certificateRefs live on the parent Gateway listeners, in the
	// Gateway's namespace. Resolve them only when every parent sits in one
	// namespace; otherwise the namespace is ambiguous and no edge is written.
	refs.tlsNamespace = singleParentNamespace(namespace, r.ParentRefs)
	b.routes[uid] = refs
	return nil
}

func (b *builder) addNode(env facts.Envelope) error {
	n, err := schemadecode.DecodeKubernetesLiveNode(env)
	if err != nil {
		return err
	}
	b.putNode(env, nodeLabel, common{n.ObjectID, n.ClusterID, nil, n.Name, n.UID}, map[string]any{
		"provider_id":       optional(n.ProviderID),
		"instance_id":       optionalString(instanceIDFromProviderID(deref(n.ProviderID))),
		"availability_zone": optional(n.Zone),
		"region":            optional(n.Region),
		"instance_type":     optional(n.InstanceType),
		"nodegroup":         optional(n.Nodegroup),
	})
	return nil
}

func (b *builder) addPVC(env facts.Envelope) error {
	pvc, err := schemadecode.DecodeKubernetesLivePersistentVolumeClaim(env)
	if err != nil {
		return err
	}
	b.putNode(env, pvcLabel, common{pvc.ObjectID, pvc.ClusterID, pvc.Namespace, pvc.Name, pvc.UID}, map[string]any{
		"storage_class": optional(pvc.StorageClass),
		"volume_name":   optional(pvc.VolumeName),
		"phase":         optional(pvc.Phase),
	})
	return nil
}

func (b *builder) addPV(env facts.Envelope) error {
	pv, err := schemadecode.DecodeKubernetesLivePersistentVolume(env)
	if err != nil {
		return err
	}
	if name := deref(pv.Name); name != "" {
		b.pvByName[name] = append(b.pvByName[name], pvInfo{deref(pv.CSIDriver), deref(pv.CSIVolumeHandle)})
	}
	return nil
}

func (b *builder) addSecret(env facts.Envelope) error {
	sec, err := schemadecode.DecodeKubernetesLiveSecretMetadata(env)
	if err != nil {
		return err
	}
	// Metadata only: the type and how the Secret was observed. Data, key
	// names, and annotations never reach the graph.
	b.putNode(env, secretLabel, common{sec.ObjectID, sec.ClusterID, sec.Namespace, sec.Name, sec.UID}, map[string]any{
		"secret_type":        optional(sec.SecretType),
		"observation_source": sec.ObservationSource,
	})
	return nil
}

func (b *builder) addExternalSecret(env facts.Envelope) error {
	es, err := schemadecode.DecodeKubernetesLiveExternalSecret(env)
	if err != nil {
		return err
	}
	remoteKeys := make([]string, 0, len(es.RemoteRefs))
	for _, ref := range es.RemoteRefs {
		remoteKeys = append(remoteKeys, deref(ref.RemoteKey))
	}
	uid := b.putNode(env, externalSecretLabel, common{es.ObjectID, es.ClusterID, es.Namespace, es.Name, es.UID}, map[string]any{
		"source_kind":        optional(es.SourceKind),
		"provider":           optional(es.Provider),
		"store_name":         optional(es.StoreName),
		"store_kind":         optional(es.StoreKind),
		"target_secret_name": optional(es.TargetSecretName),
		"remote_keys":        sortedUnique(remoteKeys),
	})
	if target := deref(es.TargetSecretName); uid != "" && target != "" {
		b.targets[uid] = nsName{deref(es.Namespace), target}
	}
	return nil
}

func (b *builder) addGitOpsApplication(env facts.Envelope) error {
	app, err := schemadecode.DecodeKubernetesLiveGitOpsApplication(env)
	if err != nil {
		return err
	}
	uid := b.putNode(env, gitOpsApplicationLabel, common{app.ObjectID, app.ClusterID, app.Namespace, app.Name, app.UID}, map[string]any{
		"controller_kind": optional(app.ControllerKind),
		// Fail closed: a URL that may still carry a credential is dropped.
		"repo_url":              optionalString(objects.StripURLCredentials(deref(app.RepoURL))),
		"path":                  optional(app.Path),
		"target_revision":       optional(app.TargetRevision),
		"destination_namespace": optional(app.DestinationNamespace),
		"tracking_id":           optional(app.TrackingID),
		"project":               optional(app.Project),
		"sync_status":           optional(app.SyncStatus),
		"health_status":         optional(app.HealthStatus),
	})
	if uid != "" && isArgoApplicationGVR(deref(app.GroupVersionResource)) {
		b.argoApps[uid] = struct{}{}
	}
	return nil
}

func (b *builder) addRelationship(env facts.Envelope) error {
	rel, err := schemadecode.DecodeKubernetesLiveRelationship(env)
	if err != nil {
		return err
	}
	from, to := strings.TrimSpace(rel.FromObjectID), strings.TrimSpace(rel.ToObjectID)
	if from == "" || to == "" {
		return nil
	}
	b.relationships = append(b.relationships, relationship{strings.TrimSpace(rel.RelationshipType), from, to})
	return nil
}

// fillPVCVolumes copies the CSI driver and volume handle of the bound
// PersistentVolume onto each claim. A PV name claimed by two facts is
// ambiguous, so the claim keeps nil CSI fields.
func (b *builder) fillPVCVolumes() {
	for uid, entry := range b.nodes[pvcLabel] {
		volume, _ := entry.row["volume_name"].(string)
		pvs := b.pvByName[volume]
		entry.row["csi_driver"], entry.row["csi_volume_handle"] = nil, nil
		if len(pvs) == 1 {
			entry.row["csi_driver"] = optionalString(pvs[0].driver)
			entry.row["csi_volume_handle"] = optionalString(pvs[0].handle)
		}
		b.nodes[pvcLabel][uid] = entry
	}
}

// common is the identity every topology node row carries.
type common struct {
	objectID                 string
	cluster, namespace, name *string
	objectUID                *string
}

// putNode records one node row and returns its uid, or "" for a blank
// object_id. Two facts for one uid keep the latest observation, with the fact
// id as the tie-break, so the result never depends on load order.
func (b *builder) putNode(env facts.Envelope, label string, c common, extra map[string]any) string {
	uid := strings.TrimSpace(c.objectID)
	if uid == "" {
		return ""
	}
	row := map[string]any{
		"uid":            uid,
		"cluster_id":     deref(c.cluster),
		"namespace":      deref(c.namespace),
		"name":           deref(c.name),
		"object_uid":     optional(c.objectUID),
		"source_fact_id": env.FactID,
	}
	for key, value := range extra {
		row[key] = value
	}
	orderKey := env.ObservedAt.UTC().Format("2006-01-02T15:04:05.000000000Z") + "\x00" + env.FactID
	if b.nodes[label] == nil {
		b.nodes[label] = map[string]nodeRow{}
	}
	if prior, ok := b.nodes[label][uid]; ok && prior.orderKey >= orderKey {
		return uid
	}
	b.nodes[label][uid] = nodeRow{row: row, orderKey: orderKey}
	return uid
}

func (b *builder) snapshot() Snapshot {
	out := Snapshot{
		Nodes:       map[string][]map[string]any{},
		Sources:     map[string][]string{},
		Skipped:     map[string]int{},
		Quarantined: b.quarantined,
	}
	for label, byUID := range b.nodes {
		uids := sortedKeys(byUID)
		rows := make([]map[string]any, 0, len(uids))
		for _, uid := range uids {
			rows = append(rows, byUID[uid].row)
		}
		out.Nodes[label] = rows
	}
	resolver := newEdgeResolver(b, out.Skipped)
	out.Edges = resolver.resolve()
	out.Bridge = b.bridgeInputs()
	for label, uids := range map[string][]string{
		workloadLabel:          sortedKeys(b.workloads),
		serviceLabel:           sortedKeys(b.nodes[serviceLabel]),
		ingressLabel:           sortedKeys(b.nodes[ingressLabel]),
		gatewayRouteLabel:      sortedKeys(b.nodes[gatewayRouteLabel]),
		externalSecretLabel:    sortedKeys(b.nodes[externalSecretLabel]),
		gitOpsApplicationLabel: sortedKeys(b.nodes[gitOpsApplicationLabel]),
	} {
		if len(uids) > 0 {
			out.Sources[label] = uids
		}
	}
	return out
}
