// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

func buildService(env facts.Envelope) (built, error) {
	svc, err := schemadecode.DecodeKubernetesLiveService(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "Service", header{
		objectID: svc.ObjectID, cluster: svc.ClusterID, namespace: svc.Namespace, name: svc.Name,
		uid: svc.UID, gvr: svc.GroupVersionResource, labels: svc.Labels,
	})
	b.object.LBHostnames = sortedStrings(svc.LoadBalancerIngresses)
	b.object.ArgoCDApp = argoAppFromAnnotations(svc.Annotations)
	s := summary{}
	s.str("type", svc.Type)
	s.str("cluster_ip", svc.ClusterIP)
	s.str("external_name", svc.ExternalName)
	s.labels("selector", svc.Selector)
	ports := make([]map[string]any, 0, len(svc.Ports))
	for _, p := range svc.Ports {
		ps := summary{}
		ps.str("name", p.Name)
		ps.str("protocol", p.Protocol)
		ps.i32("port", p.Port)
		ps.str("target_port", p.TargetPort)
		ps.i32("node_port", p.NodePort)
		if len(ps) > 0 {
			ports = append(ports, ps)
		}
	}
	s.list("ports", ports)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildIngress(env facts.Envelope) (built, error) {
	ing, err := schemadecode.DecodeKubernetesLiveIngress(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "Ingress", header{
		objectID: ing.ObjectID, cluster: ing.ClusterID, namespace: ing.Namespace, name: ing.Name,
		uid: ing.UID, gvr: ing.GroupVersionResource, labels: ing.Labels,
	})
	b.object.Hostnames = sortedStrings(ing.Hostnames)
	b.object.LBHostnames = sortedStrings(ing.LoadBalancerIngresses)
	b.object.ArgoCDApp = argoAppFromAnnotations(ing.Annotations)
	s := summary{}
	s.str("ingress_class", ing.IngressClass)
	s.strs("tls_secret_names", ing.TLSSecretNames)
	paths := make([]map[string]any, 0, len(ing.Paths))
	for _, p := range ing.Paths {
		ps := summary{}
		ps.str("host", p.Host)
		ps.str("path", p.Path)
		ps.str("path_type", p.PathType)
		ps.str("backend_service", p.BackendService)
		ps.str("backend_port", p.BackendPort)
		if len(ps) > 0 {
			paths = append(paths, ps)
		}
	}
	s.list("paths", paths)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildGatewayRoute(env facts.Envelope) (built, error) {
	r, err := schemadecode.DecodeKubernetesLiveGatewayRoute(env)
	if err != nil {
		return built{}, err
	}
	kind := deref(r.RouteKind)
	if kind == "" {
		kind = kindFromGVR(deref(r.GroupVersionResource), "GatewayRoute")
	}
	b := base(env, kind, header{
		objectID: r.ObjectID, cluster: r.ClusterID, namespace: r.Namespace, name: r.Name,
		uid: r.UID, gvr: r.GroupVersionResource, labels: r.Labels,
	})
	b.object.Hostnames = sortedStrings(r.Hostnames)
	b.object.LBHostnames = sortedStrings(r.LoadBalancerIngresses)
	s := summary{}
	s.str("route_kind", r.RouteKind)
	s.str("gateway_class_name", r.GatewayClassName)
	s.strs("paths", r.Paths)
	s.strs("tls_secret_names", r.TLSSecretNames)
	parents := make([]map[string]any, 0, len(r.ParentRefs))
	for _, p := range r.ParentRefs {
		ps := summary{}
		ps.str("group", p.Group)
		ps.str("kind", p.Kind)
		ps.str("namespace", p.Namespace)
		ps.str("name", p.Name)
		ps.str("section_name", p.SectionName)
		if len(ps) > 0 {
			parents = append(parents, ps)
		}
	}
	s.list("parent_refs", parents)
	backends := make([]map[string]any, 0, len(r.BackendRefs))
	for _, p := range r.BackendRefs {
		ps := summary{}
		ps.str("group", p.Group)
		ps.str("kind", p.Kind)
		ps.str("namespace", p.Namespace)
		ps.str("name", p.Name)
		ps.i32("port", p.Port)
		ps.i32("weight", p.Weight)
		if len(ps) > 0 {
			backends = append(backends, ps)
		}
	}
	s.list("backend_refs", backends)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildNetworkPolicy(env facts.Envelope) (built, error) {
	np, err := schemadecode.DecodeKubernetesLiveNetworkPolicy(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "NetworkPolicy", header{
		objectID: np.ObjectID, cluster: np.ClusterID, namespace: np.Namespace, name: np.Name,
		uid: np.UID, gvr: np.GroupVersionResource, labels: np.Labels,
	})
	s := summary{}
	s.labels("pod_selector", np.PodSelector)
	s.strs("policy_types", np.PolicyTypes)
	s.i32("ingress_rule_count", np.IngressRuleCount)
	s.i32("egress_rule_count", np.EgressRuleCount)
	b.object.MetadataSummary = s.value()
	return b, nil
}
