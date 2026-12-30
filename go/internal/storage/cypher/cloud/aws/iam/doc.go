// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package iam owns the AWS IAM graph writers: the can-assume, can-perform,
// escalation, and instance-profile-role edge writers, and the secrets/IAM
// graph writer (SecretsIAMGraphWriter) for vault-backed identity posture,
// including the CloudResource to VaultAuthRole bridge edge for AWS and GCP
// principals (#12263). SecretsIAMGraphWriter.RetractScope is cross-scope safe,
// concurrency-safe, and fully index-anchored (#13587): node upserts and
// retracts acquire a per-node write lock (n._scope_lock) before reading
// n.scope_id/n.scope_ids; retract first releases ownership on endpoints of the
// retracting scope's edges via the five SECRETS_IAM_* relationship scope_id
// indexes (handling secondary owners and scope-retirement-demoted nodes whose
// n.scope_id is NULL without any label scan), then deletes only the retracting
// scope's edges via the same relationship indexes, then runs indexed primary
// secrets_iam_*_scope_id node prunes (falling back to surviving same-evidence
// incident edges for pre-upgrade dual-scope nodes lacking n.scope_ids) that
// plain-DELETE a SecretsIAM* node only when no owner remains and
// NOT EXISTS { MATCH (n)-[]-() }. Shared nodes with edges from each owning
// scope survive retract in either order and prune cleanly once all owners
// retract; an edgeless secondary owner converges once its primary-owner retract
// runs after handoff (secondary-owner discovery is edge-anchored to avoid
// full-label scans).
//
// The parent cypher package owns the shared Executor, Statement, Operation,
// and retry contracts; this leaf imports them as sourcecypher and the parent
// never imports this leaf. Reducer wiring in go/cmd/reducer imports this
// leaf directly for construction.
package iam
