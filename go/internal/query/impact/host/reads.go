// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type hostCandidate struct {
	Identity                HostIdentity
	Labels                  []string
	ScopeID                 string
	IndirectExposureScopeID string
	RepoID                  string
	OwningRepoID            string
	PublicIPAssociated      bool
	IndirectlyExposed       bool
	IndirectExposureState   string
	IndirectWAFPosture      string
	IndirectOriginBypass    bool
	IndirectEntryPointUID   string
	IMDSv2Required          *bool
	IMDSHTTPEndpoint        string
	IMDSPutHopLimit         *int
	InstanceProfileARN      string
}

const hostCandidateProjection = `
RETURN h.uid AS uid,
       coalesce(h.arn, '') AS arn,
       coalesce(h.resource_id, '') AS resource_id,
       coalesce(h.name, '') AS name,
       coalesce(h.resource_type, '') AS resource_type,
       coalesce(h.state, '') AS state,
       coalesce(h.account_id, '') AS account_id,
       coalesce(h.region, '') AS region,
       coalesce(h.environment, '') AS environment,
       coalesce(h.instance_profile_arn, '') AS instance_profile_arn,
       coalesce(h.scope_id, '') AS scope_id,
       coalesce(h.indirect_exposure_scope_id, '') AS indirect_exposure_scope_id,
       coalesce(h.repo_id, '') AS repo_id,
       coalesce(h.owning_repo_id, '') AS owning_repo_id,
       coalesce(h.public_ip_associated, false) AS public_ip_associated,
       coalesce(h.indirectly_exposed, false) AS indirectly_exposed,
       coalesce(h.indirect_exposure_state, '') AS indirect_exposure_state,
       coalesce(h.indirect_exposure_waf_posture, '') AS indirect_exposure_waf_posture,
       coalesce(h.indirect_exposure_origin_bypass_risk, false) AS indirect_exposure_origin_bypass_risk,
       coalesce(h.indirect_exposure_entry_point_uid, '') AS indirect_exposure_entry_point_uid,
       h.imds_v2_required AS imds_v2_required,
       coalesce(h.imds_http_endpoint, '') AS imds_http_endpoint,
       h.imds_http_put_hop_limit AS imds_http_put_hop_limit,
       labels(h) AS labels
ORDER BY CASE WHEN h.resource_type = 'aws_ec2_instance' THEN 0 ELSE 1 END, uid ASC
LIMIT $candidate_limit`

const hostToxicScopeProbeCypher = `MATCH (f:ToxicCombinationFinding)
WHERE f.host_uid = $uid AND f.scope_id IN $granted_scope_ids
RETURN f.uid AS uid
LIMIT 1`

func buildHostResolutionQuery(req Request, limit int) (string, map[string]any) {
	params := map[string]any{"candidate_limit": limit}
	switch {
	case req.UID != "":
		params["uid"] = req.UID
		return "MATCH (h:CloudResource {uid: $uid})" + hostCandidateProjection, params
	case req.ARN != "":
		params["arn"] = req.ARN
		return "MATCH (h:CloudResource {arn: $arn})" + hostCandidateProjection, params
	case req.InstanceID != "":
		params["instance_id"] = req.InstanceID
		return "MATCH (h:CloudResource {resource_id: $instance_id})" + hostCandidateProjection, params
	default:
		params["hostname"] = req.Hostname
		return "MATCH (h:CloudResource {name: $hostname})" + hostCandidateProjection, params
	}
}

