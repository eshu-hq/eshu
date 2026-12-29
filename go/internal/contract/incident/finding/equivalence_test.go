// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"testing"
	"time"
)

func TestKeyRowFields(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	row := KeyRow{
		FindingKey: "arn:aws:guardduty:us-east-1:123:detector/d/finding/f",
		Incident: IncidentEvidence{
			IncidentUID: "incident:pd:1",
			CreatedAt:   now,
		},
	}
	if row.FindingKey == "" || !row.Incident.CreatedAt.Equal(now) {
		t.Fatalf("unexpected row %+v", row)
	}
}
