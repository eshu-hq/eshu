// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// RecoverGenerations is the wedged-generation recovery (eshu-hq/eshu-api#327),
// POST /api/v0/admin/recover-generations.
const RecoverGenerations OperationID = "recover_generations"

// MountRecoverGenerations is not implemented yet.
func MountRecoverGenerations(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount recover-generations: not implemented")
}