func resolveHostCandidate(
	ctx context.Context,
	deps Dependencies,
	req Request,
	access querycontract.RepositoryAccessFilter,
	checker ownership.Checker,
	grantIDs []string,
) (*hostCandidate, bool, error) {
	fetchLimit := candidateLimit
	if access.Scoped() {
		fetchLimit = scopedCandidateLimit
	}
	cypher, params := buildHostResolutionQuery(req, fetchLimit)
	rows, err := deps.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, nil
	}

	candidates := make([]hostCandidate, 0, len(rows))
	for _, row := range rows {
		candidates = append(candidates, decodeHostCandidate(row))
	}
	if !access.Scoped() {
		return &candidates[0], false, nil
	}

	rawCapped := len(rows) >= fetchLimit
	nodeForIdx := make(map[int]ownership.Node, len(candidates))
	var toCheck []ownership.Node
	for i, c := range candidates {
		if admittedDirectly(c.ScopeID, c.RepoID, c.OwningRepoID, access, grantIDs) {
			continue
		}
		labels := c.Labels
		if len(labels) == 0 {
			labels = []string{"CloudResource"}
		}
		node := ownership.Node{
			ID:     c.Identity.UID,
			UID:    c.Identity.UID,
			Name:   c.Identity.Name,
			RepoID: c.RepoID,
			Labels: labels,
		}
		nodeForIdx[i] = node
		toCheck = append(toCheck, node)
	}
	verdict := ownership.AllowAll()
	if len(toCheck) > 0 {
		verdict, err = checker.Check(ctx, access, toCheck)
		if err != nil {
			return nil, false, err
		}
	}
	grantedScopeIDs := access.GrantedScopeIDs()
	for i := range candidates {
		c := candidates[i]
		if admittedDirectly(c.ScopeID, c.RepoID, c.OwningRepoID, access, grantIDs) {
			return &candidates[i], verdict.Capped(), nil
		}
		if node, ok := nodeForIdx[i]; ok && verdict.Admits(node) {
			return &candidates[i], verdict.Capped(), nil
		}
		if len(grantedScopeIDs) > 0 {
			if c.IndirectExposureScopeID != "" && slices.Contains(grantedScopeIDs, c.IndirectExposureScopeID) {
				return &candidates[i], verdict.Capped(), nil
			}
			probeRows, probeErr := deps.Neo4j.Run(ctx, hostToxicScopeProbeCypher, map[string]any{
				"uid":               c.Identity.UID,
				"granted_scope_ids": grantedScopeIDs,
			})
			if probeErr != nil {
				return nil, false, probeErr
			}
			if len(probeRows) > 0 {
				return &candidates[i], verdict.Capped(), nil
			}
		}
	}
	return nil, rawCapped || verdict.Capped(), nil
}

func decodeHostCandidate(row map[string]any) hostCandidate {
	return hostCandidate{
		Identity: HostIdentity{
			UID:                strVal(row["uid"]),
			ARN:                strVal(row["arn"]),
			ResourceID:         strVal(row["resource_id"]),
			Name:               strVal(row["name"]),
			ResourceType:       strVal(row["resource_type"]),
			State:              strVal(row["state"]),
			AccountID:          strVal(row["account_id"]),
			Region:             strVal(row["region"]),
			Environment:        strVal(row["environment"]),
			InstanceProfileARN: strVal(row["instance_profile_arn"]),
		},
		Labels:                  strSliceVal(row["labels"]),
		ScopeID:                 strVal(row["scope_id"]),
		IndirectExposureScopeID: strVal(row["indirect_exposure_scope_id"]),
		RepoID:                  strVal(row["repo_id"]),
		OwningRepoID:            strVal(row["owning_repo_id"]),
		PublicIPAssociated:      boolVal(row["public_ip_associated"]),
		IndirectlyExposed:       boolVal(row["indirectly_exposed"]),
		IndirectExposureState:   strVal(row["indirect_exposure_state"]),
		IndirectWAFPosture:      strVal(row["indirect_exposure_waf_posture"]),
		IndirectOriginBypass:    boolVal(row["indirect_exposure_origin_bypass_risk"]),
		IndirectEntryPointUID:   strVal(row["indirect_exposure_entry_point_uid"]),
		IMDSv2Required:          optBoolVal(row["imds_v2_required"]),
		IMDSHTTPEndpoint:        strVal(row["imds_http_endpoint"]),
		IMDSPutHopLimit:         optIntVal(row["imds_http_put_hop_limit"]),
		InstanceProfileARN:      strVal(row["instance_profile_arn"]),
	}
}

func admittedDirectly(scopeID, repoID, owningRepoID string, access querycontract.RepositoryAccessFilter, grantIDs []string) bool {
	if scopeID != "" && slices.Contains(grantIDs, scopeID) {
		return true
	}
	if repoID != "" && access.AllowsRepositoryID(repoID) {
		return true
	}
	if owningRepoID != "" && access.AllowsRepositoryID(owningRepoID) {
		return true
	}
	return false
}

