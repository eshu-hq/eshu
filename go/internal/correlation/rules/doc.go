// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rules defines the correlation rule-pack schema and embeds the
// fourteen shipped first-party `correlation-pack/v1` YAML rule packs under
// `packs/*.yaml`.
//
// Each first-party pack is strictly decoded via `pack.Decode` (`LoadPack`) and
// projected into a validated `RulePack` (`PackToRulePack`) carrying its
// `Declarative *pack.Pack` alongside the projected `MinAdmissionConfidence`,
// `RequiredEvidence`, and bounded `Rule` entries. Every pack must pass
// `RulePack.Validate` before evaluation. First-party packs cover container,
// deployment, IaC, CI/CD, Terraform config/state drift, AWS cloud-runtime
// drift, and multi-cloud runtime drift correlation.
package rules
