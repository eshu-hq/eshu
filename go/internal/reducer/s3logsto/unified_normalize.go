// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3logsto

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func elbv2LogSourceType(lbType string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(lbType)) {
	case "", "application":
		return "alb_access_logs", true
	case "network":
		return "nlb_access_logs", true
	default:
		return "", false
	}
}

func unifiedResolutionPriority(mode string) int {
	switch mode {
	case "arn_exact":
		return 1
	case "log_group_name":
		return 2
	case "name":
		return 3
	default:
		return 99
	}
}

func buildSortedUnifiedRows(acc map[unifiedEdgeKey]*unifiedEdgeAccumulator) []map[string]any {
	keys := make([]unifiedEdgeKey, 0, len(acc))
	for k := range acc {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].sourceUID != keys[j].sourceUID {
			return keys[i].sourceUID < keys[j].sourceUID
		}
		return keys[i].targetUID < keys[j].targetUID
	})
	rows := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		entry := acc[k]
		sourceTypes := payloadcore.SortedKeys(entry.sourceTypes)
		if len(sourceTypes) == 0 {
			continue
		}
		rows = append(rows, map[string]any{
			"source_uid":          entry.sourceUID,
			"target_uid":          entry.targetUID,
			"relationship_type":   string(edgetype.LogsTo),
			"log_source_type":     sourceTypes[0],
			"log_source_types":    sourceTypes,
			"target_service_type": entry.targetServiceType,
			"resolution_mode":     entry.resolutionMode,
			"source_fact_ids":     payloadcore.SortedKeys(entry.factIDs),
		})
	}
	return rows
}

func isAWSPartition(partition string) bool {
	switch partition {
	case "aws", "aws-us-gov", "aws-cn", "aws-iso", "aws-iso-b":
		return true
	default:
		return false
	}
}

func splitS3ARN(raw string) (partition, bucket, normARN string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "arn:") {
		return "", "", "", false
	}
	parts := strings.SplitN(trimmed, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" || !isAWSPartition(parts[1]) || parts[2] != "s3" || parts[3] != "" || parts[4] != "" {
		return "", "", "", false
	}
	bucket = parts[5]
	if slash := strings.IndexByte(bucket, '/'); slash >= 0 {
		bucket = bucket[:slash]
	}
	if bucket == "" {
		return "", "", "", false
	}
	return parts[1], bucket, "arn:" + parts[1] + ":s3:::" + bucket, true
}

func extractS3BucketName(name, arn, resID string) string {
	for _, raw := range []string{name, arn, resID} {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, bucket, _, ok := splitS3ARN(trimmed); ok {
			return bucket
		}
		if strings.HasPrefix(trimmed, "s3://") {
			tail := strings.TrimPrefix(trimmed, "s3://")
			if slash := strings.IndexByte(tail, '/'); slash >= 0 {
				tail = tail[:slash]
			}
			if tail != "" {
				return tail
			}
			continue
		}
		if slash := strings.IndexByte(trimmed, '/'); slash >= 0 {
			trimmed = trimmed[:slash]
		}
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func normalizeS3ARN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if _, _, normARN, ok := splitS3ARN(trimmed); ok {
		return normARN
	}
	return trimmed
}

func normalizeCWLogGroupARN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimSuffix(trimmed, ":*")
	return trimmed
}

func extractCWLogGroupName(name, normARN, resID string) string {
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		return trimmed
	}
	if _, _, lgName, ok := parseCWLogGroupARN(normARN); ok && lgName != "" {
		return lgName
	}
	if _, _, lgName, ok := parseCWLogGroupARN(normalizeCWLogGroupARN(resID)); ok && lgName != "" {
		return lgName
	}
	return strings.TrimSpace(resID)
}

