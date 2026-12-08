// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toxic

import (
	"context"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const toxicReadSSMAppCypher = `UNWIND $instance_ids AS requested_instance_id
MATCH (app:SSMHostApplication {instance_id: requested_instance_id})
RETURN app.instance_id AS instance_id,
       coalesce(app.account_id, '') AS account_id,
       coalesce(app.region, '') AS region,
       coalesce(app.name, '') AS name,
       coalesce(app.version, '') AS version,
       coalesce(app.release, '') AS release,
       coalesce(app.architecture, '') AS architecture,
       coalesce(app.source_fact_id, '') AS source_fact_id
ORDER BY instance_id ASC, name ASC, version ASC
LIMIT $row_limit`

const toxicReadSSMPlatformCypher = `UNWIND $instance_ids AS requested_instance_id
MATCH (plat:SSMHostPlatform {instance_id: requested_instance_id})
RETURN plat.instance_id AS instance_id,
       coalesce(plat.account_id, '') AS account_id,
       coalesce(plat.region, '') AS region,
       coalesce(plat.platform_type, '') AS platform_type,
       coalesce(plat.platform_name, '') AS platform_name,
       coalesce(plat.platform_version, '') AS platform_version,
       coalesce(plat.source_fact_id, '') AS source_fact_id
ORDER BY instance_id ASC, platform_name ASC, platform_version ASC
LIMIT $row_limit`

const toxicReadWorkloadReposCypher = `UNWIND $host_uids AS requested_host_uid
MATCH (wi:WorkloadInstance)-[:USES]->(host:CloudResource {uid: requested_host_uid})
MATCH (wi)-[:INSTANCE_OF]->(w:Workload)
MATCH (repo:Repository)-[:DEFINES]->(w)
RETURN host.uid AS host_uid,
       coalesce(repo.id, '') AS repo_id,
       coalesce(repo.name, '') AS repo_name,
       coalesce(wi.environment, '') AS environment,
       'workload_uses' AS link_source
ORDER BY host_uid ASC, repo_id ASC
LIMIT $row_limit`

const toxicReadTerraformReposCypher = `UNWIND $host_uids AS requested_host_uid
MATCH (tsr:TerraformStateResource)-[:APPLIED_AS]->(host:CloudResource {uid: requested_host_uid})
MATCH (tr:TerraformResource)-[:MATCHES_STATE]->(tsr)
MATCH (repo:Repository {id: tr.repo_id})
RETURN host.uid AS host_uid,
       coalesce(repo.id, '') AS repo_id,
       coalesce(repo.name, '') AS repo_name,
       '' AS environment,
       'terraform_state' AS link_source
ORDER BY host_uid ASC, repo_id ASC
LIMIT $row_limit`

const toxicReadRepoAdvisoryGroupsCypher = `UNWIND $repo_ids AS requested_repo_id
MATCH (repo:Repository {id: requested_repo_id})-[aff:AFFECTED_BY]->(ag:AdvisoryGroup)
RETURN repo.id AS repo_id,
       coalesce(ag.id, '') AS advisory_group_id,
       coalesce(ag.cve_ids, []) AS cve_ids,
       coalesce(ag.advisory_ids, []) AS advisory_ids,
       coalesce(aff.ecosystem, '') AS ecosystem,
       coalesce(aff.purl, '') AS purl
ORDER BY repo_id ASC, advisory_group_id ASC
LIMIT $row_limit`

const toxicReadRepoRuntimesCypher = `UNWIND $repo_ids AS requested_repo_id
MATCH (repo:Repository {id: requested_repo_id})-[:DECLARES_RUNTIME]->(rd:RuntimeDeclaration)
RETURN repo.id AS repo_id,
       coalesce(rd.runtime, '') AS runtime,
       coalesce(rd.raw_spec, '') AS raw_spec,
       coalesce(rd.spec_kind, '') AS spec_kind,
       rd.version_major AS version_major,
       rd.version_minor AS version_minor,
       coalesce(rd.distribution, '') AS distribution
ORDER BY repo_id ASC, runtime ASC, raw_spec ASC
LIMIT $row_limit`

func (w *ToxicCombinationWriter) toxicReadSSMAndRepoPhase(
	ctx context.Context,
	hostUIDs []string,
	byUID map[string]*HostGraphSignals,
) error {
	hostsByInstID := make(map[string][]*HostGraphSignals)
	var instanceIDs []string
	for _, hostUID := range hostUIDs {
		sig := byUID[hostUID]
		iid := strings.TrimSpace(sig.ResourceID)
		if iid == "" {
			continue
		}
		if _, exists := hostsByInstID[iid]; !exists {
			instanceIDs = append(instanceIDs, iid)
		}
		hostsByInstID[iid] = append(hostsByInstID[iid], sig)
	}
	sort.Strings(instanceIDs)
	if len(instanceIDs) > 0 {
		if err := w.toxicReadSSMForInstances(ctx, instanceIDs, hostsByInstID); err != nil {
			return err
		}
	}
	return w.toxicReadReposAndCodeSignals(ctx, hostUIDs, byUID)
}

func (w *ToxicCombinationWriter) toxicReadSSMForInstances(
	ctx context.Context,
	instanceIDs []string,
	hostsByInstID map[string][]*HostGraphSignals,
) error {
	for _, chunk := range sourcecypher.ChunkStrings(instanceIDs, toxicReadHostBatchSize) {
		appRows, err := w.toxicRunRead(ctx, toxicReadSSMAppCypher, map[string]any{"instance_ids": chunk, "row_limit": toxicReadFanOutRowLimit}, "ssm_application")
		if err != nil {
			return err
		}
		for _, row := range appRows {
			iid := toxicStringVal(row["instance_id"])
			acct := toxicStringVal(row["account_id"])
			reg := toxicStringVal(row["region"])
			pkg := SSMPackageSignal{
				Name:         toxicStringVal(row["name"]),
				Version:      toxicStringVal(row["version"]),
				Release:      toxicStringVal(row["release"]),
				Architecture: toxicStringVal(row["architecture"]),
				SourceFactID: toxicStringVal(row["source_fact_id"]),
			}
			for _, host := range hostsByInstID[iid] {
				if toxicSSMMatchesHost(host, acct, reg) {
					host.SSMApplications = append(host.SSMApplications, pkg)
				}
			}
		}
		platRows, err := w.toxicRunRead(ctx, toxicReadSSMPlatformCypher, map[string]any{"instance_ids": chunk, "row_limit": toxicReadFanOutRowLimit}, "ssm_platform")
		if err != nil {
			return err
		}
		for _, row := range platRows {
			iid := toxicStringVal(row["instance_id"])
			acct := toxicStringVal(row["account_id"])
			reg := toxicStringVal(row["region"])
			plat := SSMPlatformSignal{
				PlatformType:    toxicStringVal(row["platform_type"]),
				PlatformName:    toxicStringVal(row["platform_name"]),
				PlatformVersion: toxicStringVal(row["platform_version"]),
				SourceFactID:    toxicStringVal(row["source_fact_id"]),
			}
			for _, host := range hostsByInstID[iid] {
				if toxicSSMMatchesHost(host, acct, reg) {
					cp := plat
					host.SSMPlatform = &cp
				}
			}
		}
	}
	return nil
}

func (w *ToxicCombinationWriter) toxicReadReposAndCodeSignals(
	ctx context.Context,
	hostUIDs []string,
	byUID map[string]*HostGraphSignals,
) error {
	hostsByRepo := make(map[string][]*HostGraphSignals)
	repoIDSet := make(map[string]struct{})
	seenHostRepo := make(map[string]struct{})

	recordRepoRows := func(rows []map[string]any) {
		for _, row := range rows {
			hostUID := toxicStringVal(row["host_uid"])
			repoID := toxicStringVal(row["repo_id"])
			sig := byUID[hostUID]
			if sig == nil || repoID == "" {
				continue
			}
			if sig.Environment == "" {
				if env := toxicStringVal(row["environment"]); env != "" {
					sig.Environment = env
				}
			}
			linkSrc := toxicStringVal(row["link_source"])
			key := hostUID + "\x00" + repoID + "\x00" + linkSrc
			if _, dup := seenHostRepo[key]; !dup {
				seenHostRepo[key] = struct{}{}
				sig.RepoLinks = append(sig.RepoLinks, RepoLinkSignal{
					RepoID:     repoID,
					RepoName:   toxicStringVal(row["repo_name"]),
					LinkSource: linkSrc,
				})
			}
			hostRepoKey := hostUID + "\x00" + repoID
			if _, ok := seenHostRepo[hostRepoKey]; !ok {
				seenHostRepo[hostRepoKey] = struct{}{}
				hostsByRepo[repoID] = append(hostsByRepo[repoID], sig)
			}
			repoIDSet[repoID] = struct{}{}
		}
	}

	for _, chunk := range sourcecypher.ChunkStrings(hostUIDs, toxicReadHostBatchSize) {
		wRows, err := w.toxicRunRead(ctx, toxicReadWorkloadReposCypher, map[string]any{"host_uids": chunk, "row_limit": toxicReadFanOutRowLimit}, "workload_repos")
		if err != nil {
			return err
		}
		recordRepoRows(wRows)

		tfRows, err := w.toxicRunRead(ctx, toxicReadTerraformReposCypher, map[string]any{"host_uids": chunk, "row_limit": toxicReadFanOutRowLimit}, "terraform_repos")
		if err != nil {
			return err
		}
		recordRepoRows(tfRows)
	}
	if len(repoIDSet) == 0 {
		return nil
	}
	repoIDs := toxicMapKeysSorted(repoIDSet)

	for _, chunk := range sourcecypher.ChunkStrings(repoIDs, toxicReadHostBatchSize) {
		agRows, err := w.toxicRunRead(ctx, toxicReadRepoAdvisoryGroupsCypher, map[string]any{"repo_ids": chunk, "row_limit": toxicReadFanOutRowLimit}, "advisory_groups")
		if err != nil {
			return err
		}
		for _, row := range agRows {
			repoID := toxicStringVal(row["repo_id"])
			ag := AdvisoryGroupSignal{
				RepoID:          repoID,
				AdvisoryGroupID: toxicStringVal(row["advisory_group_id"]),
				CVEIDs:          toxicStringSliceVal(row["cve_ids"]),
				AdvisoryIDs:     toxicStringSliceVal(row["advisory_ids"]),
				Ecosystem:       toxicStringVal(row["ecosystem"]),
				PURL:            toxicStringVal(row["purl"]),
			}
			for _, host := range hostsByRepo[repoID] {
				host.AdvisoryGroups = append(host.AdvisoryGroups, ag)
			}
		}

		rdRows, err := w.toxicRunRead(ctx, toxicReadRepoRuntimesCypher, map[string]any{"repo_ids": chunk, "row_limit": toxicReadFanOutRowLimit}, "runtime_declarations")
		if err != nil {
			return err
		}
		for _, row := range rdRows {
			repoID := toxicStringVal(row["repo_id"])
			rd := RuntimeDeclSignal{
				RepoID:       repoID,
				Runtime:      toxicStringVal(row["runtime"]),
				RawSpec:      toxicStringVal(row["raw_spec"]),
				SpecKind:     toxicStringVal(row["spec_kind"]),
				VersionMajor: toxicInt64PtrVal(row["version_major"]),
				VersionMinor: toxicInt64PtrVal(row["version_minor"]),
				Distribution: toxicStringVal(row["distribution"]),
			}
			for _, host := range hostsByRepo[repoID] {
				host.RuntimeDeclarations = append(host.RuntimeDeclarations, rd)
			}
		}
	}
	return nil
}

func toxicSSMMatchesHost(host *HostGraphSignals, acct, reg string) bool {
	if acct != "" && host.AccountID != "" && acct != host.AccountID {
		return false
	}
	if reg != "" && host.Region != "" && reg != host.Region {
		return false
	}
	return true
}

func toxicUniqueSortedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func toxicMapKeysSorted(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func toxicBoolVal(v any) bool {
	b, _ := v.(bool)
	return b
}

func toxicBoolPtrVal(v any) *bool {
	b, ok := v.(bool)
	if !ok {
		return nil
	}
	return &b
}

func toxicInt64PtrVal(v any) *int64 {
	switch n := v.(type) {
	case int64:
		return &n
	case int:
		v64 := int64(n)
		return &v64
	case float64:
		v64 := int64(n)
		return &v64
	default:
		return nil
	}
}

func toxicStringSliceVal(v any) []string {
	switch xs := v.(type) {
	case []string:
		return toxicUniqueSortedStrings(xs)
	case []any:
		raw := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok {
				raw = append(raw, s)
			}
		}
		return toxicUniqueSortedStrings(raw)
	default:
		return nil
	}
}

func toxicSortHostSignals(sig *HostGraphSignals) {
	sort.Slice(sig.ExposureEdges, func(i, j int) bool {
		return sig.ExposureEdges[i].EntryPointUID < sig.ExposureEdges[j].EntryPointUID
	})
	sort.Slice(sig.BroadIAMGrants, func(i, j int) bool {
		if sig.BroadIAMGrants[i].RoleUID != sig.BroadIAMGrants[j].RoleUID {
			return sig.BroadIAMGrants[i].RoleUID < sig.BroadIAMGrants[j].RoleUID
		}
		return sig.BroadIAMGrants[i].ScopeUID < sig.BroadIAMGrants[j].ScopeUID
	})
	sort.Slice(sig.UnrestrictedEgress, func(i, j int) bool {
		return sig.UnrestrictedEgress[i].RuleUID < sig.UnrestrictedEgress[j].RuleUID
	})
	sort.Slice(sig.SSMApplications, func(i, j int) bool {
		if sig.SSMApplications[i].Name != sig.SSMApplications[j].Name {
			return sig.SSMApplications[i].Name < sig.SSMApplications[j].Name
		}
		return sig.SSMApplications[i].Version < sig.SSMApplications[j].Version
	})
	sort.Slice(sig.RepoLinks, func(i, j int) bool {
		if sig.RepoLinks[i].RepoID != sig.RepoLinks[j].RepoID {
			return sig.RepoLinks[i].RepoID < sig.RepoLinks[j].RepoID
		}
		return sig.RepoLinks[i].LinkSource < sig.RepoLinks[j].LinkSource
	})
	sort.Slice(sig.AdvisoryGroups, func(i, j int) bool {
		return sig.AdvisoryGroups[i].AdvisoryGroupID < sig.AdvisoryGroups[j].AdvisoryGroupID
	})
	sort.Slice(sig.RuntimeDeclarations, func(i, j int) bool {
		if sig.RuntimeDeclarations[i].Runtime != sig.RuntimeDeclarations[j].Runtime {
			return sig.RuntimeDeclarations[i].Runtime < sig.RuntimeDeclarations[j].Runtime
		}
		return sig.RuntimeDeclarations[i].RawSpec < sig.RuntimeDeclarations[j].RawSpec
	})
}
