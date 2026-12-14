// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package portability classifies cloud resource types for replatforming.
//
// Classify maps a resource type (AWS, Cloudflare, or GCP naming) and a
// Target (gcp, azure, kubernetes) to a Classification: a portability tier
// (portable, managed_equivalent, deep_coupling), the target-platform
// equivalent, a coarse migration effort, and notes. Exact type rules win over
// family prefixes, which are matched longest first; unknown types fall back
// to managed_equivalent with medium effort, so every input gets a
// deterministic answer.
//
// IsEphemeral and EphemeralTypes name runtime or parent-owned sub-resources
// (network interfaces, running ECS tasks, log groups, images, listener rules)
// that IaC rarely declares directly, so the replatforming posture routes can
// separate actionable rogue infrastructure from runtime artifacts.
//
// The package is pure: no I/O, no graph access, and no imports beyond the
// standard library. The iac handler family imports it; it MUST NOT import
// iac or any query package.
package portability
