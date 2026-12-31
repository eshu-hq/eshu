// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package gcp generates a deterministic, seeded, schema-valid synthetic GCP
// corpus as a v1 cassette (issue #4581; docs/internal/design/
// 4389-ifa-conformance-platform.md, "Public corpora without provider
// access"). It is the first synthetic-provider-corpus generator: contributors
// with no GCP account can produce a committable, shareable, credential-free
// GCP fixture rather than recording (and being blocked from publishing) a
// live collection.
//
// Generate(Options) builds a cassette.File covering the five GCP fact kinds
// sdk/go/factschema/gcp/v1 types (gcp_cloud_resource, gcp_cloud_relationship,
// gcp_collection_warning, gcp_dns_record, gcp_iam_policy_observation),
// encodes each payload through the real sdk/go/factschema Encode* seam so
// every generated payload is schema-valid by construction, and
// canonicalizes the result through replay.Canonicalize using
// replay.DefaultCanonicalOptions.
// The same Options.Seed always yields byte-identical output.
//
// The package fails closed on any fact kind with no entry in
// factKindSchemaVersions: generateFact refuses to emit a kind this generator
// has not proven schema coverage for, rather than emitting an unvalidated
// payload.
//
// This package imports only sdk/go/factschema (the contracts module),
// go/internal/facts, go/internal/replay, and go/internal/replay/cassette. It
// does not, and must not, import any collector internal package
// (Contract System v1 §3.5): assetTypeInventory
// (asset_types.go) is a deliberately duplicated, static copy of the GCP
// typed-depth extractor registry's asset-type vocabulary, refreshed by hand
// rather than imported.
//
// Generate never touches the network or filesystem and requires no
// credential: every value is derived from Options.Seed and
// Options.ProjectID, so there is no redaction step because nothing sensitive
// is ever produced.
//
// TestParitySyntheticVsRecordedGCPShape (parity_test.go) is a maintainer-run,
// operator-gated check (ESHU_SYNTH_GCP_PARITY=1) comparing this generator's
// fact-kind and asset-type shape against either a local recorded GCP cassette
// (ESHU_SYNTH_GCP_RECORDED_CASSETTE) or the generated demo-org cassette and
// factschema/fixturepack contract. It is skipped by default and in CI.
//
// DefaultDemoOrgProfile formalizes the demo/conformance corpus identity scheme
// already used by scripts/verify/golden-corpus-gate.sh: ESHU_GITHUB_ORG=acme
// and deterministic repository remotes shaped as github.com/acme/<repo>. Its
// JoinKeyRegistry reserves those cross-family keys, including the
// github.com/acme/lib-common package owner hint that drives cross-repo
// DEPENDS_ON resolution. GenerateDemoOrgCassette is the Go regeneration entry
// point for the first generated family; WriteDemoOrgCassette materializes its
// bytes under testdata/generated-cassettes/ instead of writing into committed
// testdata/cassettes/.
//
// DemoOrgFactEnvelopes (demo_envelopes.go) generates the demo-org cassette and
// replays it through the production cassette.Source seam
// (go/internal/replay/cassette/source.go), returning the flattened
// facts.Envelope set every scope in the generated cassette carries. It exists
// so a consumer needing the demo-org corpus as fact envelopes (Ifá's
// odu:demo-org-roundtrip, issue #4804) drives the same replay path a real
// poll loop would, instead of hand-mirroring the generator's payload shapes.
//
// GenerateMultiScope(MultiScopeOptions) (multiscope.go, issue #4396 slice 6b)
// builds a cassette with K independent GCP project scopes by calling Generate
// K times with distinct deterministic ProjectIDs
// ("acme-demo-gcp-00".."acme-demo-gcp-<K-1>") derived from one Seed, then
// merges the resulting single-scope cassette.Scopes into one cassette.File
// and re-runs the same canonicalize-then-fail-closed-reload sequence Generate
// itself applies. It exists because a single-scope cassette gives
// concurrentreplay.Driver exactly one work unit for ANY worker count, making
// `ifa drive -workers N` inert; a multi-scope cassette gives the driver K
// genuinely independent work units. Distinct ProjectIDs keep every scope's
// full_resource_name (and therefore the reducer's CloudResource node uid,
// which folds full_resource_name in) disjoint by construction, so no two
// scopes can ever MERGE onto the same graph node.
package gcp
