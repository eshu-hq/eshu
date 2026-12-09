// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

func buildPodTemplate(env facts.Envelope) (built, error) {
	p, err := schemadecode.DecodeKubernetesLivePodTemplate(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, kindFromGVR(deref(p.GroupVersionResource), "PodTemplate"), header{
		objectID: p.ObjectID, cluster: p.ClusterID, namespace: p.Namespace, name: p.Name,
		uid: p.WorkloadUID, gvr: p.GroupVersionResource, labels: p.Labels,
	})
	o := &b.object
	o.ServiceAccount = deref(p.ServiceAccount)
	o.NodeName = deref(p.NodeName)
	o.PodPhase = deref(p.PodPhase)
	o.DesiredReplicas = p.DesiredReplicas
	o.ReadyReplicas = p.ReadyReplicas
	o.AvailableReplicas = p.AvailableReplicas
	o.ImageRefs = sortedStrings(p.ImageRefs)
	o.WorkloadID = o.ObjectID
	o.ArgoCDApp = argoAppFromAnnotations(p.Annotations)

	s := summary{}
	s.labels("selector", p.Selector)
	s.strs("secret_refs", p.SecretRefs)
	s.strs("configmap_refs", p.ConfigMapRefs)
	s.strs("pvc_refs", p.PVCRefs)
	s.i32("restart_count", p.RestartCount)
	containers := make([]map[string]any, 0, len(p.Containers))
	for _, c := range p.Containers {
		cs := summary{}
		cs.str("name", c.Name)
		cs.str("image", c.Image)
		cs.boolean("init", c.Init)
		if len(c.Ports) > 0 {
			cs["ports"] = c.Ports
		}
		if len(cs) > 0 {
			containers = append(containers, cs)
		}
	}
	s.list("containers", containers)
	o.MetadataSummary = s.value()
	return b, nil
}

func buildNamespace(env facts.Envelope) (built, error) {
	n, err := schemadecode.DecodeKubernetesLiveNamespace(env)
	if err != nil {
		return built{}, err
	}
	// A Namespace is cluster-scoped: its name is the namespace and the
	// namespace column stays blank.
	b := base(env, "Namespace", header{
		objectID: n.ObjectID, cluster: n.ClusterID, name: n.Namespace,
		gvr: strPtr("core/v1/namespaces"), labels: n.Labels,
	})
	b.object.ArgoCDApp = argoAppFromAnnotations(n.Annotations)
	return b, nil
}

func buildNode(env facts.Envelope) (built, error) {
	n, err := schemadecode.DecodeKubernetesLiveNode(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "Node", header{
		objectID: n.ObjectID, cluster: n.ClusterID, name: n.Name,
		uid: n.UID, gvr: n.GroupVersionResource, labels: n.Labels,
	})
	b.object.NodeInstanceType = deref(n.InstanceType)
	s := summary{}
	s.str("provider_id", n.ProviderID)
	s.str("zone", n.Zone)
	s.str("region", n.Region)
	s.str("nodegroup", n.Nodegroup)
	s.str("kubelet_version", n.KubeletVersion)
	s.boolean("ready", n.Ready)
	s.boolean("unschedulable", n.Unschedulable)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildHPA(env facts.Envelope) (built, error) {
	h, err := schemadecode.DecodeKubernetesLiveHPA(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "HorizontalPodAutoscaler", header{
		objectID: h.ObjectID, cluster: h.ClusterID, namespace: h.Namespace, name: h.Name,
		uid: h.UID, gvr: h.GroupVersionResource, labels: h.Labels,
	})
	s := summary{}
	s.str("scale_target_kind", h.ScaleTargetKind)
	s.str("scale_target_name", h.ScaleTargetName)
	s.str("scale_target_api_version", h.ScaleTargetAPIVersion)
	s.i32("min_replicas", h.MinReplicas)
	s.i32("max_replicas", h.MaxReplicas)
	s.i32("current_replicas", h.CurrentReplicas)
	s.i32("desired_replicas", h.DesiredReplicas)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildPDB(env facts.Envelope) (built, error) {
	p, err := schemadecode.DecodeKubernetesLivePDB(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "PodDisruptionBudget", header{
		objectID: p.ObjectID, cluster: p.ClusterID, namespace: p.Namespace, name: p.Name,
		uid: p.UID, gvr: p.GroupVersionResource, labels: p.Labels,
	})
	s := summary{}
	s.labels("selector", p.Selector)
	s.str("min_available", p.MinAvailable)
	s.str("max_unavailable", p.MaxUnavailable)
	s.i32("current_healthy", p.CurrentHealthy)
	s.i32("desired_healthy", p.DesiredHealthy)
	s.i32("disruptions_allowed", p.DisruptionsAllowed)
	s.i32("expected_pods", p.ExpectedPods)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func strPtr(v string) *string { return &v }
