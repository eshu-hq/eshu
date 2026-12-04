// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package iamcantargets is the Postgres implementation of
// iamcan.CrossScopeTargetLoader (#6785, #12027).
//
// AWS collectors may write resources into legacy per-service scopes
// (aws:<account>:<region>:<service>), service-sliced activation scopes
// (aws:<account>:<region>:<slice>), or single-activation regional scopes
// (aws:<account>:<region>). [Store] lets the CAN_PERFORM handler resolve exact
// target ARNs from sibling scopes of the same AWS account. It samples each
// candidate scope's readiness in one query (active generation, committed
// cloud_resource_uid nodes, pending generation), then executes one batched
// fact_records lookup across all active candidate scopes pinned to the
// generations that sample saw. Reads are bounded by account, requested region
// (or account-wide for regionless S3), and exact ARN; the package never scans
// another account or the whole fact table.
package iamcantargets
