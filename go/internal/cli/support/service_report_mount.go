// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package support

import (
	"errors"
	"net/http"
)

// MountServiceReportCompose registers ONLY the
// POST /api/v0/service/report/compose route on mux through the existing
// composeReport handler on Handlers. Callers mount this single route without
// exposing the other four CLI-support endpoints. A nil mux registers nothing
// and returns a non-nil error.
func MountServiceReportCompose(mux *http.ServeMux) error {
	if mux == nil {
		return errors.New("support: MountServiceReportCompose requires a non-nil mux")
	}
	mux.HandleFunc("POST /api/v0/service/report/compose", (&Handlers{}).composeReport)
	return nil
}
