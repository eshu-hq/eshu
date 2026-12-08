// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const lateralPeersCypher = `MATCH (h:CloudResource {uid: $uid})-[r:CAN_REACH_LATERALLY]->(peer:CloudResource)
RETURN peer.uid AS peer_uid,
       coalesce(peer.arn, '') AS peer_arn,
       coalesce(peer.name, '') AS peer_name,
       coalesce(peer.resource_type, '') AS peer_type,
       coalesce(peer.scope_id, '') AS peer_scope_id,
       coalesce(peer.repo_id, '') AS peer_repo_id,
       coalesce(peer.owning_repo_id, '') AS peer_owning_repo_id,
       labels(peer) AS peer_labels,
       coalesce(r.protocols, []) AS protocols,
       coalesce(r.port_ranges, []) AS port_ranges,
       coalesce(r.reachability_scope, '') AS reachability_scope,
       coalesce(r.confidence_tier, '') AS confidence_tier,
       coalesce(r.target_auth_posture, '') AS target_auth_posture
ORDER BY peer_uid ASC
LIMIT $limit`

const unrestrictedEgressCypher = `MATCH (h:CloudResource {uid: $uid})<-[:AWS_ec2_network_interface_attached_to_resource]-(eni:CloudResource)
MATCH (eni)-[:AWS_ec2_network_interface_uses_security_group]->(sg:CloudResource)-[allow:ALLOWS_EGRESS]->(rule:SecurityGroupRule)-[:TO]->(cidr:CidrBlock)
WHERE cidr.is_internet = true
RETURN eni.uid AS eni_uid,
       sg.uid AS sg_uid,
       coalesce(sg.name, '') AS sg_name,
       rule.uid AS rule_uid,
       coalesce(rule.protocol, allow.protocol, '') AS protocol,
       rule.from_port AS from_port,
       rule.to_port AS to_port,
       coalesce(cidr.cidr, '') AS cidr
ORDER BY sg_uid ASC, rule_uid ASC
LIMIT $limit`

const attachedENIsCypher = `MATCH (h:CloudResource {uid: $uid})<-[:AWS_ec2_network_interface_attached_to_resource]-(eni:CloudResource)
RETURN eni.uid AS eni_uid
ORDER BY eni_uid ASC
LIMIT $limit`

const attachedSGAndVPCCypher = `UNWIND $eni_uids AS euid
MATCH (eni:CloudResource {uid: euid})-[:AWS_ec2_network_interface_uses_security_group|AWS_ec2_network_interface_in_vpc]->(n:CloudResource)
RETURN n.uid AS node_uid
ORDER BY node_uid ASC
LIMIT $limit`

const forensicLogsCypher = `UNWIND $source_uids AS src_uid
MATCH (src:CloudResource {uid: src_uid})-[l:LOGS_TO]->(sink:CloudResource)
RETURN src.uid AS source_uid,
       coalesce(l.log_source_type, '') AS log_source_type,
       coalesce(l.log_source_types, []) AS log_source_types,
       coalesce(l.target_service_type, '') AS target_service_type,
       sink.uid AS target_uid,
       coalesce(sink.arn, '') AS target_arn,
       coalesce(sink.name, '') AS target_name,
       coalesce(l.resolution_mode, '') AS resolution_mode
