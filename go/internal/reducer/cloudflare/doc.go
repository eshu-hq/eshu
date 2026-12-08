// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudflare implements DomainCloudflareResourceMaterialization,
// materializing Cloudflare control-plane facts into canonical :CloudResource
// nodes (preserving source_order_key for graphowner and retracting disappeared
// nodes via CloudResourceNodeRetracter), resolving committed AWS/GCP origin
// candidates into FRONTED_BY/ROUTES_TO graph edges with conservative ambiguity
// refusal, and evaluating Cloudflare-to-origin bypass posture failing closed on
// truncated evidence, wildcard headers, or private/local CIDR supernets.
package cloudflare
