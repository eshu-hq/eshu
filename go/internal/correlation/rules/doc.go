// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rules embeds the thirteen shipped first-party `correlation-pack/v1`
// YAML rule packs under `packs/*.yaml` along with drift pack and rule-name
// constants.
//
// Each first-party pack is strictly decoded via `pack.Decode` (`LoadPack`)
// directly into a validated `pack.Pack` executed by `correlation/engine`
// through `correlation/pack/evaluator`. First-party packs cover container,
// deployment, IaC, CI/CD, Terraform config/state drift, and unified
// multi-cloud runtime drift correlation (AWS, GCP, and Azure).
package rules
