// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package observability builds the observability-coverage-correlation
// reducer intent from one immutable scope generation: when the generation
// carries any observability source fact (a declared dashboard, alert, or
// log/trace source the facts.ObservabilitySchemaVersion registry recognizes,
// excluding observability_source.instance) or any AWS-native observability
// aws_resource fact (a CloudWatch alarm, composite alarm, dashboard, logs log
// group, or X-Ray sampling rule/group), it asks the reducer's
// observability_coverage_correlation domain to correlate that coverage
// against the monitored resources it covers versus the uncovered gaps
// (issue #391). The intent anchors to the earliest trigger fact in original
// input order so the reducer claim is stable across reprojections, and its
// source-system label keeps the family's literal third-tier "observability"
// fallback for a trigger fact with no source ref and no collector kind. Root
// projector assembly owns lookup construction and lifetime, invocation order,
// queue writes, retries, and telemetry.
//
// When no trigger fact is present in a complete, non-first generation of an
// eligible collector (git, grafana, prometheus_mimir, tempo, loki) that
// carries zero observability.* facts of any kind (observability.source_instance
// included per the #12235 ruling),
// BuildObservabilityCoverageCorrelationReducerIntent falls back internally to
// a zero-refresh intent (#12436) with the same domain and entity key, an empty
// FactID, and a zero_refresh payload marker so the reducer can prune prior
// observability_assets_current rows and topology.
//
// projects a scope generation's observability coverage decisions into canonical
// COVERS graph edges (issue #391) and, since #12236, triggers Neo4j
// observability-topology materialization for observability.* generations.
//
// It is the materialization half of observability coverage; the correlation
// half is BuildObservabilityCoverageCorrelationReducerIntent in this same
// package. Both triggers share one observabilityResourceTypes closed set,
// which mirrors the reducer's observabilityResourceSignals map: a resource
// type added here must be added there too.
//
// The package consumes the neutral internal/projector/intent contract and must
// not import the root projector package; root imports it to dispatch.
package observability
