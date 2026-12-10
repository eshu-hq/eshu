// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package correlation builds the incident-to-repository correlation reducer
// intent for one committed scope generation.
//
// When a scope generation carries Terraform state evidence or PagerDuty
// incident-routing evidence, [BuildReducerIntent] emits one scope-keyed
// [projectorintent.ReducerIntent] for [reducer.DomainIncidentRepositoryCorrelation]
// anchored to the earliest candidate fact in original input order. The builder
// inspects fact kinds only and never decodes payloads or resolves repositories;
// the incident reducer owns durable backend-locator correlation.
package correlation
