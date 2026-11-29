// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation

import (
	"errors"
	"net/http"
)

// CollectorFailuresAcknowledge is the operator acknowledgement of a
// collector terminal failure (eshu-hq/eshu-api#320), POST
// /api/v0/admin/collector-failures/acknowledge.
const CollectorFailuresAcknowledge OperationID = "collector_failures_acknowledge"

// MountCollectorFailuresAcknowledge is not implemented yet.
func MountCollectorFailuresAcknowledge(mux *http.ServeMux, _ Deps) error {
	if mux == nil {
		return errors.New("mount collector failures acknowledge: nil mux")
	}
	return errors.New("mount collector failures acknowledge: not implemented")
}

// collectorFailuresAcknowledgeGrants is empty until the mount lands.
var collectorFailuresAcknowledgeGrants = []Grant{}
