// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml

// pathEnvironmentBuckets are the infrastructure and GitOps entity buckets
// whose rows carry the environment declared by the file's place in the
// repository, such as overlays/<env>/ or environments/<env>/ (issue #12642).
// The projector copies the field into content-entity metadata, the canonical
// graph node, and infra_resource_entities, where it becomes the environment
// dimension of the infrastructure inventory. A file outside such a directory
// leaves the key absent, which those readers report as unknown.
//
// image_overrides rows are not listed: image_overrides_environment.go
// resolves their environment with its own, narrower rules.
var pathEnvironmentBuckets = []string{
	"k8s_resources",
	"kustomize_overlays",
	"argocd_applications",
	"argocd_applicationsets",
	"helm_charts",
	"helm_values",
	"crossplane_xrds",
	"crossplane_compositions",
}
