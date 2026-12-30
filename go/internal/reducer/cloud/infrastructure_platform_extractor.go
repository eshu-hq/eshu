// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"strings"

	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	platformfam "github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
)

// terraformRepoSignals aggregates Terraform signal data per repository scope.
type terraformRepoSignals struct {
	RepoID               string
	RepoName             string
	ResourceTypes        []string
	ResourceNames        []string
	ClusterResourceTypes []string
	ModuleSources        []string
	ModuleNames          []string
	DataTypes            []string
	DataNames            []string
}

// ExtractInfrastructurePlatformRows reads fact envelopes, extracts Terraform
// signal data per repository, and returns InfrastructurePlatformRow entries
// for repos where a platform descriptor can be inferred.
//
// This is the content-store-first equivalent of the Python
// materialize_infrastructure_platforms_for_repo_paths Neo4j query.
func ExtractInfrastructurePlatformRows(envelopes []facts.Envelope) []InfrastructurePlatformRow {
	if len(envelopes) == 0 {
		return nil
	}

	// Pass 1: collect repo identity per scope from repository facts.
	repoByScope := make(map[string]*terraformRepoSignals)
	repoByID := make(map[string]*terraformRepoSignals)
	for i := range envelopes {
		env := &envelopes[i]
		if env.FactKind != "repository" {
			continue
		}
		repoID := payloadcore.PayloadStr(env.Payload, "repo_id")
		if repoID == "" {
			repoID = payloadcore.PayloadStr(env.Payload, "graph_id")
		}
		repoName := payloadcore.PayloadStr(env.Payload, "repo_name")
		if repoName == "" {
			repoName = payloadcore.PayloadStr(env.Payload, "name")
		}
		if repoID == "" {
			continue
		}
		signals := &terraformRepoSignals{
			RepoID:   repoID,
			RepoName: repoName,
		}
		repoByID[repoID] = signals
		if env.ScopeID != "" {
			repoByScope[env.ScopeID] = signals
		}
	}

	// Pass 2: scan Terraform-bearing file facts for Terraform buckets.
	for i := range envelopes {
		env := &envelopes[i]
		payload, ok := terraformSignalPayload(env)
		if !ok {
			continue
		}
		signals := repoByScope[env.ScopeID]
		if signals == nil {
			signals = repoByID[payloadcore.PayloadStr(env.Payload, "repo_id")]
		}
		if signals == nil {
			continue
		}
		extractTerraformResourceSignals(payload, signals)
		extractTerraformModuleSignals(payload, signals)
		extractTerraformDataSourceSignals(payload, signals)
		extractTerraformLocalSignals(payload, signals)
	}

	// Pass 3: infer platform descriptors for repos with Terraform signals.
	var rows []InfrastructurePlatformRow
	for _, signals := range repoByScope {
		if !hasTerraformSignals(signals) {
			continue
		}
		descriptor := InferInfrastructurePlatformDescriptor(InfrastructurePlatformInput{
			DataTypes:     signals.DataTypes,
			DataNames:     signals.DataNames,
			ModuleSources: signals.ModuleSources,
			ModuleNames:   signals.ModuleNames,
			ResourceTypes: append(signals.ResourceTypes, signals.ClusterResourceTypes...),
			ResourceNames: signals.ResourceNames,
			RepoName:      signals.RepoName,
		})
		if descriptor == nil {
			continue
		}
		rows = append(rows, InfrastructurePlatformRow{
			RepoID:           signals.RepoID,
			PlatformID:       descriptor.PlatformID,
			PlatformName:     descriptor.PlatformName,
			PlatformKind:     descriptor.PlatformKind,
			PlatformProvider: descriptor.PlatformProvider,
			PlatformLocator:  descriptor.PlatformLocator,
		})
	}

	return rows
}

func extractTerraformResourceSignals(payload map[string]any, signals *terraformRepoSignals) {
	resources, ok := payload["terraform_resources"].([]any)
	if !ok {
		return
	}
	for _, item := range resources {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		rt := strings.TrimSpace(strings.ToLower(payloadcore.PayloadStr(m, "resource_type")))
		if rt != "" {
			signals.ResourceTypes = append(signals.ResourceTypes, rt)
		}
		if rn := strings.TrimSpace(payloadcore.PayloadStr(m, "resource_name")); rn != "" && isPlatformClusterResourceType(rt) {
			signals.ResourceNames = append(signals.ResourceNames, rn)
		}
	}
}

