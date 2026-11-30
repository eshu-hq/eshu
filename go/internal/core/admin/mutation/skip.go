// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// Skip is the skip admin mutation.
const Skip OperationID = "skip"

// MountSkip is not implemented yet.
func MountSkip(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount skip: not implemented")
}
