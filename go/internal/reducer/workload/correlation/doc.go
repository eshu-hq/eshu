// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package correlation owns deployable-unit correlation, corpus-fenced workload
// projection input loading, Kubernetes live namespace and workload
// materialization, and the workload materialization handler that coordinates
// correlated candidate projection and repository-edge retraction.
//
// This package sits above cloud, code/dependency, and workload and never imports
// registry or the root reducer package.
package correlation
