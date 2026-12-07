// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// cloudRuntimeDriftAggregateRowFromStore maps one postgres-layer aggregate row
// (tagged by fact kind) onto the query package's provider-neutral row shape,
// dispatching to the existing multi-cloud mapping or the new AWS mapping
// below according to which fact kind actually produced the row.
func cloudRuntimeDriftAggregateRowFromStore(
	row postgres.CloudRuntimeDriftAggregateFindingRow,
) MultiCloudRuntimeDriftFindingRow {
	if row.FactKind == postgres.AWSCloudRuntimeDriftFindingFactKind {
		return awsCloudRuntimeDriftRowToNeutral(row.AWS)
	}
	return multiCloudRuntimeDriftRowFromStore(row.MultiCloud)
}

// awsCloudRuntimeDriftRowToNeutral maps one AWS-specific reducer finding row
// onto the provider-neutral MultiCloudRuntimeDriftFindingRow shape so
// list_cloud_runtime_drift_findings / POST /api/v0/cloud/runtime-drift/findings
// / export_cloud_runtime_drift_packet can aggregate it alongside GCP/Azure
// findings (#5759 follow-up P1: the neutral surface advertised aws coverage
// but only ever queried the multi-cloud fact kind, which
// excludeAWSOwnedRows guarantees never carries an AWS row).
//
// Field-shape reconciliation, stated explicitly because the two fact kinds'
// payloads are NOT the same shape:
//
//   - Identity: the neutral surface never exposes a raw provider locator
//     (RawIdentity is loaded but the view drops it, same as every other
//     provider). An AWS-origin row's canonical CloudResourceUID is resolved
//     through the SAME cloudinventory.ResolveProviderIdentity keyspace every
//     other provider on this surface uses, rather than leaking the raw ARN.
//     A malformed/unresolvable ARN yields an empty CloudResourceUID -- never
//     a fabricated one -- matching ResolveProviderIdentity's own "never
//     invent canonical truth" contract.
//   - Safety verdict (#5759 follow-up P1-1, hostile-review finding): status,
//     missing evidence, and warning flags are computed by
//     awsCloudRuntimeDriftDerivedStatus (iac/management_transform.go), the
//     SAME shared derivation awsRuntimeDriftRowToIaCManagement
//     (list_aws_runtime_drift_findings) uses -- NOT a verbatim copy of
//     row.WarningFlags. A naive copy silently under-reports the safety gate:
//     warningFlagsForManagementFinding adds security_sensitive_resource for
//     an iam/kms/secretsmanager/ssm/rds/certain-ec2-subtype/
//     elasticloadbalancing/cloudfront/route53 ARN and raw_tags_provenance_only
//     when tag evidence is present, and neither flag is ever written by the
//     reducer -- both are read-time-only classifications. Reusing the SAME
//     function (not a reimplementation) means the identical row always
//     produces the identical safety verdict on both surfaces; see
//     TestAWSCloudRuntimeDriftRowToNeutralSafetyGateMatchesAWSSurface.
//   - The six AWS-only IaC-source enrichment fields
//     (MatchedTerraformConfigFile/ModulePath, MatchedOtherIaCSource,
//     ServiceCandidates, EnvironmentCandidates, DependencyPaths) that
//     IaCManagementFindingRow also carries are DELIBERATELY NOT projected
//     here (#5759 follow-up P1-2, hostile-review finding): traced write to
//     read, reducerderivedv1.AWSCloudRuntimeDriftFinding has no fields for
//     them, awsCloudRuntimeDriftTypedPayload never sets them, and the evidence-atom
//     types iacManagementEvidenceEnrichment.recordEvidence matches
//     (service_candidate, environment_candidate, dependency_path,
//     terraform_config_resource with key file_path/relative_path/module_path,
//     any cloudformation/cdk/pulumi/crossplane/serverless/other_iac_resource
//     evidence type) are never emitted by cloudruntime.buildOneCandidate --
//     confirmed by exhaustive repo search, zero producers anywhere. They are
//     structurally unreachable on ANY real fact, on EITHER surface, not just
//     this one; a hand-built test fixture that sets them proves nothing about
//     production behavior. Projecting them here (even mirroring
//     IaCManagementFindingRow's own dead fields) would document a capability
//     that cannot fire, which is exactly the defect this fix removes rather
//     than relocates. The pre-existing dead fields on IaCManagementFindingRow/
//     list_aws_runtime_drift_findings are out of this issue's scope and are
//     flagged separately.
//   - Everything else (FindingKind, Confidence, MatchedTerraformStateAddress,
//     RecommendedAction, and the DriftedAttributes evidence projection) uses
//     the SAME field names and vocabulary in both payloads, so this mapping
//     copies them directly.
func awsCloudRuntimeDriftRowToNeutral(row postgres.AWSCloudRuntimeDriftFindingRow) MultiCloudRuntimeDriftFindingRow {
	resolution := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, row.ARN)
	status, missingEvidence, warningFlags := awsCloudRuntimeDriftDerivedStatus(row)
	return MultiCloudRuntimeDriftFindingRow{
		FactID:                       row.FactID,
		ScopeID:                      row.ScopeID,
		GenerationID:                 row.GenerationID,
		SourceSystem:                 row.SourceSystem,
		Provider:                     cloudinventory.ProviderAWS,
		CloudResourceUID:             resolution.CloudResourceUID,
		RawIdentity:                  row.ARN,
		FindingKind:                  row.FindingKind,
		ManagementStatus:             status,
		Confidence:                   row.Confidence,
		MatchedTerraformStateAddress: row.MatchedTerraformStateAddress,
		MissingEvidence:              missingEvidence,
		WarningFlags:                 warningFlags,
		RecommendedAction:            row.RecommendedAction,
		DriftedAttributes:            driftedAttributesFromAWSEvidence(row.Evidence),
	}
}

