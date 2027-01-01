// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import "strings"

type terraformIAMSSMConfigRead struct {
	ServiceName string
	Resource    string
	Actions     []string
}

func terraformIAMSSMConfigReadsFromParsed(parsedFileData map[string]any) []terraformIAMSSMConfigRead {
	var reads []terraformIAMSSMConfigRead
	for _, row := range payloadAnyMapSlice(parsedFileData["terraform_iam_ssm_config_reads"]) {
		serviceName := strings.TrimSpace(firstNonEmptyString(stringValue(row["service_name"]), stringValue(row["name"])))
		resource := strings.TrimSpace(stringValue(row["resource"]))
		if idx := strings.Index(resource, "/configd/"); idx >= 0 {
			resource = resource[idx:]
		} else if idx := strings.Index(resource, "/api/"); idx >= 0 {
			resource = resource[idx:]
		}
		if serviceName == "" || resource == "" {
			continue
		}
		reads = append(reads, terraformIAMSSMConfigRead{
			ServiceName: serviceName,
			Resource:    resource,
			Actions:     payloadAnyStringSlice(row["actions"]),
		})
	}
	return reads
}

func isTerraformIAMConfigReadCandidate(candidate string, reads []terraformIAMSSMConfigRead) bool {
	candidate = strings.ToLower(strings.TrimSpace(candidate))
	if candidate == "" {
		return false
	}
	for _, read := range reads {
		if candidate == strings.ToLower(strings.TrimSpace(read.ServiceName)) {
			return true
		}
	}
	return false
}

func discoverTerraformIAMSSMConfigReadEvidence(
	sourceRepoID, filePath string,
	reads []terraformIAMSSMConfigRead,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	if len(reads) == 0 {
		return nil
	}
	var evidence []EvidenceFact
	for _, read := range reads {
		evidence = append(evidence, matchCatalog(
			sourceRepoID,
			read.Resource,
			filePath,
			EvidenceKindTerraformIAMPermission,
			RelReadsConfigFrom,
			DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindTerraformIAMPermission),
			"Terraform IAM policy grants SSM read access to the target repository config path",
			"terraform-iam-permission",
			matcher,
			seen,
			map[string]any{
				"permission_family": "ssm_config_read",
				"iam_actions":       append([]string(nil), read.Actions...),
				"matched_resource":  read.Resource,
			},
		)...)
	}
	return evidence
}
