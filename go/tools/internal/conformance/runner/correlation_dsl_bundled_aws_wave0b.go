// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

func bundledAWSIAMCanAssumeCorpus(packPath string) correlationDSLCorpus {
	roleARN := "arn:aws:iam::123456789012:role/app"
	userARN := "arn:aws:iam::123456789012:user/breakglass"
	siblingARN := "arn:aws:iam::123456789012:role/sibling"
	dupARN := "arn:aws:iam::123456789012:role/dup"
	role := correlationDSLFact{
		ID: "r-role", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": roleARN, "arn": roleARN},
	}
	user := correlationDSLFact{
		ID: "r-user", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_user", "resource_id": userARN, "arn": userARN},
	}
	sibling := correlationDSLFact{
		ID: "r-sibling", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": siblingARN, "arn": siblingARN},
	}
	target := correlationDSLFact{
		ID: "r-target", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": "arn:aws:iam::123456789012:role/target", "arn": "arn:aws:iam::123456789012:role/target"},
	}
	perm := correlationDSLFact{
		ID: "p-1", Kind: "aws_iam_permission", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "aws-global",
			"principal_arn": "arn:aws:iam::123456789012:role/target", "policy_source": "trust", "effect": "Allow",
			"assume_principals": []any{roleARN, userARN},
		},
	}
	target2ARN := "arn:aws:iam::123456789012:role/target-2"
	target2 := correlationDSLFact{
		ID: "r-target-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": target2ARN, "arn": target2ARN},
	}
	perm2 := correlationDSLFact{
		ID: "p-2", Kind: "aws_iam_permission", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "aws-global",
			"principal_arn": target2ARN, "policy_source": "trust", "effect": "Allow",
			"assume_principals": []any{siblingARN},
		},
	}
	permTomb := perm
	permTomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID: "bundled-iam-can-assume-positive", Pack: packPath,
			Facts:             []correlationDSLFact{role, user, target, perm},
			ExpectIntentKinds: []string{"edge", "admission_decision"}, ExpectTruthLevel: "derived",
		}, {
			ID: "bundled-iam-can-assume-dup-resource-first-writer", Pack: packPath,
			Facts: []correlationDSLFact{
				target,
				{ID: "dup-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": "dup-1", "arn": dupARN}},
				{ID: "dup-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": "dup-2", "arn": dupARN}},
				{ID: "p-dup", Kind: "aws_iam_permission", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{
					"principal_arn": "arn:aws:iam::123456789012:role/target", "policy_source": "trust", "effect": "Allow",
					"assume_principals": []any{dupARN},
				}},
			},
			ExpectIntentKinds: []string{"edge", "admission_decision"}, ExpectTruthLevel: "derived",
		}},
		Negative: []correlationDSLCase{{
			ID: "bundled-iam-can-assume-negative-wildcard", Pack: packPath,
			Facts: []correlationDSLFact{target, {
				ID: "p-wild", Kind: "aws_iam_permission", ScopeID: correlationDSLWriterScope,
				Attributes: map[string]any{
					"principal_arn": "arn:aws:iam::123456789012:role/target", "policy_source": "trust", "effect": "Allow",
					"assume_principals": []any{"*"},
				},
			}},
			ExpectState: "missing_evidence",
		}},
		Retraction: []correlationDSLRetract{{
			ID: "bundled-iam-can-assume-retraction", Pack: packPath,
			InitialFacts:   []correlationDSLFact{role, user, sibling, target, target2, perm, perm2},
			RemainingFacts: []correlationDSLFact{role, user, sibling, target, target2, permTomb, perm2},
			RetractLeftID:  perm.ID, SiblingLeftID: perm2.ID,
			ExpectedRetractedKeys: []string{
				firstPartyStableID("iam_can_assume", perm.ID, roleARN),
				firstPartyStableID("iam_can_assume", perm.ID, userARN),
			},
		}},
	}
}

