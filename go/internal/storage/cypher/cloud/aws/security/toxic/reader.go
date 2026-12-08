// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toxic

import (
	"context"
	"fmt"
	"sort"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	toxicReadHostBatchSize     = 200
	toxicMaxSampleLateralPeers = 50
	toxicReadLateralRowLimit   = 4000
	toxicReadFanOutRowLimit    = 4000
)

const toxicReadHostsCypher = `UNWIND $host_uids AS host_uid
MATCH (host:CloudResource {uid: host_uid})
RETURN host.uid AS uid,
       coalesce(host.arn, '') AS arn,
       coalesce(host.resource_id, '') AS resource_id,
       coalesce(host.name, '') AS name,
       coalesce(host.account_id, '') AS account_id,
       coalesce(host.region, '') AS region,
       coalesce(host.environment, '') AS environment,
       host.imds_v2_required AS imds_v2_required,
       coalesce(host.imds_http_endpoint, '') AS imds_http_endpoint,
       host.imds_http_put_hop_limit AS imds_http_put_hop_limit,
       host.public_ip_associated AS public_ip_associated,
       host.indirectly_exposed AS indirectly_exposed,
       coalesce(host.indirect_exposure_waf_posture, '') AS indirect_exposure_waf_posture,
       host.indirect_exposure_origin_bypass_risk AS indirect_exposure_origin_bypass_risk,
       coalesce(host.indirect_exposure_entry_point_uid, '') AS indirect_exposure_entry_point_uid,
       coalesce(host.instance_profile_arn, '') AS instance_profile_arn`

const toxicReadExposedViaCypher = `UNWIND $host_uids AS requested_host_uid
MATCH (host:CloudResource {uid: requested_host_uid})-[e:EXPOSED_VIA]->(entry:CloudResource)
RETURN host.uid AS host_uid,
       coalesce(entry.uid, '') AS entry_point_uid,
       coalesce(entry.name, '') AS entry_point_name,
       coalesce(e.exposure_mode, '') AS exposure_mode,
       coalesce(e.waf_posture, '') AS waf_posture,
       coalesce(e.origin_bypass_risk, false) AS origin_bypass_risk,
       coalesce(e.source_fact_ids, []) AS source_fact_ids
ORDER BY host_uid ASC, entry_point_uid ASC, exposure_mode ASC
LIMIT $row_limit`

const toxicReadBroadIAMCypher = `UNWIND $host_uids AS requested_host_uid
MATCH (host:CloudResource {uid: requested_host_uid})-[:USES_PROFILE]->(:CloudResource)-[:HAS_ROLE]->(role:CloudResource)-[b:CAN_PERFORM_BROAD]->(scope:IAMWildcardScope)
RETURN host.uid AS host_uid,
       coalesce(role.uid, '') AS role_uid,
       coalesce(role.arn, '') AS role_arn,
       coalesce(role.name, '') AS role_name,
       coalesce(b.wildcard_tier, '') AS wildcard_tier,
       coalesce(b.actions, []) AS actions,
       coalesce(b.conditioned, false) AS conditioned,
       coalesce(b.source_fact_ids, []) AS source_fact_ids,
       coalesce(scope.uid, '') AS scope_uid,
       coalesce(scope.scope_kind, '') AS scope_kind,
       coalesce(scope.service, '') AS service
ORDER BY host_uid ASC, role_uid ASC, scope_uid ASC
LIMIT $row_limit`

const toxicReadUnrestrictedEgressCypher = `UNWIND $host_uids AS requested_host_uid
MATCH (host:CloudResource {uid: requested_host_uid})<-[:AWS_ec2_network_interface_attached_to_resource]-(eni:CloudResource)
MATCH (eni)-[:AWS_ec2_network_interface_uses_security_group]->(sg:CloudResource)-[:ALLOWS_EGRESS]->(rule:SecurityGroupRule)-[:TO]->(cidr:CidrBlock)
WHERE cidr.is_internet = true
RETURN host.uid AS host_uid,
       coalesce(sg.uid, '') AS sg_uid,
       coalesce(sg.name, '') AS sg_name,
       coalesce(rule.uid, '') AS rule_uid,
       coalesce(rule.ip_protocol, '') AS ip_protocol,
       rule.from_port AS from_port,
       rule.to_port AS to_port,
       coalesce(cidr.cidr, '') AS cidr,
       coalesce(rule.source_fact_id, '') AS source_fact_id
ORDER BY host_uid ASC, sg_uid ASC, rule_uid ASC
LIMIT $row_limit`

