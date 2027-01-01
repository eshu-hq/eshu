// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func appendBundledAWSPacksToCorpus(repoRoot string, corpus *correlationDSLCorpus) error {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repo root for bundled AWS packs: %w", err)
	}
	packsDir := filepath.Join(absRoot, "go", "internal", "correlation", "pack", "bundled", "aws")
	entries, err := os.ReadDir(packsDir)
	if err != nil {
		return fmt.Errorf("read bundled AWS packs dir %s: %w", packsDir, err)
	}

	var diskNames []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		diskNames = append(diskNames, strings.TrimSuffix(entry.Name(), ".yaml"))
	}
	slices.Sort(diskNames)

	builders := map[string]func(string) correlationDSLCorpus{
		"ec2_block_device_kms_posture": bundledAWSKMSPostureCorpus,
		"ec2_instance_identity":        bundledAWSEC2InstanceIdentityCorpus,
		"ec2_uses_profile":             bundledAWSEC2UsesProfileCorpus,
		"iam_can_assume":               bundledAWSIAMCanAssumeCorpus,
		"iam_instance_profile_role":    bundledAWSIAMInstanceProfileRoleCorpus,
		"rds_posture":                  bundledAWSRDSPostureCorpus,
		"s3_external_principal_grant":  bundledAWSS3ExternalPrincipalGrantCorpus,
		"s3_internet_exposure":         bundledAWSS3InternetExposureCorpus,
		"s3_logs_to":                   bundledAWSS3LogsToCorpus,
		"security_group_cidr":          bundledAWSSecurityGroupCIDRCorpus,
		"security_group_rule":          bundledAWSSecurityGroupRuleCorpus,
	}
	wantNames := make([]string, 0, len(builders))
	for name := range builders {
		wantNames = append(wantNames, name)
	}
	slices.Sort(wantNames)
	if !slices.Equal(diskNames, wantNames) {
		return fmt.Errorf("bundled AWS packs on disk (%v) do not match conformance specs (%v)", diskNames, wantNames)
	}

	for _, name := range wantNames {
		packPath := filepath.Join(packsDir, name+".yaml")
		sub := builders[name](packPath)
		corpus.ValidPacks = append(corpus.ValidPacks, sub.ValidPacks...)
		corpus.Positive = append(corpus.Positive, sub.Positive...)
		corpus.Negative = append(corpus.Negative, sub.Negative...)
		corpus.Ambiguous = append(corpus.Ambiguous, sub.Ambiguous...)
		corpus.Retraction = append(corpus.Retraction, sub.Retraction...)
	}
	return nil
}

func bundledAWSEC2UsesProfileCorpus(packPath string) correlationDSLCorpus {
	profARN := "arn:aws:iam::123456789012:instance-profile/app"
	dupARN := "arn:aws:iam::123456789012:instance-profile/dup"
	prof := correlationDSLFact{
		ID: "prof-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "aws-global",
			"resource_type": "aws_iam_instance_profile", "resource_id": profARN, "arn": profARN,
		},
	}
	inst1 := correlationDSLFact{
		ID: "inst-1", Kind: "ec2_instance_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"instance_id": "i-1", "instance_profile_arn": profARN,
		},
	}
	inst2 := correlationDSLFact{
		ID: "inst-2", Kind: "ec2_instance_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"instance_id": "i-2", "instance_profile_arn": profARN,
		},
	}
	instTomb := inst1
	instTomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID:                "bundled-ec2-uses-profile-positive",
			Pack:              packPath,
			Facts:             []correlationDSLFact{prof, inst1},
			ExpectIntentKinds: []string{"edge", "admission_decision"},
			ExpectTruthLevel:  "derived",
		}},
		Negative: []correlationDSLCase{{
			ID:   "bundled-ec2-uses-profile-negative-unscanned",
			Pack: packPath,
			Facts: []correlationDSLFact{{
				ID: "inst-missing", Kind: "ec2_instance_posture", ScopeID: correlationDSLWriterScope,
				Attributes: map[string]any{
					"account_id": "123456789012", "region": "us-east-1",
					"instance_id": "i-missing", "instance_profile_arn": "arn:aws:iam::123456789012:instance-profile/missing",
				},
			}},
			ExpectState: "missing_evidence",
		}},
		Ambiguous: []correlationDSLCase{{
			ID:   "bundled-ec2-uses-profile-ambiguous-dup-profile",
			Pack: packPath,
			Facts: []correlationDSLFact{
				{ID: "dup-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_instance_profile", "resource_id": "dup-1", "arn": dupARN}},
				{ID: "dup-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_instance_profile", "resource_id": "dup-2", "arn": dupARN}},
				{ID: "inst-dup", Kind: "ec2_instance_posture", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "instance_id": "i-dup", "instance_profile_arn": dupARN}},
			},
			ExpectReason: "index_ambiguous",
		}},
		Retraction: []correlationDSLRetract{{
			ID:                    "bundled-ec2-uses-profile-retraction",
			Pack:                  packPath,
			InitialFacts:          []correlationDSLFact{prof, inst1, inst2},
			RemainingFacts:        []correlationDSLFact{prof, instTomb, inst2},
			RetractLeftID:         inst1.ID,
			SiblingLeftID:         inst2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("ec2_uses_profile", inst1.ID)},
		}},
	}
}

