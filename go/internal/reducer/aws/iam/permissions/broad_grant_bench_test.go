// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package permissions

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func iamBroadGrantBenchCorpus(principalCount int) (resources, permissions []facts.Envelope) {
	const acct = "111122223333"
	resources = make([]facts.Envelope, 0, principalCount)
	permissions = make([]facts.Envelope, 0, principalCount*3)
	for i := 0; i < principalCount; i++ {
		roleName := fmt.Sprintf("bench-role-%d", i)
		roleARN := fmt.Sprintf("arn:aws:iam::%s:role/%s", acct, roleName)
		resources = append(resources, facts.Envelope{
			FactID: fmt.Sprintf("r-%d", i), ScopeID: "scope-bench", GenerationID: "gen-bench",
			FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"account_id": acct, "region": "global", "resource_type": "aws_iam_role",
				"resource_id": roleARN, "arn": roleARN, "name": roleName,
			},
		})
		permissions = append(permissions,
			facts.Envelope{
				FactID: fmt.Sprintf("p-allow-%d", i), ScopeID: "scope-bench", GenerationID: "gen-bench",
				FactKind: cloud.AWSIAMPermissionFactKind, SchemaVersion: "1.0.0",
				Payload: map[string]any{
					"account_id": acct, "region": "global", "principal_arn": roleARN,
					"effect": "Allow", "policy_source": "inline",
					"actions": []string{"s3:*", "kms:decrypt"}, "resources": []string{"arn:aws:s3:::public/*", "arn:aws:s3:::protected/sub/*"},
				},
			},
			facts.Envelope{
				FactID: fmt.Sprintf("p-notact-%d", i), ScopeID: "scope-bench", GenerationID: "gen-bench",
				FactKind: cloud.AWSIAMPermissionFactKind, SchemaVersion: "1.0.0",
				Payload: map[string]any{
					"account_id": acct, "region": "global", "principal_arn": roleARN,
					"effect": "Allow", "policy_source": "attached_managed",
					"not_actions": []string{"iam:*"}, "resources": []string{"*"},
				},
			},
			facts.Envelope{
				FactID: fmt.Sprintf("p-deny-%d", i), ScopeID: "scope-bench", GenerationID: "gen-bench",
				FactKind: cloud.AWSIAMPermissionFactKind, SchemaVersion: "1.0.0",
				Payload: map[string]any{
					"account_id": acct, "region": "global", "principal_arn": roleARN,
					"effect": "Deny", "policy_source": "inline",
					"actions": []string{"*"}, "not_resources": []string{"arn:aws:s3:::protected/*"},
				},
			},
		)
	}
	return resources, permissions
}

// BenchmarkExtractIAMBroadGrantRows measures broad/wildcard IAM grant
// classification, Deny/NotResources filtering, and deterministic row building.
func BenchmarkExtractIAMBroadGrantRows(b *testing.B) {
	resources, permissions := iamBroadGrantBenchCorpus(200)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rows, _, err := ExtractIAMBroadGrantRows("scope-bench", resources, permissions)
		if err != nil {
			b.Fatalf("ExtractIAMBroadGrantRows() error = %v", err)
		}
		if len(rows) != 600 {
			b.Fatalf("rows = %d, want 600 (service_wildcard + resource_wildcard + not_action per principal)", len(rows))
		}
	}
}
