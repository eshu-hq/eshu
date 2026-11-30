// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// Reindex is the reindex admin mutation.
const Reindex OperationID = "reindex"

// MountReindex is not implemented yet.
func MountReindex(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount reindex: not implemented")
}