const toxicReadLateralCypher = `UNWIND $host_uids AS requested_host_uid
MATCH (host:CloudResource {uid: requested_host_uid})-[rel:CAN_REACH_LATERALLY]->(peer:CloudResource)
RETURN host.uid AS host_uid,
       coalesce(peer.uid, '') AS peer_uid,
       coalesce(peer.resource_type, '') AS peer_resource_type,
       coalesce(rel.source_fact_ids, []) AS source_fact_ids
ORDER BY host_uid ASC, peer_uid ASC
LIMIT $lateral_row_limit`

// HostGraphSignals carries bounded, deterministic risk signals read for one
// existing :CloudResource EC2 host across cloud, IAM, egress, lateral, SSM, and
// code/IaC subgraphs.
type HostGraphSignals struct {
	UID                      string
	ARN                      string
	ResourceID               string
	Name                     string
	AccountID                string
	Region                   string
	Environment              string
	IMDSv2Required           *bool
	IMDSHTTPEndpoint         string
	IMDSHTTPPutHopLimit      *int64
	PublicIPAssociated       *bool
	IndirectlyExposed        *bool
	IndirectWAFPosture       string
	IndirectOriginBypassRisk *bool
	IndirectEntryPointUID    string
	InstanceProfileARN       string
	ExposureEdges            []ExposureEdgeSignal
	BroadIAMGrants           []IAMBroadGrantSignal
	UnrestrictedEgress       []EgressRuleSignal
	LateralReachCount        int
	LateralPeerUIDs          []string
	LateralEvidenceIDs       []string
	SSMApplications          []SSMPackageSignal
	SSMPlatform              *SSMPlatformSignal
	RepoLinks                []RepoLinkSignal
	AdvisoryGroups           []AdvisoryGroupSignal
	RuntimeDeclarations      []RuntimeDeclSignal
}

// ExposureEdgeSignal captures one (host)-[:EXPOSED_VIA]->(entry) edge.
type ExposureEdgeSignal struct {
	EntryPointUID    string
	EntryPointName   string
	ExposureMode     string
	WAFPosture       string
	OriginBypassRisk bool
	SourceFactIDs    []string
}

// IAMBroadGrantSignal captures one instance-profile role CAN_PERFORM_BROAD grant.
type IAMBroadGrantSignal struct {
	RoleUID       string
	RoleARN       string
	RoleName      string
	ScopeUID      string
	ScopeKind     string
	Service       string
	WildcardTier  string
	Actions       []string
	Conditioned   bool
	SourceFactIDs []string
}

// EgressRuleSignal captures one internet-open ALLOWS_EGRESS rule attached to a host ENI SG.
type EgressRuleSignal struct {
	SGUID        string
	SGName       string
	RuleUID      string
	IPProtocol   string
	FromPort     *int64
	ToPort       *int64
	CIDR         string
	SourceFactID string
}

// SSMPackageSignal captures one SSMHostApplication package record on a host.
type SSMPackageSignal struct {
	Name         string
	Version      string
	Release      string
	Architecture string
	SourceFactID string
}

// SSMPlatformSignal captures the SSMHostPlatform OS record for a host.
type SSMPlatformSignal struct {
	PlatformType    string
	PlatformName    string
	PlatformVersion string
	SourceFactID    string
}

// RepoLinkSignal captures one Repository link back to a host.
type RepoLinkSignal struct {
	RepoID     string
	RepoName   string
	LinkSource string
}

// AdvisoryGroupSignal captures one Repository AFFECTED_BY AdvisoryGroup link.
type AdvisoryGroupSignal struct {
	RepoID          string
	AdvisoryGroupID string
	CVEIDs          []string
	AdvisoryIDs     []string
	Ecosystem       string
	PURL            string
}

// RuntimeDeclSignal captures one Repository DECLARES_RUNTIME RuntimeDeclaration.
type RuntimeDeclSignal struct {
	RepoID       string
	Runtime      string
	RawSpec      string
	SpecKind     string
	VersionMajor *int64
	VersionMinor *int64
	Distribution string
}