func parseCWLogGroupARN(normARN string) (acct, region, name string, ok bool) {
	if !strings.HasPrefix(normARN, "arn:") {
		return "", "", "", false
	}
	parts := strings.SplitN(normARN, ":", 7)
	if len(parts) < 7 || parts[0] != "arn" || !isAWSPartition(parts[1]) || parts[2] != "logs" || parts[5] != "log-group" {
		return "", "", "", false
	}
	return strings.TrimSpace(parts[4]), strings.TrimSpace(parts[3]), strings.TrimSuffix(strings.TrimSpace(parts[6]), ":*"), true
}

type unifiedLogIndex struct {
	s3ByName      map[string]map[string]struct{}
	s3ByARN       map[string]map[string]struct{}
	cwByARN       map[string]map[string]struct{}
	cwByName      map[string]map[string]struct{}
	cwByScopedKey map[string]map[string]struct{}
	vpcByKey      map[string]map[string]struct{}
	vpcByID       map[string]map[string]struct{}
	cfByJobKey    map[string]string
}

func newUnifiedLogIndex() *unifiedLogIndex {
	return &unifiedLogIndex{
		s3ByName:      map[string]map[string]struct{}{},
		s3ByARN:       map[string]map[string]struct{}{},
		cwByARN:       map[string]map[string]struct{}{},
		cwByName:      map[string]map[string]struct{}{},
		cwByScopedKey: map[string]map[string]struct{}{},
		vpcByKey:      map[string]map[string]struct{}{},
		vpcByID:       map[string]map[string]struct{}{},
		cfByJobKey:    map[string]string{},
	}
}

func addSetEntry(m map[string]map[string]struct{}, key, uid string) {
	if key == "" || uid == "" {
		return
	}
	set, ok := m[key]
	if !ok {
		set = map[string]struct{}{}
		m[key] = set
	}
	set[uid] = struct{}{}
}

func singleUID(set map[string]struct{}) (string, bool) {
	if len(set) != 1 {
		return "", false
	}
	for uid := range set {
		return uid, true
	}
	return "", false
}

func (i *unifiedLogIndex) addResource(_ string, res awsv1.Resource) {
	resID := payloadcore.FirstNonBlank(res.ResourceID, payloadcore.DerefString(res.ARN))
	if resID == "" {
		return
	}
	uid := cloudjoin.CloudResourceUID(res.AccountID, res.Region, res.ResourceType, resID)
	arn := strings.TrimSpace(payloadcore.DerefString(res.ARN))
	name := strings.TrimSpace(payloadcore.DerefString(res.Name))

	switch res.ResourceType {
	case awsv1.ResourceTypeS3Bucket:
		bucketName := extractS3BucketName(name, arn, resID)
		if bucketName != "" {
			addSetEntry(i.s3ByName, bucketName, uid)
		}
		if arn != "" {
			addSetEntry(i.s3ByARN, normalizeS3ARN(arn), uid)
		} else if bucketName != "" {
			addSetEntry(i.s3ByARN, "arn:aws:s3:::"+bucketName, uid)
		}
	case "aws_cloudwatch_logs_log_group", "aws_cloudwatch_log_group":
		normARN := normalizeCWLogGroupARN(arn)
		if normARN != "" {
			addSetEntry(i.cwByARN, normARN, uid)
		}
		lgName := extractCWLogGroupName(name, normARN, resID)
		if lgName != "" {
			addSetEntry(i.cwByName, lgName, uid)
			addSetEntry(i.cwByScopedKey, res.AccountID+"|"+res.Region+"|"+lgName, uid)
		}
	case awsv1.ResourceTypeEC2VPC:
		addSetEntry(i.vpcByID, resID, uid)
		addSetEntry(i.vpcByKey, res.AccountID+"|"+res.Region+"|"+resID, uid)
	case factschema.FactKindCloudflareLogpushJob:
		i.cfByJobKey[res.AccountID+"|"+resID] = uid
		i.cfByJobKey[resID] = uid
	}
}

