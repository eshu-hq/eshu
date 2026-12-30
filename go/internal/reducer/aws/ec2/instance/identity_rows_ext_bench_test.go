// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package instance_test

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
)

// BenchmarkExtractCloudResourceNodeRowsExcludesEC2InstanceFleet measures the
// SAME fleet size through the generic ExtractCloudResourceNodeRows path
// (aws_resource_materialization.go) to prove the #5448 exclusion adds no
// meaningful per-instance cost to the generic domain: every row decodes and
// is then skipped in O(1), producing zero output rows, so the generic
// domain's cost for an all-EC2-instance generation stays bounded rather than
// growing with a second full node-row build. The sibling identity-extractor
// benchmark moved with its family to
// go/internal/reducer/aws/ec2/instance/identity_rows_bench_test.go
// (issue #6061); this file stays because it exercises the root extractor.
func BenchmarkExtractCloudResourceNodeRowsExcludesEC2InstanceFleet(b *testing.B) {
	const instanceCount = 5000
	envelopes := make([]facts.Envelope, 0, instanceCount)
	for i := 0; i < instanceCount; i++ {
		instanceID := fmt.Sprintf("i-%016d", i)
		envelopes = append(envelopes, facts.Envelope{
			FactID:   fmt.Sprintf("fact-identity-%d", i),
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    "111122223333",
				"region":        "us-east-1",
				"resource_type": "aws_ec2_instance",
				"resource_id":   instanceID,
				"arn":           "arn:aws:ec2:us-east-1:111122223333:instance/" + instanceID,
				"name":          instanceID,
				"state":         "running",
			},
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, _, err := reducercloud.ExtractCloudResourceNodeRows(envelopes)
		if err != nil {
			b.Fatalf("ExtractCloudResourceNodeRows() error = %v, want nil", err)
		}
		if len(rows) != 0 {
			b.Fatalf("len(rows) = %d, want 0 (every row is an excluded aws_ec2_instance)", len(rows))
		}
	}
}
