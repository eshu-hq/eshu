// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// Reopen is the admin reopen operation (stub; the mount lands with its manifest).
const Reopen OperationID = "reopen"

// MountReopen is a stub that registers nothing.
func MountReopen(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount reopen: not implemented")
}
