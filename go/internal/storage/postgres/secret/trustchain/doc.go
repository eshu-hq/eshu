// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package trustchain owns the Postgres storage loaders and follow-up intent
// writer for the secrets/IAM trust-chain reducer domain (#12263, #12614).
// It is a clean leaf of storage/postgres: it depends only on db, backfill,
// pgshared, queue/reducer, facts, and contracts, and never imports the parent
// postgres package.
//
// [EvidenceLoader.LoadSecretsIAMTrustChainEvidence] reads the triggering scope
// generation's secrets/IAM seed facts through its [SeedFactLister] seam
// (satisfied in production by root storage/postgres.FactStore) and expands
// across active generations in up to four frontier-only passes through
// explicit, redaction-safe join anchors (Kubernetes service-account keys, AWS
// IAM role/principal ARNs, web-identity subject fingerprints, Vault policy/KV
// path/cluster-mount anchors, GCP principal fingerprints and service-account
// email digests, and exact Vault cloud auth role bridges). Expansion queries
// drive from the partial index fact_records_secrets_iam_trust_chain_idx with
// split first-page and cursor statements so generic plans keep using the
// partial index. Malformed anchor payloads fail closed with a non-retryable
// classified decode error (*pgshared.FactDecodeError wrapping
// *factschema.DecodeError).
//
// [SecretsIAMGraphProjectionFollowUpWriter] enqueues one stable-keyed
// secrets_iam_graph_projection follow-up intent through queue/reducer after
// trust-chain read models commit.
package trustchain
