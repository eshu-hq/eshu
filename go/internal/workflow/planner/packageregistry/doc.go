// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package packageregistry implements the core derived-target planner adapter
// for package_registry owned-package derivation over workflow.v1 (eshu#13294).
//
// Static targets declared in an instance's "targets" array remain owned by
// eshu-workflow's TargetPlanner; this adapter derives ONLY owned-package
// targets when derive_from_owned_packages.enabled is true and skips any scope
// already present in the instance's static target list.
package packageregistry
