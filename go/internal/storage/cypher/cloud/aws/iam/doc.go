// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package iam owns the AWS IAM graph writers: the can-assume, can-perform,
// escalation, and instance-profile-role edge writers, and the secrets/IAM
// graph writer (SecretsIAMGraphWriter) for vault-backed identity posture,
// including the CloudResource to VaultAuthRole bridge edge for AWS and GCP
// principals (#12263). SecretsIAMGraphWriter.RetractScope is cross-scope
// safe (#13587): node upserts maintain an ownership reference set in
// n.scope_ids alongside n.scope_id; retract deletes only the retracting
// scope's edges, removes that scope from n.scope_ids (handing n.scope_id to
// a remaining owner when present), and deletes a SecretsIAM* node only when
// no owner remains and NOT EXISTS { MATCH (n)-[]-() }, so shared nodes
// survive retract in either order and never leak once all owners retract.
//
// The parent cypher package owns the shared Executor, Statement, Operation,
// and retry contracts; this leaf imports them as sourcecypher and the parent
// never imports this leaf. Reducer wiring in go/cmd/reducer imports this
// leaf directly for construction.
package iam