func bundledAWSIAMInstanceProfileRoleCorpus(packPath string) correlationDSLCorpus {
	roleARN := "arn:aws:iam::123456789012:role/app-role"
	dupARN := "arn:aws:iam::123456789012:role/dup-role"
	role := correlationDSLFact{
		ID: "role-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_iam_role", "resource_id": "app-role", "arn": roleARN},
	}
	prof1 := correlationDSLFact{
		ID: "prof-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_iam_instance_profile", "resource_id": "prof-1",
			"attributes": map[string]any{"role_arns": []any{roleARN}},
		},
	}
	prof2 := correlationDSLFact{
		ID: "prof-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_iam_instance_profile", "resource_id": "prof-2",
			"attributes": map[string]any{"role_arns": []any{roleARN}},
		},
	}
	profTomb := prof1
	profTomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID:                "bundled-iam-instance-profile-role-positive",
			Pack:              packPath,
			Facts:             []correlationDSLFact{role, prof1},
			ExpectIntentKinds: []string{"edge", "admission_decision"},
			ExpectTruthLevel:  "derived",
		}},
		Negative: []correlationDSLCase{{
			ID:   "bundled-iam-instance-profile-role-negative-unscanned",
			Pack: packPath,
			Facts: []correlationDSLFact{{
				ID: "prof-ghost", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
				Attributes: map[string]any{
					"account_id": "123456789012", "region": "us-east-1",
					"resource_type": "aws_iam_instance_profile", "resource_id": "prof-ghost",
					"attributes": map[string]any{"role_arns": []any{"arn:aws:iam::123456789012:role/ghost"}},
				},
			}},
			ExpectState: "missing_evidence",
		}},
		Ambiguous: []correlationDSLCase{{
			ID:   "bundled-iam-instance-profile-role-ambiguous",
			Pack: packPath,
			Facts: []correlationDSLFact{
				{ID: "r-dup-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_iam_role", "resource_id": "dup-1", "arn": dupARN}},
				{ID: "r-dup-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_iam_role", "resource_id": "dup-2", "arn": dupARN}},
				{ID: "p-dup", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_iam_instance_profile", "resource_id": "p-dup", "attributes": map[string]any{"role_arns": []any{dupARN}}}},
			},
			ExpectReason: "index_ambiguous",
		}},
		Retraction: []correlationDSLRetract{{
			ID:                    "bundled-iam-instance-profile-role-retraction",
			Pack:                  packPath,
			InitialFacts:          []correlationDSLFact{role, prof1, prof2},
			RemainingFacts:        []correlationDSLFact{role, profTomb, prof2},
			RetractLeftID:         prof1.ID,
			SiblingLeftID:         prof2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("iam_instance_profile_role", prof1.ID, roleARN)},
		}},
	}
}

