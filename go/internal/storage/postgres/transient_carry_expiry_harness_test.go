// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// carryCounter sums one carry counter's points whose outcome matches, from
// the proof's manual reader.
func (p *awsCarryProof) carryCounter(name, outcome string) int64 {
	p.t.Helper()
	var rm metricdata.ResourceMetrics
	if err := p.reader.Collect(context.Background(), &rm); err != nil {
		p.t.Fatalf("collect metrics: %v", err)
	}
	var total int64
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				if value, _ := point.Attributes.Value("outcome"); value.AsString() == outcome {
					total += point.Value
				}
			}
		}
	}
	return total
}

// generationStatus reads a generation's lifecycle status, "" when absent.
func (p *awsCarryProof) generationStatus(generationID string) string {
	p.t.Helper()
	var status string
	err := p.database.QueryRowContext(context.Background(),
		`SELECT status FROM scope_generations WHERE generation_id = $1`, generationID).Scan(&status)
	if err != nil {
		return ""
	}
	return status
}

// awsCarryServiceRows counts a generation's non-warning fact rows whose
// payload names service under either service key field the carried kinds use.
func (p *awsCarryProof) awsCarryServiceRows(generationID, service string) int {
	p.t.Helper()
	var n int
	if err := p.database.QueryRowContext(context.Background(), `
SELECT COUNT(*) FROM fact_records
WHERE scope_id = $1 AND generation_id = $2
  AND (payload->>'service_kind' = $3 OR payload->>'source_service' = $3)
  AND fact_kind <> 'aws_warning'`, awsCarryScopeID, generationID, service).Scan(&n); err != nil {
		p.t.Fatalf("count %s rows in %s: %v", service, generationID, err)
	}
	return n
}

// awsCarryGuardDutyBaseline commits and projects gen-1 with guardDutyFindings
// guardduty findings plus one detector, and one s3 bucket, all observed at
// observed. It returns the number of collector rows gen-1 holds.
func awsCarryGuardDutyBaseline(p *awsCarryProof, guardDutyFindings int, observed time.Time) int {
	p.t.Helper()
	own := []facts.Envelope{
		awsCarryResource("gen-1", "guardduty", "detector-1", observed),
		awsCarryResource("gen-1", "s3", "bucket-1", observed),
	}
	for i := 1; i <= guardDutyFindings; i++ {
		own = append(own, awsCarryFinding("gen-1", "guardduty", fmt.Sprintf("gd-%d", i), "ACTIVE", observed))
	}
	p.planAndCommit("gen-1", own)
	return len(own)
}