ORDER BY target_uid ASC, log_source_type ASC, source_uid ASC
LIMIT $limit`

func readVPCLateralSection(
	ctx context.Context,
	deps Dependencies,
	hostUID string,
	limit int,
	access querycontract.RepositoryAccessFilter,
	checker ownership.Checker,
	grantIDs []string,
) (VPCLateralReachabilitySection, error) {
	sec := VPCLateralReachabilitySection{
		Status:                  statusNotObserved,
		LateralPeers:            []LateralPeer{},
		UnrestrictedEgressRules: []UnrestrictedEgressRule{},
	}

	peerRows, err := deps.Neo4j.Run(ctx, lateralPeersCypher, map[string]any{"uid": hostUID, "limit": limit})
	if err != nil {
		return sec, err
	}
	peers, err := filterLateralPeers(ctx, peerRows, access, checker, grantIDs)
	if err != nil {
		return sec, err
	}
	sec.LateralPeers = peers

	egressRows, err := deps.Neo4j.Run(ctx, unrestrictedEgressCypher, map[string]any{"uid": hostUID, "limit": limit})
	if err != nil {
		return sec, err
	}
	for _, row := range egressRows {
		sec.UnrestrictedEgressRules = append(sec.UnrestrictedEgressRules, UnrestrictedEgressRule{
			ENIUID:   strVal(row["eni_uid"]),
			SGUID:    strVal(row["sg_uid"]),
			SGName:   strVal(row["sg_name"]),
			RuleUID:  strVal(row["rule_uid"]),
			Protocol: strVal(row["protocol"]),
			FromPort: optIntVal(row["from_port"]),
			ToPort:   optIntVal(row["to_port"]),
			CIDR:     strVal(row["cidr"]),
		})
	}

	if len(sec.LateralPeers) > 0 || len(sec.UnrestrictedEgressRules) > 0 {
		sec.Status = statusObserved
	}
	return sec, nil
}

func filterLateralPeers(
	ctx context.Context,
	rows []map[string]any,
	access querycontract.RepositoryAccessFilter,
	checker ownership.Checker,
	grantIDs []string,
) ([]LateralPeer, error) {
	if len(rows) == 0 {
		return []LateralPeer{}, nil
	}
	type rawPeer struct {
		peer   LateralPeer
		node   ownership.Node
		direct bool
	}
	items := make([]rawPeer, 0, len(rows))
	var needCheck []ownership.Node
	for _, row := range rows {
		uid := strVal(row["peer_uid"])
		scopeID := strVal(row["peer_scope_id"])
		repoID := strVal(row["peer_repo_id"])
		owningRepoID := strVal(row["peer_owning_repo_id"])
		labels := strSliceVal(row["peer_labels"])
		if len(labels) == 0 {
			labels = []string{"CloudResource"}
		}
		p := LateralPeer{
			Peer: ResourceRef{
				UID:          uid,
				ARN:          strVal(row["peer_arn"]),
				Name:         strVal(row["peer_name"]),
				ResourceType: strVal(row["peer_type"]),
			},
			Protocols:         strSliceVal(row["protocols"]),
			PortRanges:        strSliceVal(row["port_ranges"]),
			ReachabilityScope: strVal(row["reachability_scope"]),
			ConfidenceTier:    strVal(row["confidence_tier"]),
			TargetAuthPosture: strVal(row["target_auth_posture"]),
		}
		if !access.Scoped() {
			items = append(items, rawPeer{peer: p, direct: true})
			continue
		}
		direct := admittedDirectly(scopeID, repoID, owningRepoID, access, grantIDs)
		node := ownership.Node{ID: uid, UID: uid, Name: p.Peer.Name, RepoID: repoID, Labels: labels}
		if !direct {
			needCheck = append(needCheck, node)
		}
		items = append(items, rawPeer{peer: p, node: node, direct: direct})
	}

	verdict := ownership.AllowAll()
	if access.Scoped() && len(needCheck) > 0 {
		var err error
		verdict, err = checker.Check(ctx, access, needCheck)
		if err != nil {
			return nil, err
		}
	}

	out := make([]LateralPeer, 0, len(items))
	for _, it := range items {
		if it.direct || verdict.Admits(it.node) {
			out = append(out, it.peer)
		}
	}
	return out, nil
}

const ownershipWorkloadsCypher = `MATCH (wi:WorkloadInstance)-[:USES]->(h:CloudResource {uid: $uid})
OPTIONAL MATCH (wi)-[:INSTANCE_OF]->(w:Workload)
OPTIONAL MATCH (repo:Repository)-[:DEFINES]->(w)
RETURN coalesce(wi.id, wi.uid, '') AS instance_id,
       coalesce(wi.uid, wi.id, '') AS instance_uid,
       coalesce(wi.repo_id, '') AS repo_id,
       coalesce(wi.environment, '') AS environment,
       coalesce(wi.scope_id, '') AS wi_scope_id,
       labels(wi) AS wi_labels,
       coalesce(w.id, '') AS workload_id,
       coalesce(w.name, '') AS workload_name,
       coalesce(repo.id, '') AS def_repo_id,
       coalesce(repo.name, '') AS def_repo_name
ORDER BY instance_id ASC
LIMIT $limit`

const ownershipTFStateCypher = `MATCH (tsr:TerraformStateResource)-[:APPLIED_AS]->(h:CloudResource {uid: $uid})
OPTIONAL MATCH (tsr)-[:APPLIED_FROM_MODULE]->(tm:TerraformModule)
RETURN tsr.uid AS tsr_uid,
       coalesce(tsr.address, tsr.name, '') AS address,
       coalesce(tsr.resource_type, '') AS resource_type,
       coalesce(tsr.scope_id, '') AS tsr_scope_id,
       labels(tsr) AS tsr_labels,
       coalesce(tm.uid, '') AS module_uid,
       coalesce(tm.source, tm.name, '') AS module_source
ORDER BY tsr_uid ASC
LIMIT $limit`

const ownershipTFCodeCypher = `UNWIND $tsr_uids AS tuid
MATCH (tsr:TerraformStateResource {uid: tuid})<-[:MATCHES_STATE]-(tr:TerraformResource)
OPTIONAL MATCH (f:File)-[:CONTAINS]->(tr)
OPTIONAL MATCH (r:Repository {id: tr.repo_id})
RETURN tsr.uid AS tsr_uid,
       coalesce(tr.repo_id, '') AS repo_id,
       coalesce(r.name, '') AS repo_name,
       coalesce(f.path, f.relative_path, '') AS file_path