func extractTerraformModuleSignals(payload map[string]any, signals *terraformRepoSignals) {
	modules, ok := payload["terraform_modules"].([]any)
	if !ok {
		return
	}
	for _, item := range modules {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		src := strings.TrimSpace(strings.ToLower(payloadcore.PayloadStr(m, "source")))
		if src != "" {
			signals.ModuleSources = append(signals.ModuleSources, src)
		}
		if name := strings.TrimSpace(payloadcore.PayloadStr(m, "name")); name != "" && isPlatformClusterModuleSource(src) {
			signals.ModuleNames = append(signals.ModuleNames, name)
		}
		if clusterName, clusterType := runtimeServiceModuleClusterSignal(m, src); clusterName != "" && clusterType != "" {
			signals.ResourceNames = append([]string{clusterName}, signals.ResourceNames...)
			signals.ClusterResourceTypes = append(signals.ClusterResourceTypes, clusterType)
		}
	}
}

// isPlatformClusterResourceType reports whether a Terraform resource type is a
// registered platform resource, not merely a sibling service dependency.
func isPlatformClusterResourceType(resourceType string) bool {
	return platformfam.IsClusterResourceType(resourceType)
}

// isPlatformClusterModuleSource reports whether a module source is a registered
// cluster module whose name can safely label a platform.
func isPlatformClusterModuleSource(source string) bool {
	return platformfam.IsClusterModuleSource(source)
}

func extractTerraformDataSourceSignals(payload map[string]any, signals *terraformRepoSignals) {
	dataSources, ok := payload["terraform_data_sources"].([]any)
	if !ok {
		return
	}
	for _, item := range dataSources {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if dt := strings.TrimSpace(strings.ToLower(payloadcore.PayloadStr(m, "data_type"))); dt != "" {
			signals.DataTypes = append(signals.DataTypes, dt)
			if dn := strings.TrimSpace(payloadcore.PayloadStr(m, "data_name")); dn != "" && isPlatformClusterResourceType(dt) {
				signals.DataNames = append(signals.DataNames, dn)
			}
		}
	}
}

func runtimeServiceModuleClusterSignal(module map[string]any, source string) (string, string) {
	source = strings.TrimSpace(strings.ToLower(source))
	if source == "" {
		return "", ""
	}
	clusterName := terraformClusterNameReference(payloadcore.PayloadStr(module, "cluster_name"))
	if clusterName == "" {
		return "", ""
	}
	for _, family := range platformfam.RuntimeFamilies() {
		if !platformfam.MatchesServiceModuleSource(source, family.Kind) || len(family.ClusterResourceTypes) == 0 {
			continue
		}
		return clusterName, family.ClusterResourceTypes[0]
	}
	return "", ""
}

func terraformClusterNameReference(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	if value == "" || strings.Contains(value, "${") || strings.HasPrefix(value, "var.") {
		return ""
	}
	const dataPrefix = "data.aws_ecs_cluster."
	const dataSuffix = ".cluster_name"
	if strings.HasPrefix(value, dataPrefix) && strings.HasSuffix(value, dataSuffix) {
		name := strings.TrimSuffix(strings.TrimPrefix(value, dataPrefix), dataSuffix)
		return strings.TrimSpace(name)
	}
	if strings.Contains(value, ".") {
		return ""
	}
	return value
}

func extractTerraformLocalSignals(payload map[string]any, signals *terraformRepoSignals) {
	locals, ok := payload["terraform_locals"].([]any)
	if !ok {
		return
	}
	for _, item := range locals {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := strings.TrimSpace(strings.ToLower(payloadcore.PayloadStr(m, "name")))
		if !isPlatformClusterLocalName(name) {
			continue
		}
		if value := terraformLiteralString(payloadcore.PayloadStr(m, "value")); value != "" {
			signals.ResourceNames = append([]string{value}, signals.ResourceNames...)
		}
	}
}

// isPlatformClusterLocalName reports whether a Terraform local commonly carries
// the platform cluster identity rather than a service resource handle.
func isPlatformClusterLocalName(name string) bool {
	switch name {
	case "cluster", "cluster_name", "ecs_cluster", "ecs_cluster_name", "eks_cluster", "eks_cluster_name":
		return true
	default:
		return false
	}
}

func terraformLiteralString(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "${") || strings.HasPrefix(trimmed, "local.") || strings.HasPrefix(trimmed, "var.") {
		return ""
	}
	trimmed = strings.Trim(trimmed, `"`)
	trimmed = strings.Trim(trimmed, `'`)
	return strings.TrimSpace(trimmed)
}

func hasTerraformSignals(signals *terraformRepoSignals) bool {
	return len(signals.ResourceTypes) > 0 ||
		len(signals.ModuleSources) > 0 ||
		len(signals.DataTypes) > 0
}

func terraformSignalPayload(env *facts.Envelope) (map[string]any, bool) {
	switch env.FactKind {
	case "parsed_file_data":
		return env.Payload, true
	case "file":
		payload, ok := env.Payload["parsed_file_data"].(map[string]any)
		return payload, ok
	default:
		return nil, false
	}
}
