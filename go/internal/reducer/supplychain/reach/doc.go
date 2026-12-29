// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reach classifies source and call-graph vulnerability reachability
// across Go, JavaScript/TypeScript, Python, and JVM repositories and folds
// parser file payloads into compact in-memory reachability evidence.
//
// DecodeTypedFileEnvelope and FileReachabilityFold project only the imports,
// calls, SCIP symbols, and decorators that reachability classifiers inspect,
// preserving full evidence fact ID lineage via AppendEvidenceFactIDs without
// retaining raw parser file AST payloads across active-evidence expansion.
package reach