ORDER BY repo_id ASC, tsr_uid ASC
LIMIT $limit`

const ownershipTagCandidatesCypher = `MATCH (tsr:TerraformStateResource)-[tc:TAG_CORRELATED_WITH]->(h:CloudResource {uid: $uid})
RETURN tsr.uid AS tsr_uid,
       coalesce(tsr.address, tsr.name, '') AS address,
       coalesce(tsr.resource_type, '') AS resource_type,
       coalesce(tsr.scope_id, '') AS tsr_scope_id,
       labels(tsr) AS tsr_labels,
       coalesce(tc.provenance_tier, 'tag_candidate') AS provenance_tier,
       coalesce(tc.confidence, 0.0) AS confidence,
       coalesce(tc.matched_tag_keys, []) AS matched_tag_keys,
       coalesce(tc.normalized_tag_signature, '') AS normalized_tag_signature,
       coalesce(tc.resolution_mode, '') AS resolution_mode
ORDER BY confidence DESC, tsr_uid ASC
LIMIT $limit`

func readCodeAndIaCSection(
	ctx context.Context,
	deps Dependencies,
	hostUID string,
	limit int,
	access querycontract.RepositoryAccessFilter,
	checker ownership.Checker,
	grantIDs []string,
) (CodeAndIaCOwnershipSection, []string, error) {
	sec := newEmptyCodeAndIaCSection()

	wiRows, err := deps.Neo4j.Run(ctx, ownershipWorkloadsCypher, map[string]any{"uid": hostUID, "limit": limit})
	if err != nil {
		return sec, nil, err
	}
	tfRows, err := deps.Neo4j.Run(ctx, ownershipTFStateCypher, map[string]any{"uid": hostUID, "limit": limit})
	if err != nil {
		return sec, nil, err
	}
	tagRows, err := deps.Neo4j.Run(ctx, ownershipTagCandidatesCypher, map[string]any{"uid": hostUID, "limit": limit})
	if err != nil {
		return sec, nil, err
	}

	tfUIDs, checkNodes := collectOwnershipCheckNodes(wiRows, tfRows, tagRows, access.Scoped())
	verdict := ownership.AllowAll()
	if access.Scoped() && len(checkNodes) > 0 {
		verdict, err = checker.Check(ctx, access, checkNodes)
		if err != nil {
			return sec, nil, err
		}
	}

	var codeRows []map[string]any
	if len(tfUIDs) > 0 {
		codeRows, err = deps.Neo4j.Run(ctx, ownershipTFCodeCypher, map[string]any{"tsr_uids": tfUIDs, "limit": limit})
		if err != nil {
			return sec, nil, err
		}
	}

	sec, repoIDs := buildCodeAndIaCSection(wiRows, tfRows, tagRows, codeRows, access, verdict, grantIDs)
	return sec, repoIDs, nil
}

func readForensicLogSection(
	ctx context.Context,
	deps Dependencies,
	hostUID string,
	entryPointUIDs []string,
	limit int,
) (ForensicLogLocationsSection, error) {
	sec := ForensicLogLocationsSection{
		Status: statusNotObserved,
		Sinks:  []LogSink{},
	}

	sourceUIDs := append([]string{hostUID}, entryPointUIDs...)
	eniRows, err := deps.Neo4j.Run(ctx, attachedENIsCypher, map[string]any{"uid": hostUID, "limit": limit})
	if err != nil {
		return sec, err
	}
	var eniUIDs []string
	for _, row := range eniRows {
		if uid := strVal(row["eni_uid"]); uid != "" {
			eniUIDs = append(eniUIDs, uid)
			sourceUIDs = append(sourceUIDs, uid)
		}
	}
	if len(eniUIDs) > 0 {
		netRows, err := deps.Neo4j.Run(ctx, attachedSGAndVPCCypher, map[string]any{"eni_uids": eniUIDs, "limit": limit})
		if err != nil {
			return sec, err
		}
		for _, row := range netRows {
			if uid := strVal(row["node_uid"]); uid != "" {
				sourceUIDs = append(sourceUIDs, uid)
			}
		}
	}

	logRows, err := deps.Neo4j.Run(ctx, forensicLogsCypher, map[string]any{"source_uids": dedupStrings(sourceUIDs), "limit": limit})
	if err != nil {
		return sec, err
	}
	for _, row := range logRows {
		sec.Sinks = append(sec.Sinks, LogSink{
			SourceUID:         strVal(row["source_uid"]),
			LogSourceType:     strVal(row["log_source_type"]),
			LogSourceTypes:    strSliceVal(row["log_source_types"]),
			TargetServiceType: strVal(row["target_service_type"]),
			TargetUID:         strVal(row["target_uid"]),
			TargetARN:         strVal(row["target_arn"]),
			TargetName:        strVal(row["target_name"]),
			ResolutionMode:    strVal(row["resolution_mode"]),
		})
	}
	if len(sec.Sinks) > 0 {
		sec.Status = statusObserved
	}
	return sec, nil
}