// ReadHostRiskSignals executes 4 separate indexed read phases anchored strictly
// on host UIDs, SSM instance_ids, and Repository ids, returning sorted signals
// only for :CloudResource hosts that actually exist in the graph.
func (w *ToxicCombinationWriter) ReadHostRiskSignals(ctx context.Context, hostUIDs []string) ([]HostGraphSignals, error) {
	uniqueUIDs := toxicUniqueSortedStrings(hostUIDs)
	if len(uniqueUIDs) == 0 {
		return nil, nil
	}
	if w.reader == nil {
		return nil, fmt.Errorf("toxic combination writer reader is required")
	}

	byUID := make(map[string]*HostGraphSignals, len(uniqueUIDs))
	if err := w.toxicReadHostsAndExposurePhase(ctx, uniqueUIDs, byUID); err != nil {
		return nil, err
	}
	if len(byUID) == 0 {
		return nil, nil
	}

	existingUIDs := make([]string, 0, len(byUID))
	for uid := range byUID {
		existingUIDs = append(existingUIDs, uid)
	}
	sort.Strings(existingUIDs)

	if err := w.toxicReadBroadIAMPhase(ctx, existingUIDs, byUID); err != nil {
		return nil, err
	}
	if err := w.toxicReadEgressAndLateralPhase(ctx, existingUIDs, byUID); err != nil {
		return nil, err
	}
	if err := w.toxicReadSSMAndRepoPhase(ctx, existingUIDs, byUID); err != nil {
		return nil, err
	}

	out := make([]HostGraphSignals, 0, len(existingUIDs))
	for _, uid := range existingUIDs {
		sig := byUID[uid]
		toxicSortHostSignals(sig)
		out = append(out, *sig)
	}
	return out, nil
}

func (w *ToxicCombinationWriter) toxicReadHostsAndExposurePhase(
	ctx context.Context,
	hostUIDs []string,
	byUID map[string]*HostGraphSignals,
) error {
	for _, chunk := range sourcecypher.ChunkStrings(hostUIDs, toxicReadHostBatchSize) {
		rows, err := w.toxicRunRead(ctx, toxicReadHostsCypher, map[string]any{"host_uids": chunk}, "hosts")
		if err != nil {
			return err
		}
		for _, row := range rows {
			uid := toxicStringVal(row["uid"])
			if uid == "" {
				continue
			}
			byUID[uid] = &HostGraphSignals{
				UID:                      uid,
				ARN:                      toxicStringVal(row["arn"]),
				ResourceID:               toxicStringVal(row["resource_id"]),
				Name:                     toxicStringVal(row["name"]),
				AccountID:                toxicStringVal(row["account_id"]),
				Region:                   toxicStringVal(row["region"]),
				Environment:              toxicStringVal(row["environment"]),
				IMDSv2Required:           toxicBoolPtrVal(row["imds_v2_required"]),
				IMDSHTTPEndpoint:         toxicStringVal(row["imds_http_endpoint"]),
				IMDSHTTPPutHopLimit:      toxicInt64PtrVal(row["imds_http_put_hop_limit"]),
				PublicIPAssociated:       toxicBoolPtrVal(row["public_ip_associated"]),
				IndirectlyExposed:        toxicBoolPtrVal(row["indirectly_exposed"]),
				IndirectWAFPosture:       toxicStringVal(row["indirect_exposure_waf_posture"]),
				IndirectOriginBypassRisk: toxicBoolPtrVal(row["indirect_exposure_origin_bypass_risk"]),
				IndirectEntryPointUID:    toxicStringVal(row["indirect_exposure_entry_point_uid"]),
				InstanceProfileARN:       toxicStringVal(row["instance_profile_arn"]),
			}
		}
		expRows, err := w.toxicRunRead(ctx, toxicReadExposedViaCypher, map[string]any{"host_uids": chunk, "row_limit": toxicReadFanOutRowLimit}, "exposed_via")
		if err != nil {
			return err
		}
		for _, row := range expRows {
			sig := byUID[toxicStringVal(row["host_uid"])]
			if sig == nil {
				continue
			}
			sig.ExposureEdges = append(sig.ExposureEdges, ExposureEdgeSignal{
				EntryPointUID:    toxicStringVal(row["entry_point_uid"]),
				EntryPointName:   toxicStringVal(row["entry_point_name"]),
				ExposureMode:     toxicStringVal(row["exposure_mode"]),
				WAFPosture:       toxicStringVal(row["waf_posture"]),
				OriginBypassRisk: toxicBoolVal(row["origin_bypass_risk"]),
				SourceFactIDs:    toxicStringSliceVal(row["source_fact_ids"]),
			})
		}
	}
	return nil
}

