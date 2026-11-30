// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// Backfill is the backfill admin mutation.
const Backfill OperationID = "backfill"

// MountBackfill is not implemented yet.
func MountBackfill(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount backfill: not implemented")
}
