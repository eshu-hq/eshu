// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package vulnconfig holds the vulnerability-intelligence policy and config
// surface for go/internal/workflow: derivation configs (NVD, GHSA, CVEList,
// OSV directory), owned package-manager aliases, owned target-slot progress,
// scanner image targets, running-image discovery/observation, security-alert
// config, and source-cache policy.
//
// Types here are storage-neutral value contracts with Validate methods that
// enforce bounded targets, known ecosystems, and explicit sources before the
// coordinator plans claimable work items. The package owns no planning,
// scheduling, or persistence: the workflow planner consumes these configs and
// the reducer/storage layers own durable state. NormalizeJSONDocument
// normalizes collector configuration JSON across vulnconfig and
// go/internal/workflow validators, and ValidateDerivedTargetPlanningMode
// validates derived-target planning modes (empty, "rotating", or "single_pass").
package vulnconfig