// cloudRuntimeDriftAggregateFilterToStore converts the query package's filter
// into the postgres aggregate filter shape. Split out so
// cloud_runtime_drift_store.go stays a thin adapter.
func cloudRuntimeDriftAggregateFilterToStore(
	filter MultiCloudRuntimeDriftFilter,
) postgres.CloudRuntimeDriftAggregateFilter {
	return postgres.CloudRuntimeDriftAggregateFilter{
		ScopeID:          filter.ScopeID,
		Provider:         strings.ToLower(strings.TrimSpace(filter.Provider)),
		CloudResourceUID: filter.CloudResourceUID,
		FindingKinds:     filter.FindingKinds,
		Limit:            filter.Limit,
		Offset:           filter.Offset,
	}
}

func hydrateCloudResourceGraphOwnership(
	ctx context.Context,
	graph GraphQuery,
	results []CloudResourceRow,
	access querycontract.RepositoryAccessFilter,
) error {
	if graph == nil || len(results) == 0 {
		return nil
	}
	var missingUIDs, stateAddresses []string
	seenUID, seenAddr := map[string]struct{}{}, map[string]struct{}{}
	for _, r := range results {
		if r.OwningRepoID != "" {
			continue
		}
		if r.ID != "" {
			if _, ok := seenUID[r.ID]; !ok {
				seenUID[r.ID] = struct{}{}
				missingUIDs = append(missingUIDs, r.ID)
			}
		}
		if r.TerraformStateAddress != "" {
			if _, ok := seenAddr[r.TerraformStateAddress]; !ok {
				seenAddr[r.TerraformStateAddress] = struct{}{}
				stateAddresses = append(stateAddresses, r.TerraformStateAddress)
			}
		}
	}
	if len(missingUIDs) == 0 {
		return nil
	}
	if access.Scoped() && len(access.GrantedRepositoryIDs()) == 0 {
		return nil
	}

	repoByUID, err := queryWorkloadInstanceCloudResourceRepos(ctx, graph, missingUIDs, access)
	if err != nil {
		return err
	}
	applyAuthorizedRepo := func(repo string) string {
		trimmed := strings.TrimSpace(repo)
		if !allowsOwningRepoID(!access.Scoped(), access.GrantedRepositoryIDs(), trimmed) {
			return ""
		}
		return trimmed
	}
	for i := range results {
		if results[i].OwningRepoID == "" {
			if repo := applyAuthorizedRepo(repoByUID[results[i].ID]); repo != "" {
				results[i].OwningRepoID = repo
			}
		}
	}

	var remainingAddrs []string
	for _, addr := range stateAddresses {
		for _, r := range results {
			if r.OwningRepoID == "" && r.TerraformStateAddress == addr {
				remainingAddrs = append(remainingAddrs, addr)
				break
			}
		}
	}
	if len(remainingAddrs) == 0 {
		return nil
	}

	repoByAddr, err := queryStateResourceConfigRepos(ctx, graph, remainingAddrs, access)
	if err != nil {
		return err
	}
	var matchAddrs []string
	for _, addr := range remainingAddrs {
		if strings.TrimSpace(repoByAddr[addr]) == "" {
			matchAddrs = append(matchAddrs, addr)
		}
	}
	if len(matchAddrs) > 0 {
		matchedRepos, err := queryStateMatchCloudResourceRepos(ctx, graph, matchAddrs, access)
		if err != nil {
			return err
		}
		for addr, repo := range matchedRepos {
			if repoByAddr[addr] == "" {
				repoByAddr[addr] = repo
			}
		}
	}
	for i := range results {
		if results[i].OwningRepoID == "" && results[i].TerraformStateAddress != "" {
			if repo := applyAuthorizedRepo(repoByAddr[results[i].TerraformStateAddress]); repo != "" {
				results[i].OwningRepoID = repo
			}
		}
	}
	return nil
}

