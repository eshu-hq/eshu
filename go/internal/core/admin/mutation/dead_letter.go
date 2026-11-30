// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// DeadLetter is the dead_letter admin mutation.
const DeadLetter OperationID = "dead_letter"

// MountDeadLetter is not implemented yet.
func MountDeadLetter(_ *http.ServeMux, _ Deps) error {
	return errors.New("mount dead_letter: not implemented")
}
