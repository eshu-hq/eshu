// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package catalog owns query-side static lookup tables for cloud resource
// catalogs and AWS relationship verbs without importing any collector or AWS
// SDK packages.
//
// Supported cloud resource types (#12360): composes every canonical AWS
// (service_kind, resource_type) pair (aws_snapshot_*.go) plus the six
// Cloudflare CloudResource-projected kinds in deterministic (provider,
// service_kind, resource_type) order. The Cloudflare half references the
// facts/cloud constants projected by reducer/cloudflare *NodeRow builders and
// is drift-gated by TestCloudflareCatalogMatchesNodeRowBuilders. Consumers
// (GET /api/v0/cloud/resource-types, GET /api/v0/cloud/resources/summary with
// include_catalog=true) merge these entries as zero-count rows over observed
// grouped counts; catalog rows carry no tenant data, so they never widen a
// scoped grant.
//
// AWS relationship verbs (#12361): exposes LookupAWSRelationshipVerb over the
// closed set of materialized AWS_* cloud topology relationship verbs
// (aws_relationship_verbs_a.go, aws_relationship_verbs_b.go) for query-side
// validation in POST /api/v0/relationships/edges.
package catalog
