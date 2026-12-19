// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudcatalog composes the canonical supported cloud resource-type
// catalog for #12360: every AWS (service_kind, resource_type) pair plus the
// six Cloudflare CloudResource-projected kinds, in deterministic (provider,
// service_kind, resource_type) order.
//
// The package owns no reads. The AWS half is a generated literal snapshot
// (aws_snapshot_*.go) of the single-owner collector catalog registry
// (internal/collector/awscloud/catalog): the query tree must not import the
// collector tree (see TestCmdPackagesDoNotImportAWSCloudOrSDK), so the
// compiler-checked pairing lives in the registry and
// TestCloudCatalogSnapshotInSync in the collector catalog keeps this
// snapshot byte-identical to it. The Cloudflare half references the
// facts/cloud constants the reducer/cloudflare *NodeRow builders project;
// TestCloudflareCatalogMatchesNodeRowBuilders fails when a builder gains a
// kind the catalog lacks (or vice versa).
//
// Consumers (GET /api/v0/cloud/resource-types, GET
// /api/v0/cloud/resources/summary with include_catalog=true) merge these
// entries as zero-count rows over the observed grouped counts; catalog rows
// carry no tenant data, so they never widen a scoped grant.
package cloudcatalog