const exposedViaCypher = `MATCH (h:CloudResource {uid: $uid})-[e:EXPOSED_VIA]->(ep:CloudResource)
RETURN ep.uid AS uid,
       coalesce(ep.arn, '') AS arn,
       coalesce(ep.resource_id, '') AS resource_id,
       coalesce(ep.name, '') AS name,
       coalesce(ep.resource_type, '') AS resource_type,
       coalesce(e.exposure_mode, '') AS exposure_mode,
       coalesce(e.waf_posture, '') AS waf_posture,
       coalesce(e.origin_bypass_risk, false) AS origin_bypass_risk,
       coalesce(e.via_uids, []) AS via_uids,
       coalesce(e.hop_count, 0) AS hop_count,
       e.port AS port,
       coalesce(e.protocol, '') AS protocol,
       coalesce(e.resolution_mode, '') AS resolution_mode,
       coalesce(e.source_fact_ids, []) AS source_fact_ids
ORDER BY hop_count ASC, uid ASC
LIMIT $limit`

func readIngressEdgeSection(ctx context.Context, deps Dependencies, cand *hostCandidate, limit int) (IngressEdgeSection, []string, bool, error) {
	sec := IngressEdgeSection{
		Status:                statusNotObserved,
		PublicIPAssociated:    cand.PublicIPAssociated,
		IndirectlyExposed:     cand.IndirectlyExposed,
		IndirectExposureState: cand.IndirectExposureState,
		WAFPosture:            cand.IndirectWAFPosture,
		OriginBypassRisk:      cand.IndirectOriginBypass,
		EntryPoints:           []EntryPoint{},
	}

	rows, err := deps.Neo4j.Run(ctx, exposedViaCypher, map[string]any{"uid": cand.Identity.UID, "limit": limit + 1})
	if err != nil {
		return sec, nil, false, err
	}
	epUIDs := make([]string, 0, len(rows)+1)
	if cand.IndirectEntryPointUID != "" {
		epUIDs = append(epUIDs, cand.IndirectEntryPointUID)
	}
	rows, truncated := trimToLimit(rows, limit)
	for _, row := range rows {
		ep := EntryPoint{
			UID:              strVal(row["uid"]),
			ARN:              strVal(row["arn"]),
			ResourceID:       strVal(row["resource_id"]),
			Name:             strVal(row["name"]),
			ResourceType:     strVal(row["resource_type"]),
			ExposureMode:     strVal(row["exposure_mode"]),
			WAFPosture:       strVal(row["waf_posture"]),
			OriginBypassRisk: boolVal(row["origin_bypass_risk"]),
			ViaUIDs:          strSliceVal(row["via_uids"]),
			HopCount:         intVal(row["hop_count"]),
			Port:             optIntVal(row["port"]),
			Protocol:         strVal(row["protocol"]),
			ResolutionMode:   strVal(row["resolution_mode"]),
			SourceFactIDs:    strSliceVal(row["source_fact_ids"]),
		}
		sec.EntryPoints = append(sec.EntryPoints, ep)
		if ep.UID != "" {
			epUIDs = append(epUIDs, ep.UID)
		}
		if sec.WAFPosture == "" && ep.WAFPosture != "" {
			sec.WAFPosture = ep.WAFPosture
		}
		sec.OriginBypassRisk = sec.OriginBypassRisk || ep.OriginBypassRisk
	}

	if len(sec.EntryPoints) > 0 || sec.PublicIPAssociated || sec.IndirectlyExposed || sec.IndirectExposureState != "" || sec.WAFPosture != "" || sec.OriginBypassRisk {
		sec.Status = statusObserved
	}
	return sec, dedupStrings(epUIDs), truncated, nil
}

const ssmPlatformCypher = `MATCH (p:SSMHostPlatform {instance_id: $instance_id})
RETURN coalesce(p.account_id, '') AS account_id,
       coalesce(p.region, '') AS region,
       coalesce(p.platform_type, '') AS platform_type,
       coalesce(p.platform_name, '') AS platform_name,
       coalesce(p.platform_version, '') AS platform_version,
       coalesce(p.source_fact_id, '') AS source_fact_id
LIMIT 10`

const ssmAppsCypher = `MATCH (app:SSMHostApplication {instance_id: $instance_id})
RETURN coalesce(app.account_id, '') AS account_id,
       coalesce(app.region, '') AS region,
       coalesce(app.name, '') AS name,
       coalesce(app.version, '') AS version,
       coalesce(app.release, '') AS release,
       coalesce(app.architecture, '') AS architecture,
       coalesce(app.source_fact_id, '') AS source_fact_id
ORDER BY name ASC, version ASC
LIMIT $limit`

