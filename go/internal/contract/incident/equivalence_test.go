// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import "testing"

func TestDecodeIncidentRoutingDeclaredEvidence(t *testing.T) {
	t.Parallel()

	got := DecodeIncidentRoutingDeclaredEvidence(
		"ent-1",
		"repo-1",
		"infra/pd.tf",
		"payments",
		12,
		map[string]any{
			"service_name":           "  Payments  ",
			"duplicate_service_name": true,
		},
	)
	if got.ServiceName != "Payments" || !got.DuplicateServiceName || got.StartLine != 12 {
		t.Fatalf("unexpected decoded declared evidence %+v", got)
	}
}
