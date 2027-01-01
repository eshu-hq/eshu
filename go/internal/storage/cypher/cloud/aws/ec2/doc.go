// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ec2 owns the AWS EC2 graph writers: the instance node writer
// (EC2InstanceNodeWriter), the instance-identity writer, and the internet
// exposure writer. (EC2 uses-profile edges and block-device KMS posture
// properties now write through storage/cypher/generic via declarative rule
// packs.)
//
// The parent cypher package owns the shared Executor, Statement, Operation,
// retry, and posture-existence contracts; this leaf imports them as
// sourcecypher and the parent never imports this leaf. Reducer wiring in
// go/cmd/reducer imports this leaf directly for construction.
package ec2
