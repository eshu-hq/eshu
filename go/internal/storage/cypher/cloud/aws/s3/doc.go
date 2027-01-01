// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package s3 owns the AWS S3 internet-exposure posture node writer.
// (S3 external-principal grants and S3 LOGS_TO edges now write through
// storage/cypher/generic via declarative rule packs.)
//
// The parent cypher package owns the shared Executor, Statement, Operation,
// retry, and posture-existence contracts; this leaf imports them as
// sourcecypher and the parent never imports this leaf. Reducer wiring in
// go/cmd/reducer imports this leaf directly for construction.
package s3