func bundledAWSS3ExternalPrincipalGrantCorpus(packPath string) correlationDSLCorpus {
	bucket := correlationDSLFact{
		ID: "b-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"},
	}
	bucket2 := correlationDSLFact{
		ID: "b-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::archive", "arn": "arn:aws:s3:::archive", "name": "archive"},
	}
	grant1 := correlationDSLFact{
		ID: "g-1", Kind: "s3_external_principal_grant", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"bucket_name": "orders", "principal_kind": "aws_account", "principal_value": "222222222222", "grant_outcome": "cross_account", "is_public": false, "is_cross_account": true, "is_service_principal": false},
	}
	grant2 := correlationDSLFact{
		ID: "g-2", Kind: "s3_external_principal_grant", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"bucket_name": "archive", "principal_kind": "public", "principal_value": "*", "grant_outcome": "public", "is_public": true, "is_cross_account": false, "is_service_principal": false},
	}
	grantTomb := grant1
	grantTomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID:                "bundled-s3-external-principal-grant-positive",
			Pack:              packPath,
			Facts:             []correlationDSLFact{bucket, grant1},
			ExpectIntentKinds: []string{"node", "edge", "admission_decision"},
			ExpectTruthLevel:  "derived",
		}},
		Negative: []correlationDSLCase{{
			ID:   "bundled-s3-external-principal-grant-negative-unsupported",
			Pack: packPath,
			Facts: []correlationDSLFact{
				bucket,
				{ID: "g-bad", Kind: "s3_external_principal_grant", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"bucket_name": "orders", "principal_kind": "unsupported", "principal_value": "AWS", "grant_outcome": "unsupported_principal", "is_public": false, "is_cross_account": false, "is_service_principal": false}},
			},
			ExpectState: "rejected",
		}},
		Ambiguous: []correlationDSLCase{{
			ID:   "bundled-s3-external-principal-grant-ambiguous",
			Pack: packPath,
			Facts: []correlationDSLFact{
				{ID: "b-dup-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "dup-1", "name": "dup-bucket"}},
				{ID: "b-dup-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-west-2", "resource_type": "aws_s3_bucket", "resource_id": "dup-2", "name": "dup-bucket"}},
				{ID: "g-dup", Kind: "s3_external_principal_grant", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"bucket_name": "dup-bucket", "principal_kind": "public", "principal_value": "*", "grant_outcome": "public", "is_public": true, "is_cross_account": false, "is_service_principal": false}},
			},
			ExpectReason: "index_ambiguous",
		}},
		Retraction: []correlationDSLRetract{{
			ID:                    "bundled-s3-external-principal-grant-retraction",
			Pack:                  packPath,
			InitialFacts:          []correlationDSLFact{bucket, bucket2, grant1, grant2},
			RemainingFacts:        []correlationDSLFact{bucket, bucket2, grantTomb, grant2},
			RetractLeftID:         grant1.ID,
			SiblingLeftID:         grant2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("s3_external_principal_grant", grant1.ID)},
		}},
	}
}