const toxicFindingsForHostCypher = `MATCH (f:ToxicCombinationFinding)
WHERE f.host_uid = $uid
RETURN f.uid AS uid,
       coalesce(f.rule_id, '') AS rule_id,
       coalesce(f.title, '') AS title,
       coalesce(f.severity, '') AS severity,
       coalesce(f.risk_score, 0) AS risk_score,
       coalesce(f.factor_count, 0) AS factor_count,
       coalesce(f.omitted_collectors, []) AS omitted_collectors,
       coalesce(f.scope_id, '') AS scope_id
ORDER BY risk_score DESC, uid ASC
LIMIT $limit`

const iamProfileRolesCypher = `MATCH (h:CloudResource {uid: $uid})-[:USES_PROFILE]->(prof:CloudResource)
OPTIONAL MATCH (prof)-[:HAS_ROLE]->(role:CloudResource)
RETURN prof.uid AS profile_uid,
       coalesce(prof.arn, '') AS profile_arn,
       coalesce(prof.name, '') AS profile_name,
       coalesce(prof.resource_type, '') AS profile_type,
       coalesce(role.uid, '') AS role_uid,
       coalesce(role.arn, '') AS role_arn,
       coalesce(role.name, '') AS role_name,
       coalesce(role.resource_type, '') AS role_type
ORDER BY role_uid ASC
LIMIT $limit`

const iamAssumableRolesCypher = `UNWIND $role_uids AS ruid
MATCH (role:CloudResource {uid: ruid})-[:CAN_ASSUME]->(target:CloudResource)
RETURN target.uid AS uid,
       coalesce(target.arn, '') AS arn,
       coalesce(target.name, '') AS name,
       coalesce(target.resource_type, '') AS resource_type
ORDER BY uid ASC
LIMIT $limit`

const iamEscalationTargetsCypher = `UNWIND $role_uids AS ruid
MATCH (role:CloudResource {uid: ruid})-[e:CAN_ESCALATE_TO]->(target:CloudResource)
RETURN target.uid AS uid,
       coalesce(target.arn, '') AS arn,
       coalesce(target.name, '') AS name,
       coalesce(target.resource_type, '') AS resource_type,
       coalesce(e.primitives, []) AS primitives,
       coalesce(e.primitive_count, 0) AS primitive_count
ORDER BY primitive_count DESC, uid ASC
LIMIT $limit`

const iamBroadGrantsCypher = `UNWIND $role_uids AS ruid
MATCH (role:CloudResource {uid: ruid})-[b:CAN_PERFORM_BROAD]->(scope:IAMWildcardScope)
RETURN role.uid AS role_uid,
       coalesce(b.wildcard_tier, '') AS wildcard_tier,
       coalesce(scope.scope_kind, '') AS scope_kind,
       coalesce(scope.service, '') AS service,
       coalesce(b.actions, []) AS actions,
       coalesce(b.conditioned, false) AS conditioned,
       coalesce(scope.resource_pattern, '') AS resource_pattern
ORDER BY role_uid ASC, service ASC
LIMIT $limit`

const iamEffectivePermissionsCypher = `UNWIND $role_uids AS ruid
MATCH (role:CloudResource {uid: ruid})-[p:CAN_PERFORM]->(target:CloudResource)
RETURN role.uid AS role_uid,
       target.uid AS target_uid,
       coalesce(target.arn, '') AS target_arn,
       coalesce(target.name, '') AS target_name,
       coalesce(target.resource_type, '') AS target_type,
       coalesce(p.actions, []) AS actions,
       coalesce(p.action_count, 0) AS action_count,
       coalesce(p.evaluation_scope, '') AS evaluation_scope,
       coalesce(p.grant_sources, []) AS grant_sources
ORDER BY action_count DESC, target_uid ASC
LIMIT $limit`

