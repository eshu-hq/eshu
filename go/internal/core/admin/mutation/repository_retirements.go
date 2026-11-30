// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import "net/http"

// RepositoryRetirements is the operator repository retirement purge
// (eshu-hq/eshu-api#333), POST /api/v0/admin/repository-retirements.
const RepositoryRetirements OperationID = "repository_retirements"

// MountRepositoryRetirements is a compile-only stub that registers nothing.
func MountRepositoryRetirements(_ *http.ServeMux, _ Deps) error {
	return nil
}