func (w *ToxicCombinationWriter) toxicReadBroadIAMPhase(
	ctx context.Context,
	hostUIDs []string,
	byUID map[string]*HostGraphSignals,
) error {
	for _, chunk := range sourcecypher.ChunkStrings(hostUIDs, toxicReadHostBatchSize) {
		rows, err := w.toxicRunRead(ctx, toxicReadBroadIAMCypher, map[string]any{"host_uids": chunk, "row_limit": toxicReadFanOutRowLimit}, "broad_iam")
		if err != nil {
			return err
		}
		for _, row := range rows {
			sig := byUID[toxicStringVal(row["host_uid"])]
			if sig == nil {
				continue
			}
			sig.BroadIAMGrants = append(sig.BroadIAMGrants, IAMBroadGrantSignal{
				RoleUID:       toxicStringVal(row["role_uid"]),
				RoleARN:       toxicStringVal(row["role_arn"]),
				RoleName:      toxicStringVal(row["role_name"]),
				ScopeUID:      toxicStringVal(row["scope_uid"]),
				ScopeKind:     toxicStringVal(row["scope_kind"]),
				Service:       toxicStringVal(row["service"]),
				WildcardTier:  toxicStringVal(row["wildcard_tier"]),
				Actions:       toxicStringSliceVal(row["actions"]),
				Conditioned:   toxicBoolVal(row["conditioned"]),
				SourceFactIDs: toxicStringSliceVal(row["source_fact_ids"]),
			})
		}
	}
	return nil
}

func (w *ToxicCombinationWriter) toxicReadEgressAndLateralPhase(
	ctx context.Context,
	hostUIDs []string,
	byUID map[string]*HostGraphSignals,
) error {
	peersByHost := make(map[string]map[string]struct{}, len(hostUIDs))
	latEvByHost := make(map[string]map[string]struct{}, len(hostUIDs))
	for _, chunk := range sourcecypher.ChunkStrings(hostUIDs, toxicReadHostBatchSize) {
		egressRows, err := w.toxicRunRead(ctx, toxicReadUnrestrictedEgressCypher, map[string]any{"host_uids": chunk, "row_limit": toxicReadFanOutRowLimit}, "egress")
		if err != nil {
			return err
		}
		for _, row := range egressRows {
			sig := byUID[toxicStringVal(row["host_uid"])]
			if sig == nil {
				continue
			}
			sig.UnrestrictedEgress = append(sig.UnrestrictedEgress, EgressRuleSignal{
				SGUID:        toxicStringVal(row["sg_uid"]),
				SGName:       toxicStringVal(row["sg_name"]),
				RuleUID:      toxicStringVal(row["rule_uid"]),
				IPProtocol:   toxicStringVal(row["ip_protocol"]),
				FromPort:     toxicInt64PtrVal(row["from_port"]),
				ToPort:       toxicInt64PtrVal(row["to_port"]),
				CIDR:         toxicStringVal(row["cidr"]),
				SourceFactID: toxicStringVal(row["source_fact_id"]),
			})
		}
		latRows, err := w.toxicRunRead(ctx, toxicReadLateralCypher, map[string]any{"host_uids": chunk, "lateral_row_limit": toxicReadLateralRowLimit}, "lateral")
		if err != nil {
			return err
		}
		for _, row := range latRows {
			hostUID := toxicStringVal(row["host_uid"])
			if byUID[hostUID] == nil {
				continue
			}
			peerUID := toxicStringVal(row["peer_uid"])
			if peerUID != "" {
				if peersByHost[hostUID] == nil {
					peersByHost[hostUID] = make(map[string]struct{})
				}
				peersByHost[hostUID][peerUID] = struct{}{}
			}
			for _, fid := range toxicStringSliceVal(row["source_fact_ids"]) {
				if latEvByHost[hostUID] == nil {
					latEvByHost[hostUID] = make(map[string]struct{})
				}
				latEvByHost[hostUID][fid] = struct{}{}
			}
		}
	}
	for hostUID, peers := range peersByHost {
		sig := byUID[hostUID]
		sortedPeers := toxicMapKeysSorted(peers)
		sig.LateralReachCount = len(sortedPeers)
		if len(sortedPeers) > toxicMaxSampleLateralPeers {
			sortedPeers = sortedPeers[:toxicMaxSampleLateralPeers]
		}
		sig.LateralPeerUIDs = sortedPeers
	}
	for hostUID, fids := range latEvByHost {
		byUID[hostUID].LateralEvidenceIDs = toxicMapKeysSorted(fids)
	}
	return nil
}

func (w *ToxicCombinationWriter) toxicRunRead(
	ctx context.Context,
	cypher string,
	params map[string]any,
	stage string,
) ([]map[string]any, error) {
	rows, err := w.reader.Run(ctx, cypher, params)
	if err != nil {
		return nil, sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("read toxic combination %s: %w", stage, err))
	}
	return rows, nil
}
