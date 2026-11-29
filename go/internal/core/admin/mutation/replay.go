// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// Replay is the admin replay operation (stub; the mount lands with its manifest).
const Replay OperationID = "replay"

// MountReplay is a stub that registers nothing.
func MountReplay(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount replay: not implemented")
}
