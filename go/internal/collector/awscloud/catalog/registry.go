// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

// This file defines the canonical AWS supported resource-type registry for
// #12360: every (Service*, ResourceType*) pair in this package, referenced
// by constant so a rename or removal breaks the build. The pairs live in
// registry_entries_*.go (split for the 500-line file cap); AllEntries
// concatenates them in file order. The query-side cloud/catalog package
// composes these with the Cloudflare kinds for the grouped catalog endpoint.
//
// Pairing rule: a resource type pairs with the service whose scanner emits
// it as a ResourceObservation, which need not be the file declaring the
// constant (ResourceTypeAutoScalingGroup is declared with the CodeDeploy
// family but emitted by the autoscaling scanner, so it pairs with
// ServiceAutoScaling). One resource type may pair with several services
// when several scanners emit it; constants no scanner emits
// (relationship-target-only types) stay out via excludedResourceTypes in
// registry_test.go. TestRegistryCoversEveryResourceTypeConstant and
// TestRegistryCoversEveryEmittedResourceType fail closed on any missing,
// duplicated, or undeclared-service entry, and
// TestCloudCatalogSnapshotInSync keeps the query-side literal snapshot
// byte-identical to AllEntries().

// Entry is one supported AWS resource type: the collector service-kind
// constant and the fact-schema resource-type token it emits.
type Entry struct {
	// ServiceName is the catalog constant name, e.g. "ServiceEC2".
	ServiceName string
	// Service is the service-kind value, e.g. catalog.ServiceEC2.
	Service string
	// ResourceTypeName is the catalog constant name.
	ResourceTypeName string
	// ResourceType is the resource-type token value.
	ResourceType string
}

// AllEntries returns every registered (Service*, ResourceType*) pair. The
// slice is freshly concatenated on each call so callers cannot mutate the
// registry.
func AllEntries() []Entry {
	out := make([]Entry, 0, len(registryEntriesA)+len(registryEntriesB)+len(registryEntriesC)+len(registryEntriesD))
	out = append(out, registryEntriesA...)
	out = append(out, registryEntriesB...)
	out = append(out, registryEntriesC...)
	out = append(out, registryEntriesD...)
	return out
}