func bundledAWSEC2InstanceIdentityCorpus(packPath string) correlationDSLCorpus {
	inst := correlationDSLFact{
		ID: "i-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance",
			"resource_id": "i-1", "arn": "arn:aws:ec2:us-east-1:123456789012:instance/i-1",
			"attributes": map[string]any{"ami_id": "ami-1"},
		},
	}
	inst2 := inst
	inst2.ID = "i-2"
	inst2.Attributes = map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance",
		"resource_id": "i-2", "attributes": map[string]any{"ami_id": "ami-2"},
	}
	tomb := inst
	tomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID: "bundled-ec2-identity-positive", Pack: packPath, Facts: []correlationDSLFact{inst},
			ExpectIntentKinds: []string{"node_properties", "admission_decision"}, ExpectTruthLevel: "derived",
		}},
		Negative: []correlationDSLCase{{
			ID: "bundled-ec2-identity-negative-no-ami", Pack: packPath,
			Facts: []correlationDSLFact{{
				ID: "i-bare", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
				Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-bare"},
			}},
			ExpectState: "rejected",
		}},
		Retraction: []correlationDSLRetract{{
			ID: "bundled-ec2-identity-retraction", Pack: packPath,
			InitialFacts: []correlationDSLFact{inst, inst2}, RemainingFacts: []correlationDSLFact{tomb, inst2},
			RetractLeftID: inst.ID, SiblingLeftID: inst2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("ec2_instance_identity", inst.ID)},
		}},
	}
}

func bundledAWSRDSPostureCorpus(packPath string) correlationDSLCorpus {
	arn := "arn:aws:rds:us-east-1:123456789012:db:orders"
	res := correlationDSLFact{
		ID: "r-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn},
	}
	res2 := res
	res2.ID = "r-2"
	res2.Attributes = map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": "arn:aws:rds:us-east-1:123456789012:db:other", "arn": "arn:aws:rds:us-east-1:123456789012:db:other"}
	posture := correlationDSLFact{
		ID: "p-1", Kind: "rds_instance_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
			"resource_id": arn, "arn": arn, "identifier": "orders", "engine": "postgres",
			"publicly_accessible": true, "storage_encrypted": true, "iam_database_authentication_enabled": true,
			"multi_az": true, "deletion_protection": true, "backup_retention_period": 7,
			"performance_insights_enabled": true, "performance_insights_retention_days": 7,
		},
	}
	posture2 := posture
	posture2.ID = "p-2"
	posture2.Attributes = map[string]any{
		"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance",
		"resource_id": "arn:aws:rds:us-east-1:123456789012:db:other", "arn": "arn:aws:rds:us-east-1:123456789012:db:other",
		"publicly_accessible": false, "storage_encrypted": true, "iam_database_authentication_enabled": false,
		"multi_az": false, "deletion_protection": false, "backup_retention_period": 1,
		"performance_insights_enabled": false, "performance_insights_retention_days": 0,
	}
	tomb := posture
	tomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID: "bundled-rds-posture-positive", Pack: packPath, Facts: []correlationDSLFact{res, posture},
			ExpectIntentKinds: []string{"node_properties", "admission_decision"}, ExpectTruthLevel: "derived",
		}, {
			ID: "bundled-rds-posture-dup-resource-first-writer", Pack: packPath,
			Facts: []correlationDSLFact{
				res,
				{ID: "r-dup", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": arn, "arn": arn}},
				posture,
			},
			ExpectIntentKinds: []string{"node_properties", "admission_decision"}, ExpectTruthLevel: "derived",
		}},
		Negative: []correlationDSLCase{{
			ID: "bundled-rds-posture-negative-unscanned", Pack: packPath, Facts: []correlationDSLFact{posture},
			ExpectState: "missing_evidence",
		}},
		Retraction: []correlationDSLRetract{{
			ID: "bundled-rds-posture-retraction", Pack: packPath,
			InitialFacts:   []correlationDSLFact{res, res2, posture, posture2},
			RemainingFacts: []correlationDSLFact{res, res2, tomb, posture2},
			RetractLeftID:  posture.ID, SiblingLeftID: posture2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("rds_posture", posture.ID)},
		}},
	}
}