func (i *unifiedLogIndex) resolveS3Target(raw string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if _, bucket, normARN, ok := splitS3ARN(trimmed); ok {
		if uid, found := singleUID(i.s3ByARN[normARN]); found {
			return uid, "arn_exact", true
		}
		if len(i.s3ByARN[normARN]) > 1 {
			return "", "", false
		}
		if uid, found := singleUID(i.s3ByName[bucket]); found {
			return uid, "name", true
		}
		return "", "", false
	}
	bucket := extractS3BucketName(trimmed, "", "")
	if uid, ok := singleUID(i.s3ByName[bucket]); ok {
		return uid, "name", true
	}
	return "", "", false
}

func (i *unifiedLogIndex) resolveCWTarget(raw, accountID, region string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	norm := normalizeCWLogGroupARN(trimmed)
	if arnAcct, arnRegion, lgName, isARN := parseCWLogGroupARN(norm); isARN {
		if uid, ok := singleUID(i.cwByARN[norm]); ok {
			return uid, "arn_exact", true
		}
		if len(i.cwByARN[norm]) > 1 {
			return "", "", false
		}
		if lgName != "" {
			if arnAcct != "" && arnRegion != "" {
				if uid, ok := singleUID(i.cwByScopedKey[arnAcct+"|"+arnRegion+"|"+lgName]); ok {
					return uid, "log_group_name", true
				}
			}
			if uid, ok := singleUID(i.cwByName[lgName]); ok {
				return uid, "log_group_name", true
			}
		}
		return "", "", false
	}
	if accountID != "" && region != "" {
		if uid, ok := singleUID(i.cwByScopedKey[accountID+"|"+region+"|"+trimmed]); ok {
			return uid, "log_group_name", true
		}
		if len(i.cwByScopedKey[accountID+"|"+region+"|"+trimmed]) > 1 {
			return "", "", false
		}
	}
	if uid, ok := singleUID(i.cwByName[trimmed]); ok {
		return uid, "log_group_name", true
	}
	return "", "", false
}

func (i *unifiedLogIndex) resolveAnyDestination(raw, accountID, region string) (string, string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", false
	}
	if _, _, _, isS3ARN := splitS3ARN(trimmed); isS3ARN || strings.HasPrefix(trimmed, "s3://") {
		uid, mode, ok := i.resolveS3Target(trimmed)
		if !ok {
			return "", "", "", false
		}
		return uid, "aws_s3_bucket", mode, true
	}
	if _, _, _, isCWARN := parseCWLogGroupARN(normalizeCWLogGroupARN(trimmed)); isCWARN || strings.HasPrefix(trimmed, "/") {
		uid, mode, ok := i.resolveCWTarget(trimmed, accountID, region)
		if !ok {
			return "", "", "", false
		}
		return uid, "aws_cloudwatch_logs_log_group", mode, true
	}
	if uid, mode, ok := i.resolveCWTarget(trimmed, accountID, region); ok {
		return uid, "aws_cloudwatch_logs_log_group", mode, true
	}
	if uid, mode, ok := i.resolveS3Target(trimmed); ok {
		return uid, "aws_s3_bucket", mode, true
	}
	return "", "", "", false
}

func (i *unifiedLogIndex) resolveVPC(accountID, region, vpcID string) (string, bool) {
	vpcID = strings.TrimSpace(vpcID)
	if vpcID == "" {
		return "", false
	}
	if accountID != "" && region != "" {
		if uid, ok := singleUID(i.vpcByKey[accountID+"|"+region+"|"+vpcID]); ok {
			return uid, true
		}
	}
	return singleUID(i.vpcByID[vpcID])
}

func (i *unifiedLogIndex) resolveCloudflareLogpushUID(job cloudflarev1.LogpushJob) string {
	if uid, ok := i.cfByJobKey[job.AccountID+"|"+job.JobID]; ok {
		return uid
	}
	if uid, ok := i.cfByJobKey[job.JobID]; ok {
		return uid
	}
	return cloudjoin.CloudResourceUID(job.AccountID, "global", factschema.FactKindCloudflareLogpushJob, job.JobID)
}
