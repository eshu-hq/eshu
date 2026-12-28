// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reporoot resolves the eshu repository checkout root for tools and
// gates in the nested go/tools module. Callers must not hardcode brittle
// "../../.." escapes relative to their own package directory: the nested
// module adds one path level, and package moves silently change depth.
// Root honors the ESHU_REPO_ROOT environment variable first so CI and
// sandboxed runners can pin the checkout explicitly.
package reporoot