func queryWorkloadInstanceCloudResourceRepos(
	ctx context.Context,
	graph GraphQuery,
	uids []string,
	access querycontract.RepositoryAccessFilter,
) (map[string]string, error) {
	params := map[string]any{"uids": uids, "limit": len(uids)}
	scopedPredicate := ""
	if access.Scoped() {
		allowedRepoIDs := access.GrantedRepositoryIDs()
		if len(allowedRepoIDs) == 0 {
			return nil, nil
		}
		scopedPredicate = " AND wi.repo_id IN $allowed_repo_ids"
		params["allowed_repo_ids"] = allowedRepoIDs
	}
	cypher := "MATCH (wi:WorkloadInstance)-[:USES]->(n:CloudResource)" +
		" WHERE n.uid IN $uids AND wi.repo_id IS NOT NULL AND wi.repo_id <> ''" +
		scopedPredicate +
		" WITH n.uid AS uid, min(wi.repo_id) AS repo_id" +
		" WHERE repo_id IS NOT NULL AND repo_id <> ''" +
		" RETURN uid, repo_id" +
		" ORDER BY uid" +
		" LIMIT $limit"
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		uid := strings.TrimSpace(StringVal(row, "uid"))
		repo := strings.TrimSpace(StringVal(row, "repo_id"))
		if uid == "" || repo == "" || !allowsOwningRepoID(!access.Scoped(), access.GrantedRepositoryIDs(), repo) {
			continue
		}
		if existing, exists := out[uid]; !exists || repo < existing {
			out[uid] = repo
		}
	}
	return out, nil
}

func queryStateResourceConfigRepos(
	ctx context.Context,
	graph GraphQuery,
	addresses []string,
	access querycontract.RepositoryAccessFilter,
) (map[string]string, error) {
	params := map[string]any{"addresses": addresses, "limit": len(addresses)}
	scopedPredicate := ""
	if access.Scoped() {
		allowedRepoIDs := access.GrantedRepositoryIDs()
		if len(allowedRepoIDs) == 0 {
			return nil, nil
		}
		scopedPredicate = " AND s.config_repo_id IN $allowed_repo_ids"
		params["allowed_repo_ids"] = allowedRepoIDs
	}
	cypher := "MATCH (s:TerraformStateResource)" +
		" WHERE s.address IN $addresses AND s.config_repo_id IS NOT NULL AND s.config_repo_id <> ''" +
		scopedPredicate +
		" WITH s.address AS address, min(s.config_repo_id) AS repo_id" +
		" WHERE repo_id IS NOT NULL AND repo_id <> ''" +
		" RETURN address, repo_id" +
		" ORDER BY address" +
		" LIMIT $limit"
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		addr := strings.TrimSpace(StringVal(row, "address"))
		repo := strings.TrimSpace(StringVal(row, "repo_id"))
		if addr == "" || repo == "" || !allowsOwningRepoID(!access.Scoped(), access.GrantedRepositoryIDs(), repo) {
			continue
		}
		if existing, exists := out[addr]; !exists || repo < existing {
			out[addr] = repo
		}
	}
	return out, nil
}

