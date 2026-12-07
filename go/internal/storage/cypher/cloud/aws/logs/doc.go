// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package logs owns the unified forensic logging graph writer
// (UnifiedLogsToWriter), projecting metadata-only
// (:CloudResource)-[:LOGS_TO]->(:CloudResource) edges from ELBv2, WAFv2, VPC
// Flow Logs, CloudTrail, and Cloudflare Logpush onto existing S3 bucket and
// CloudWatch log group CloudResource nodes.
package logs
