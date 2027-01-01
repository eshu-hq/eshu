// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package objects projects kubernetes_live object facts into the
// kubernetes_live_objects_current read model (#12230).
//
// The kubernetes_namespace_materialization reducer domain calls
// Projector.Project once per cluster scope generation with every loaded
// kubernetes_live object fact (pod_template, namespace, the thirteen
// resource kinds, and platform_resource) plus kubernetes_live.warning facts.
// Each fact decodes through its schemadecode seam (or the typed
// platform_resource decoder); a malformed fact, a fact naming another
// cluster, a Secret whose observation_source is not inferred_ref or
// live_metadata, or a platform_resource with an unmapped GVR (outside the
// dynamic Crossplane exception), family/GVR mismatch, or invalid dynamic Kind
// is returned as an input_invalid quarantine and never stored.
//
// The dynamic Crossplane path blocks built-in resource names such as "roles"
// and "secrets" under any API group. The one exception is group-qualified:
// "roles" is accepted when the lowercase API group is a non-empty service
// prefix plus ".aws.upbound.io" or ".aws.m.upbound.io" (for example
// iam.aws.upbound.io), because an Upbound AWS IAM Role is a Crossplane managed
// resource, not a Kubernetes RBAC Role. rbac.authorization.k8s.io, bare
// aws.upbound.io, and every other group and resource stay denied.
//
// A generation performs a full-cluster prune of absent rows only when the
// collector marked it complete, no warning has a blocking reason (anything
// other than invalid_owner_reference or selector_ambiguous, so an unknown
// reason is blocking), and nothing was quarantined. On a partial snapshot with
// zero quarantined facts, at least one active same-cluster blocking warning
// explaining partialness, and every blocking warning matching a known
// non-"namespaces" collector scope (bare token or canonical
// "<group>/<version>/<resource>"), Projector.Project passes PruneKinds for the
// observed static kinds whose required collector scopes had zero blocking
// warnings (including all ten Secret source scopes: workloads, ingresses,
// externalsecrets, and secretproviderclasses). Dynamic Crossplane kinds,
// warned kinds, empty kinds, foreign-cluster warnings, unknown scopes,
// benign-only warnings, and zero-warning partials fail closed and leave
// PruneKinds empty.
//
// Rows hold metadata only. Object annotations are never stored; the single
// annotation read is argocd.argoproj.io/tracking-id, reduced to its app
// name. metadata_summary is built from an explicit per-kind field list, and
// userinfo, query strings, and fragments are stripped from GitOps URLs
// (including multi-source fields extracted by ExtractGitOpsExtras);
// a URL that still carries "@", "?", "#", or ";"
// afterwards is dropped.
package objects
