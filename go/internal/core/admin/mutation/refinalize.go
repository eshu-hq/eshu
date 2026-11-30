// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// Refinalize is the scope projection re-enqueue and rebuild reset
// (eshu-hq/eshu-api#328), POST /api/v0/admin/refinalize.
const Refinalize OperationID = "refinalize"

// MountRefinalize is not implemented yet.
func MountRefinalize(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount refinalize: not implemented")
}
