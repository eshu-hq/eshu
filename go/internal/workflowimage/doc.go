// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package workflowimage extracts public-safe image evidence and static
// `aws lambda update-function-code` deploy-target evidence from GitHub Actions
// workflow files. Deploy targets resolve only static literal env bindings and
// fail closed (unresolved) on any dynamic expression.
package workflowimage
