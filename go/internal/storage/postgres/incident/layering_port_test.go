// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentstore

import (
	"testing"

	incidentcontract "github.com/eshu-hq/eshu/go/internal/contract/incident"
)

func TestIncidentStoreUsesLayer0IncidentContract(t *testing.T) {
	t.Parallel()

	var u incidentcontract.IncidentURL
	if u.ProviderIncidentID != "" {
		t.Fatalf("unexpected zero value %+v", u)
	}
}
