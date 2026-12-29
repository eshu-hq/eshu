// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package iacreachability classifies Terraform, Helm, Ansible, Kustomize, and
// Docker Compose artifacts as used, unused, or ambiguous from bounded
// repository content evidence, supporting both full-map AnalyzeContext and
// batch-streaming StreamAnalyzer classification. Kustomize classification is
// path-keyed per repository and resolves structured ArgoCD Application,
// ArgoCD ApplicationSet (including git/list/matrix/merge generators), Flux
// Kustomization, and transitive kustomization bases/resources/components edges.
package iacreachability