func readIAMBlastRadiusSection(ctx context.Context, deps Dependencies, hostUID string, limit int) (IAMBlastRadiusSection, bool, error) {
	sec := IAMBlastRadiusSection{
		Status:               statusNotObserved,
		Roles:                []ResourceRef{},
		AssumableRoles:       []ResourceRef{},
		EscalationTargets:    []EscalationTarget{},
		BroadWildcardGrants:  []WildcardGrant{},
		EffectivePermissions: []EffectivePermission{},
	}

	rows, err := deps.Neo4j.Run(ctx, iamProfileRolesCypher, map[string]any{"uid": hostUID, "limit": limit + 1})
	if err != nil {
		return sec, false, err
	}
	rows, truncated := trimToLimit(rows, limit)
	var roleUIDs []string
	seenRoles := make(map[string]struct{})
	for _, row := range rows {
		if sec.InstanceProfile == nil {
			if puid := strVal(row["profile_uid"]); puid != "" {
				sec.InstanceProfile = &ResourceRef{
					UID: puid, ARN: strVal(row["profile_arn"]), Name: strVal(row["profile_name"]), ResourceType: strVal(row["profile_type"]),
				}
			}
		}
		if ruid := strVal(row["role_uid"]); ruid != "" {
			if _, dup := seenRoles[ruid]; !dup {
				seenRoles[ruid] = struct{}{}
				roleUIDs = append(roleUIDs, ruid)
				sec.Roles = append(sec.Roles, ResourceRef{
					UID: ruid, ARN: strVal(row["role_arn"]), Name: strVal(row["role_name"]), ResourceType: strVal(row["role_type"]),
				})
			}
		}
	}

	if len(roleUIDs) == 0 {
		if sec.InstanceProfile != nil {
			sec.Status = statusObserved
		}
		return sec, truncated, nil
	}
	params := map[string]any{"role_uids": roleUIDs, "limit": limit + 1}

	assumeRows, err := deps.Neo4j.Run(ctx, iamAssumableRolesCypher, params)
	if err != nil {
		return sec, false, err
	}
	assumeRows, tAssume := trimToLimit(assumeRows, limit)
	truncated = truncated || tAssume
	for _, row := range assumeRows {
		sec.AssumableRoles = append(sec.AssumableRoles, ResourceRef{
			UID: strVal(row["uid"]), ARN: strVal(row["arn"]), Name: strVal(row["name"]), ResourceType: strVal(row["resource_type"]),
		})
	}

	escRows, err := deps.Neo4j.Run(ctx, iamEscalationTargetsCypher, params)
	if err != nil {
		return sec, false, err
	}
	escRows, tEsc := trimToLimit(escRows, limit)
	truncated = truncated || tEsc
	for _, row := range escRows {
		prims := strSliceVal(row["primitives"])
		cnt := intVal(row["primitive_count"])
		if cnt == 0 {
			cnt = len(prims)
		}
		sec.EscalationTargets = append(sec.EscalationTargets, EscalationTarget{
			Target:         ResourceRef{UID: strVal(row["uid"]), ARN: strVal(row["arn"]), Name: strVal(row["name"]), ResourceType: strVal(row["resource_type"])},
			Primitives:     prims,
			PrimitiveCount: cnt,
		})
	}

	broadRows, err := deps.Neo4j.Run(ctx, iamBroadGrantsCypher, params)
	if err != nil {
		return sec, false, err
	}
	broadRows, tBroad := trimToLimit(broadRows, limit)
	truncated = truncated || tBroad
	for _, row := range broadRows {
		sec.BroadWildcardGrants = append(sec.BroadWildcardGrants, WildcardGrant{
			RoleUID:         strVal(row["role_uid"]),
			WildcardTier:    strVal(row["wildcard_tier"]),
			ScopeKind:       strVal(row["scope_kind"]),
			Service:         strVal(row["service"]),
			Actions:         strSliceVal(row["actions"]),
			Conditioned:     boolVal(row["conditioned"]),
			ResourcePattern: strVal(row["resource_pattern"]),
		})
	}

	permRows, err := deps.Neo4j.Run(ctx, iamEffectivePermissionsCypher, params)
	if err != nil {
		return sec, false, err
	}
	permRows, tPerm := trimToLimit(permRows, limit)
	truncated = truncated || tPerm
	for _, row := range permRows {
		acts := strSliceVal(row["actions"])
		cnt := intVal(row["action_count"])
		if cnt == 0 {
			cnt = len(acts)
		}
		sec.EffectivePermissions = append(sec.EffectivePermissions, EffectivePermission{
			RoleUID:         strVal(row["role_uid"]),
			Target:          ResourceRef{UID: strVal(row["target_uid"]), ARN: strVal(row["target_arn"]), Name: strVal(row["target_name"]), ResourceType: strVal(row["target_type"])},
			Actions:         acts,
			ActionCount:     cnt,
			EvaluationScope: strVal(row["evaluation_scope"]),
			GrantSources:    strSliceVal(row["grant_sources"]),
		})
	}

	sec.Status = statusObserved
	return sec, truncated, nil
}
