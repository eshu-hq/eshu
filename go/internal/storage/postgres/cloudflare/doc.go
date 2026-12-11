// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudflare implements the Postgres read store that loads committed,
// active-generation AWS and GCP origin candidates, attached listener/rule
// evidence, and ingress security-group rules for
// DomainCloudflareResourceMaterialization with explicit truncation reporting
// and watermark-validated 30-second TTL snapshot caching per MaxRows limit.
// A loaded OriginCandidateSet is immutable: the cache returns the same snapshot
// to every caller instead of copying it.
package cloudflare
