// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package deployment holds the non-method helpers behind the impact
// handler family (Issue #6060, lane B): deployment-trace readers,
// live-evidence probes, anchors, bounds, and response shapers that declare
// no ImpactHandler methods. The impact package imports deployment for these
// helpers, never the reverse; neither imports the query root.
//
// ApplySectionSelection (#7174) shapes a built trace response by the
// caller's sections and evidence_detail: unselected families are deleted,
// "handles" projects primary-family rows to their identity keys, and every
// family not returned in full is reported in section_detail and returned as
// querycontract.TruthOmission values for truth.omissions. SectionNames is the
// single source of the selectable family names.
//
// ResolvedImpactAnchor.Pattern renders a resolved anchor's single-label
// start pattern and AnchorValue the value callers bind to its id parameter;
// labels with a uid uniqueness constraint (CloudResource, ContainerImage,
// TerraformStateResource, TerraformResource, TerraformModule, TerraformOutput,
// KubernetesWorkload, DataAsset, DNSRecord) anchor on uid when present
// (#12428, #12461). Anchor lookup unions seek only schema-indexed properties
// per label (plus Repository.name) and bound each branch before UNION merge.
//
// PostgresKubernetesPodTemplateStore dispatches by anchor kind: ArgoCD
// tracking-id reads stay on active kubernetes_live.pod_template facts in
// fact_records because kubernetes_live_objects_current intentionally omits
// object annotations, while declared-object reads (group_version_resource,
// namespace, name) query active-generation pod_template rows
// (non-empty workload_id) in kubernetes_live_objects_current (migration 466,
// #12920) with image_refs text[] overlap and #5167 scope fencing.
package deployment