func queryStateMatchCloudResourceRepos(
	ctx context.Context,
	graph GraphQuery,
	addresses []string,
	access querycontract.RepositoryAccessFilter,
) (map[string]string, error) {
	params := map[string]any{"addresses": addresses, "limit": len(addresses)}
	scopedPredicate := ""
	if access.Scoped() {
		allowedRepoIDs := access.GrantedRepositoryIDs()
		if len(allowedRepoIDs) == 0 {
			return nil, nil
		}
		scopedPredicate = " AND c.repo_id IN $allowed_repo_ids"
		params["allowed_repo_ids"] = allowedRepoIDs
	}
	cypher := "MATCH (c:TerraformResource)-[:MATCHES_STATE]->(s:TerraformStateResource)" +
		" WHERE s.address IN $addresses AND c.repo_id IS NOT NULL AND c.repo_id <> ''" +
		scopedPredicate +
		" WITH s.address AS address, min(c.repo_id) AS repo_id" +
		" WHERE repo_id IS NOT NULL AND repo_id <> ''" +
		" RETURN address, repo_id" +
		" ORDER BY address" +
		" LIMIT $limit"
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		addr := strings.TrimSpace(StringVal(row, "address"))
		repo := strings.TrimSpace(StringVal(row, "repo_id"))
		if addr == "" || repo == "" || !allowsOwningRepoID(!access.Scoped(), access.GrantedRepositoryIDs(), repo) {
			continue
		}
		if existing, exists := out[addr]; !exists || repo < existing {
			out[addr] = repo
		}
	}
	return out, nil
}

func hydrateCloudResourcePageWithAccess(
	identities []CloudResourceListIdentity,
	rows []map[string]any,
	enrichment map[string]CloudResourceEnrichment,
	access querycontract.RepositoryAccessFilter,
) ([]CloudResourceRow, error) {
	want := make(map[string]CloudResourceListIdentity, len(identities))
	for _, identity := range identities {
		if identity.UID == "" || identity.ResourceType == "" {
			return nil, fmt.Errorf("invalid owner-ledger identity")
		}
		if _, duplicate := want[identity.UID]; duplicate {
			return nil, fmt.Errorf("duplicate owner-ledger identity")
		}
		want[identity.UID] = identity
	}
	byUID := make(map[string]CloudResourceRow, len(rows))
	for _, graphRow := range rows {
		uid := StringVal(graphRow, "uid")
		identity, expected := want[uid]
		if !expected {
			return nil, fmt.Errorf("unexpected graph identity")
		}
		if _, duplicate := byUID[uid]; duplicate {
			return nil, fmt.Errorf("duplicate graph identity")
		}
		row := cloudResourceRowFromGraphWithAccess(graphRow, enrichment[uid], access)
		if row.ID != uid || row.ResourceType != identity.ResourceType {
			return nil, fmt.Errorf("graph identity differs from owner ledger")
		}
		byUID[uid] = row
	}
	results := make([]CloudResourceRow, 0, len(identities))
	for _, identity := range identities {
		row, ok := byUID[identity.UID]
		if !ok {
			return nil, fmt.Errorf("graph identity is missing")
		}
		results = append(results, row)
	}
	return results, nil
}

func cloudResourceRowFromGraphWithAccess(
	row map[string]any,
	enrichment CloudResourceEnrichment,
	access querycontract.RepositoryAccessFilter,
) CloudResourceRow {
	serviceName := StringVal(row, "service_name")
	if serviceName == "row.service_name" {
		serviceName = ""
	}
	resourceType := StringVal(row, "resource_type")
	managementOrigin := enrichment.ManagementOrigin
	if managementOrigin == "" {
		managementOrigin = StringVal(row, "management_origin")
	}
	owningRepoID := enrichment.OwningRepoID
	if owningRepoID == "" {
		owningRepoID = StringVal(row, "owning_repo_id")
	}
	if !allowsOwningRepoID(!access.Scoped(), access.GrantedRepositoryIDs(), owningRepoID) {
		owningRepoID = ""
	}
	stateAddress := enrichment.TerraformStateAddress
	if stateAddress == "" {
		stateAddress = StringVal(row, "terraform_state_address")
	}
	return CloudResourceRow{
		ID:                    StringVal(row, "id"),
		ResourceType:          resourceType,
		Name:                  StringVal(row, "name"),
		Provider:              StringVal(row, "provider"),
		Region:                StringVal(row, "region"),
		AccountID:             StringVal(row, "account_id"),
		ARN:                   StringVal(row, "arn"),
		ServiceName:           serviceName,
		ServiceKind:           StringVal(row, "service_kind"),
		State:                 StringVal(row, "state"),
		ManagementOrigin:      managementOrigin,
		OwningRepoID:          owningRepoID,
		TerraformStateAddress: stateAddress,
		Attributes:            mergeGraphCloudResourceAttributes(resourceType, row, enrichment.Attributes),
	}
}
