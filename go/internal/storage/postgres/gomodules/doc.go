// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package gomodules reads the repositories a Go reachability scanner should
// analyze: one rotation page of git repository scopes with an active generation,
// each with its observed commit and remote, keeping those whose stored content
// holds a go.mod and those whose go-reachability scope still holds Go evidence to
// retract. GetGoModuleRepository reads one repository exactly as the page read
// would return it, for the out-of-rotation operator path (eshu-hq/eshu#10002);
// unknown ids fail with ErrGoModuleRepositoryNotFound and rows without an
// active generation fail with ErrGoModuleRepositoryNoActiveGeneration. It also
// retracts a go-reachability generation the commit-skew rule names and reopens
// the scopes holding findings for that repository, in one transaction, which is
// the package's only write. StaleEvidenceLifecycleFencer runs the commit-skew
// evaluation and atomic retraction inside the core ingest/projection lifecycle
// (post-Ack hook and periodic catch-up sweep) outside any repository-scope
// transaction so lock order (#11327) is preserved.
package gomodules
