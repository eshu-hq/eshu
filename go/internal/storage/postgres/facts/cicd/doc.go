// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cicd loads retained CI/CD run-history facts from Postgres for
// exact provider/run/attempt keys and for scope-patch snapshot rebuilds.
//
// Reads rank tombstones before filtering, recover payload-bearing artifact
// predecessors only as routing identity, and fail closed when the result
// exceeds the 12,000-fact safety cap. Empty scope, generation, or key sets
// return nil without issuing an unconstrained scan. Callers pass a
// db.ExecQueryer; the package never imports storage/postgres root.
package cicd