func bundledAWSS3LogsToCorpus(packPath string) correlationDSLCorpus {
	src1 := correlationDSLFact{
		ID: "b-src1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::app-1", "arn": "arn:aws:s3:::app-1", "name": "app-1"},
	}
	src2 := correlationDSLFact{
		ID: "b-src2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::app-2", "arn": "arn:aws:s3:::app-2", "name": "app-2"},
	}
	dst := correlationDSLFact{
		ID: "b-dst", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::logs", "arn": "arn:aws:s3:::logs", "name": "logs"},
	}
	p1 := correlationDSLFact{
		ID: "p-1", Kind: "s3_bucket_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "bucket_name": "app-1", "logging_target_bucket": "logs"},
	}
	p2 := correlationDSLFact{
		ID: "p-2", Kind: "s3_bucket_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "bucket_name": "app-2", "logging_target_bucket": "logs"},
	}
	p1Tomb := p1
	p1Tomb.Tombstone = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID:                "bundled-s3-logs-to-positive",
			Pack:              packPath,
			Facts:             []correlationDSLFact{src1, dst, p1},
			ExpectIntentKinds: []string{"edge", "admission_decision"},
			ExpectTruthLevel:  "derived",
		}},
		Negative: []correlationDSLCase{{
			ID:   "bundled-s3-logs-to-negative-missing-target",
			Pack: packPath,
			Facts: []correlationDSLFact{
				src1,
				{ID: "p-miss", Kind: "s3_bucket_posture", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "bucket_name": "app-1", "logging_target_bucket": "ghost-logs"}},
			},
			ExpectState: "missing_evidence",
		}},
		Ambiguous: []correlationDSLCase{{
			ID:   "bundled-s3-logs-to-ambiguous-target",
			Pack: packPath,
			Facts: []correlationDSLFact{
				src1,
				{ID: "b-dup-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "dup-1", "name": "dup-logs"}},
				{ID: "b-dup-2", Kind: "aws_resource", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-west-2", "resource_type": "aws_s3_bucket", "resource_id": "dup-2", "name": "dup-logs"}},
				{ID: "p-dup", Kind: "s3_bucket_posture", ScopeID: correlationDSLWriterScope, Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "bucket_name": "app-1", "logging_target_bucket": "dup-logs"}},
			},
			ExpectReason: "index_ambiguous",
		}},
		Retraction: []correlationDSLRetract{{
			ID:                    "bundled-s3-logs-to-retraction",
			Pack:                  packPath,
			InitialFacts:          []correlationDSLFact{src1, src2, dst, p1, p2},
			RemainingFacts:        []correlationDSLFact{src1, src2, dst, p1Tomb, p2},
			RetractLeftID:         p1.ID,
			SiblingLeftID:         p2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("s3_logs_to", p1.ID, "logs")},
		}},
	}
}

func bundledAWSKMSPostureCorpus(packPath string) correlationDSLCorpus {
	keyARN := "arn:aws:kms:us-east-1:123456789012:key/cmk-1"
	key := correlationDSLFact{
		ID: "k-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_kms_key", "resource_id": "cmk-1", "arn": keyARN, "attributes": map[string]any{"key_manager": "CUSTOMER"}},
	}
	vol1 := correlationDSLFact{
		ID: "v-1", Kind: "aws_resource", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_volume", "resource_id": "vol-1", "attributes": map[string]any{"encrypted": true, "attachments": []any{map[string]any{"instance_id": "i-1", "state": "attached"}}}},
	}
	rel1 := correlationDSLFact{
		ID: "rel-1", Kind: "aws_relationship", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "relationship_type": "ec2_volume_uses_kms_key", "source_resource_id": "vol-1", "target_arn": keyARN},
	}
	inst1 := correlationDSLFact{
		ID: "p-1", Kind: "ec2_instance_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "instance_id": "i-1", "block_devices": []any{map[string]any{"volume_id": "vol-1"}}},
	}
	inst2 := correlationDSLFact{
		ID: "p-2", Kind: "ec2_instance_posture", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{"account_id": "123456789012", "region": "us-east-1", "instance_id": "i-2", "block_devices": []any{}},
	}
	inst1Tomb := inst1
	inst1Tomb.Tombstone = true
	instStale := inst1
	instStale.ID = "p-stale"
	instStale.Stale = true
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{{
			ID:                "bundled-ec2-kms-posture-positive",
			Pack:              packPath,
			Facts:             []correlationDSLFact{key, vol1, rel1, inst1},
			ExpectIntentKinds: []string{"node_properties", "admission_decision"},
			ExpectTruthLevel:  "derived",
		}},
		Negative: []correlationDSLCase{{
			ID:          "bundled-ec2-kms-posture-negative-stale",
			Pack:        packPath,
			Facts:       []correlationDSLFact{key, vol1, rel1, instStale},
			ExpectState: "stale",
		}},
		Retraction: []correlationDSLRetract{{
			ID:                    "bundled-ec2-kms-posture-retraction",
			Pack:                  packPath,
			InitialFacts:          []correlationDSLFact{key, vol1, rel1, inst1, inst2},
			RemainingFacts:        []correlationDSLFact{key, vol1, rel1, inst1Tomb, inst2},
			RetractLeftID:         inst1.ID,
			SiblingLeftID:         inst2.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID("ec2_block_device_kms_posture", inst1.ID)},
		}},
	}
}