func bundledAWSS3InternetExposureCorpus(packPath string) correlationDSLCorpus {
	bucket := correlationDSLFact{
		ID: "b-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"},
	}
	bucket2 := bucket
	bucket2.ID = "b-2"
	bucket2.Attributes = map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::logs", "arn": "arn:aws:s3:::logs", "name": "logs"}
	posture := correlationDSLFact{
		ID: "p-1", Kind: "s3_bucket_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"bucket_name": "orders", "policy_grants_public": true, "restrict_public_buckets": false, "block_public_access_all": false},
	}
	posture2 := correlationDSLFact{
		ID: "p-2", Kind: "s3_bucket_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"bucket_name": "logs", "policy_grants_public": false, "ignore_public_acls": true},
	}
	tomb := posture
	tomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID: "bundled-s3-exposure-positive", Pack: packPath, Facts: []correlationDSLFact{bucket, posture},
			ExpectIntentKinds: []string{"node_properties", "admission_decision"}, ExpectTruthLevel: "derived",
		}, {
			ID: "bundled-s3-exposure-dup-bucket-first-writer", Pack: packPath,
			Facts: []correlationDSLFact{
				bucket,
				{ID: "b-dup", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-west-2", "resource_type": "aws_s3_bucket", "resource_id": "dup", "name": "orders"}},
				posture,
			},
			ExpectIntentKinds: []string{"node_properties", "admission_decision"}, ExpectTruthLevel: "derived",
		}},
		Negative: []correlationDSLCase{{
			ID: "bundled-s3-exposure-negative-unscanned", Pack: packPath, Facts: []correlationDSLFact{posture},
			ExpectState: "missing_evidence",
		}},
		Retraction: []correlationDSLRetract{{
			ID: "bundled-s3-exposure-retraction", Pack: packPath,
			InitialFacts:   []correlationDSLFact{bucket, bucket2, posture, posture2},
			RemainingFacts: []correlationDSLFact{bucket, bucket2, tomb, posture2},
			RetractLeftID:  posture.ID, SiblingLeftID: posture2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("s3_internet_exposure", posture.ID)},
		}},
	}
}

func bundledAWSSecurityGroupCIDRCorpus(packPath string) correlationDSLCorpus {
	rule := correlationDSLFact{
		ID: "sg-1", Kind: "aws_security_group_rule", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "cidr_ipv4", "source_value": "10.1.2.3/8"},
	}
	rule2 := correlationDSLFact{
		ID: "sg-2", Kind: "aws_security_group_rule", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "prefix_list", "source_value": "pl-1234"},
	}
	tomb := rule
	tomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID: "bundled-sg-cidr-positive", Pack: packPath, Facts: []correlationDSLFact{rule, rule2},
			ExpectIntentKinds: []string{"node", "admission_decision"}, ExpectTruthLevel: "derived",
		}},
		Negative: []correlationDSLCase{{
			ID: "bundled-sg-cidr-negative-bad-cidr", Pack: packPath,
			Facts: []correlationDSLFact{{
				ID: "sg-bad", Kind: "aws_security_group_rule", ScopeID: correlationDSLWriterScope,
				Attributes: map[string]any{"source_kind": "cidr_ipv4", "source_value": "not-a-cidr"},
			}},
			ExpectState: "missing_evidence",
		}},
		Retraction: []correlationDSLRetract{{
			ID: "bundled-sg-cidr-retraction", Pack: packPath,
			InitialFacts: []correlationDSLFact{rule, rule2}, RemainingFacts: []correlationDSLFact{tomb, rule2},
			RetractLeftID: rule.ID, SiblingLeftID: rule2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("security_group_cidr", rule.ID)},
		}},
	}
}

func bundledAWSSecurityGroupRuleCorpus(packPath string) correlationDSLCorpus {
	sg := correlationDSLFact{
		ID: "sg-res", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1"},
	}
	rule := correlationDSLFact{
		ID: "sg-1", Kind: "aws_security_group_rule", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": 443, "to_port": 443, "source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8"},
	}
	rule2 := correlationDSLFact{
		ID: "sg-2", Kind: "aws_security_group_rule", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "from_port": 80, "to_port": 80, "source_kind": "cidr_ipv4", "source_value": "192.168.0.0/16"},
	}
	tomb := rule
	tomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID: "bundled-sg-rule-positive", Pack: packPath, Facts: []correlationDSLFact{sg, rule, rule2},
			ExpectIntentKinds: []string{"node", "admission_decision"}, ExpectTruthLevel: "derived",
		}},
		Negative: []correlationDSLCase{{
			ID: "bundled-sg-rule-negative-unscanned", Pack: packPath, Facts: []correlationDSLFact{rule},
			ExpectState: "missing_evidence",
		}},
		Retraction: []correlationDSLRetract{{
			ID: "bundled-sg-rule-retraction", Pack: packPath,
			InitialFacts: []correlationDSLFact{sg, rule, rule2}, RemainingFacts: []correlationDSLFact{sg, tomb, rule2},
			RetractLeftID: rule.ID, SiblingLeftID: rule2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("security_group_rule", rule.ID)},
		}},
	}
}
