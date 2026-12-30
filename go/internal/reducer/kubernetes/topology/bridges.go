// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"fmt"
	"sort"

	contractkube "github.com/eshu-hq/eshu/go/internal/contract/model/kube"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// CrossScopeLookup reads the evidence other scopes own that the cross-domain
// bridges join against. Every method returns only active-generation truth.
// Implementations live in storage/postgres/kubernetes (AWS resources, DNS
// records), the reducer FactStore (repositories), and
// storage/cypher/kubernetes/topology (WorkloadInstance).
type CrossScopeLookup interface {
	// LookupAWSResources returns active aws_resource facts of resourceTypes
	// whose arn, resource_id, or correlation anchor equals one of keys.
	LookupAWSResources(ctx context.Context, keys, resourceTypes []string) ([]facts.Envelope, error)
	// LookupAWSResourcesByARN returns active aws_resource facts whose exact
	// payload ARN equals one of arns across any resource type (#13461).
	LookupAWSResourcesByARN(ctx context.Context, arns []string) ([]facts.Envelope, error)
	// LookupAWSLoadBalancers returns active ELBv2 and classic ELB
	// aws_resource facts with a correlation anchor that equals one of hosts
	// after k8sstore.NormalizeLoadBalancerHost folds both sides.
	LookupAWSLoadBalancers(ctx context.Context, hosts []string) ([]facts.Envelope, error)
	// LookupDNSRecords returns active DNS records of recordTypes whose
	// normalized name is in names or whose normalized alias target is in
	// aliasTargets.
	LookupDNSRecords(ctx context.Context, names, aliasTargets, recordTypes []string) ([]k8sstore.DNSRecordCandidate, error)
	// LookupGitOpsApplications returns active kubernetes_live.gitops_application
	// facts across active Kubernetes scopes whose name equals one of names.
	LookupGitOpsApplications(ctx context.Context, names []string) ([]facts.Envelope, error)
	// LookupGitOpsApplicationsByDestinationServers returns active
	// kubernetes_live.gitops_application facts carrying an explicit destination
	// cluster identity for one of the normalized external destination_server URLs.
	LookupGitOpsApplicationsByDestinationServers(ctx context.Context, servers []string) ([]facts.Envelope, error)
	// ListActiveRepositoryFacts returns every active repository fact.
	ListActiveRepositoryFacts(ctx context.Context) ([]facts.Envelope, error)
	// LookupWorkloadInstances returns the WorkloadInstances reachable from
	// repoIDs by repo_id or DEPLOYMENT_SOURCE, plus (when environments and
	// names are non-empty) WorkloadInstances matching those environments and
	// exact workload names.
	LookupWorkloadInstances(ctx context.Context, repoIDs, environments, names []string) ([]WorkloadInstanceCandidate, error)
}

// WorkloadInstanceVia names the graph path that found a candidate.
type WorkloadInstanceVia = contractkube.WorkloadInstanceVia

const (
	// WorkloadInstanceViaRepoID resolves a workload instance through its GitOps repo ID.
	WorkloadInstanceViaRepoID = contractkube.WorkloadInstanceViaRepoID
	// WorkloadInstanceViaDeploymentSource resolves a workload instance through its deployment source.
	WorkloadInstanceViaDeploymentSource = contractkube.WorkloadInstanceViaDeploymentSource
	// WorkloadInstanceViaEnvironmentName resolves a workload instance through its environment index and exact name.
	WorkloadInstanceViaEnvironmentName = contractkube.WorkloadInstanceViaEnvironmentName
)

// WorkloadInstanceCandidate aliases the Layer 0 contract.
type WorkloadInstanceCandidate = contractkube.WorkloadInstanceCandidate

// Bridge target labels and resolution methods.
const (
	cloudResourceLabel    = "CloudResource"
	dnsRecordLabel        = "DNSRecord"
	repositoryLabel       = "Repository"
	workloadInstanceLabel = "WorkloadInstance"

	resolutionEC2InstanceID                  = "provider_id_ec2_instance_id"
	resolutionEBSVolumeHandle                = "csi_ebs_volume_handle"
	resolutionEFSVolumeHandle                = "csi_efs_volume_handle"
	resolutionCrossplaneCorrelationAnchorARN = "crossplane_correlation_anchor_arn"
	resolutionLoadBalancerHost               = "load_balancer_hostname"
	resolutionDNSRecordHostname              = "dns_record_hostname"
	resolutionDNSRecordLBTarget              = "dns_record_lb_target"
	// resolutionDNSAliasLoadBalancerHost marks a gateway route with no
	// balancer hostname of its own, linked to the one in-scope balancer its
	// bound DNS records all alias (#12429).
	resolutionDNSAliasLoadBalancerHost = "dns_alias_load_balancer_hostname"
	resolutionExternalSecretKey        = "external_secret_remote_key"
	resolutionGitOpsRepoURL            = "gitops_repo_url"
	resolutionRepoWorkloadName         = "gitops_repo_workload_name"
	resolutionDeployRepoWorkload       = "gitops_deployment_repo_workload_name"
	resolutionEnvClusterSuffix         = "_cluster_env"
	resolutionEnvUnboundSuffix         = "_env_unbound"
	resolutionWorkloadNameEnv          = "gitops_workload_name_env"
	bridgeSkipClusterScopeUnknown      = "cluster_scope_unknown"
)

var (
	relBackedBy          = string(edgetype.BackedBy)
	relExposedVia        = string(edgetype.ExposedVia)
	relReadsRemoteSecret = string(edgetype.ReadsRemoteSecret)
	relDeploysFrom       = string(edgetype.DeploysFrom)
	relBindsLiveWorkload = string(edgetype.BindsLiveWorkload)
)

// bridgeSourceLabels are every label that sources a bridge; the desired-set
// retract runs over each observed uid of these labels.
var bridgeSourceLabels = []string{
	crossplaneResourceLabel, externalSecretLabel, gatewayRouteLabel, gitOpsApplicationLabel, ingressLabel,
	nodeLabel, pvcLabel, serviceLabel, workloadLabel,
}

// Ownership sources, mirroring the storage constants' values (#13488).
const (
	OwnershipSourceBindsLiveWorkload = k8sstore.OwnershipSourceBindsLiveWorkload
	OwnershipSourceGitOpsDeploysFrom = k8sstore.OwnershipSourceGitOpsDeploysFrom
	OwnershipSourceDeploysFrom       = k8sstore.OwnershipSourceDeploysFrom
)

// Ownership skip reasons counted in Bridges.OwnershipSkipped.
const (
	ownershipSkipAmbiguous = "ambiguous"
	ownershipSkipMultiRepo = "multi_repo"
)

// Bridges is one generation's resolved cross-domain bridges.
type Bridges struct {
	// Rows are the bridge rows, sorted by type, source, then target key.
	Rows []map[string]any
	// Sources maps each bridge source label to the uids observed this
	// generation, for the desired-set retract.
	Sources map[string][]string
	// Skipped counts bridge references that produced no edge, by reason.
	Skipped map[string]int
	// CrossplaneAWSOutcomes counts the Crossplane managed-resource ARN anchors
	// the AWS bridge resolved, by outcome: linked, unresolved, or ambiguous.
	// One count per exact AWS ARN anchor, so a resource with two anchors counts
	// twice. The unresolved and ambiguous counts are also in Skipped.
	CrossplaneAWSOutcomes map[string]int
	// Ownership is the reducer-derived owning repository per live object
	// (#13488), sorted by cluster then object. Every row is reproducible
	// from this generation's DEPLOYS_FROM, SYNCS_RESOURCE, and
	// BINDS_LIVE_WORKLOAD bridges; ambiguous or multi-repo resolutions
	// fail closed into OwnershipSkipped instead of emitting a row.
	Ownership []k8sstore.OwnershipRow
	// OwnershipSkipped counts objects that produced no ownership row, by
	// reason: ambiguous or multi_repo.
	OwnershipSkipped map[string]int
}

type bridgeKey struct{ relType, sourceUID, targetLabel, targetKey string }

// bridgeSet accumulates bridge rows with one row per (type, source, target).
type bridgeSet struct {
	rows             map[bridgeKey]map[string]any
	skipped          map[string]int
	crossplane       map[string]int
	ownership        map[[2]string]k8sstore.OwnershipRow
	ownershipSkipped map[string]int
}

// addOwnership records one ownership row keyed by (cluster_id, object_id).
func (s *bridgeSet) addOwnership(row k8sstore.OwnershipRow) {
	s.ownership[[2]string{row.ClusterID, row.ObjectID}] = row
}

func (s *bridgeSet) skipOwnership(reason string) { s.ownershipSkipped[reason]++ }

func (s *bridgeSet) add(relType, sourceLabel, sourceUID, targetLabel, targetKey, method, matchKey string, cluster any) {
	key := bridgeKey{relType, sourceUID, targetLabel, targetKey}
	if prior, ok := s.rows[key]; ok {
		// Path (a) and path (b) reaching the same DNS pair keep one edge
		// under the stronger load balancer target method, and its key.
		if method == resolutionDNSRecordLBTarget {
			prior["resolution_method"] = method
			prior["match_key"] = matchKey
		}
		return
	}
	s.rows[key] = map[string]any{
		"relationship_type": relType,
		"source_label":      sourceLabel,
		"target_label":      targetLabel,
		"source_uid":        sourceUID,
		"target_key":        targetKey,
		"resolution_method": method,
		"match_key":         matchKey,
		"cluster_id":        cluster,
	}
}

func (s *bridgeSet) skip(reason string) { s.skipped[reason]++ }

// crossplaneOutcome counts one Crossplane AWS ARN anchor resolution.
func (s *bridgeSet) crossplaneOutcome(outcome string) { s.crossplane[outcome]++ }

// ResolveBridges resolves every cross-domain bridge for snapshot through
// lookup. Each bridge needs exactly one target candidate: none is
// unresolved and several are ambiguous, so no edge is guessed. Any lookup
// error is returned before a row is produced, so a failed read never
// retracts a bridge.
func ResolveBridges(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot) (Bridges, error) {
	set := &bridgeSet{rows: map[bridgeKey]map[string]any{}, skipped: map[string]int{}, crossplane: map[string]int{}, ownership: map[[2]string]k8sstore.OwnershipRow{}, ownershipSkipped: map[string]int{}}
	scopes, err := resolveAWSBridges(ctx, lookup, snapshot, set)
	if err != nil {
		return Bridges{}, err
	}
	routeBound, err := resolveDNSBridges(ctx, lookup, snapshot, set)
	if err != nil {
		return Bridges{}, err
	}
	// The alias balancer bridge needs both the cluster AWS scope and the
	// DNS records path (a) bound, so it runs after the two above.
	if err := resolveDNSAliasBalancerBridges(ctx, lookup, routeBound, scopes, set); err != nil {
		return Bridges{}, err
	}
	if err := resolveGitOpsBridges(ctx, lookup, snapshot, set); err != nil {
		return Bridges{}, err
	}
	out := Bridges{Sources: map[string][]string{}, Skipped: set.skipped, CrossplaneAWSOutcomes: set.crossplane, OwnershipSkipped: set.ownershipSkipped}
	for _, row := range set.ownership {
		out.Ownership = append(out.Ownership, row)
	}
	sort.Slice(out.Ownership, func(i, j int) bool {
		if out.Ownership[i].ClusterID != out.Ownership[j].ClusterID {
			return out.Ownership[i].ClusterID < out.Ownership[j].ClusterID
		}
		return out.Ownership[i].ObjectID < out.Ownership[j].ObjectID
	})
	keys := make([]bridgeKey, 0, len(set.rows))
	for key := range set.rows {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.relType != b.relType {
			return a.relType < b.relType
		}
		if a.sourceUID != b.sourceUID {
			return a.sourceUID < b.sourceUID
		}
		if a.targetLabel != b.targetLabel {
			return a.targetLabel < b.targetLabel
		}
		return a.targetKey < b.targetKey
	})
	for _, key := range keys {
		out.Rows = append(out.Rows, set.rows[key])
	}
	for _, label := range bridgeSourceLabels {
		var uids []string
		if label == workloadLabel {
			for _, w := range snapshot.Bridge.Workloads {
				uids = append(uids, w.UID)
			}
		} else {
			for _, row := range snapshot.Nodes[label] {
				if uid, _ := row["uid"].(string); uid != "" {
					uids = append(uids, uid)
				}
			}
		}
		if len(uids) > 0 {
			sort.Strings(uids)
			out.Sources[label] = uids
		}
	}
	return out, nil
}

func lookupError(what string, err error) error {
	return fmt.Errorf("kubernetes topology bridge lookup %s: %w", what, err)
}

func rowString(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}

func rowStrings(row map[string]any, key string) []string {
	switch values := row[key].(type) {
	case []string:
		return values
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// CloudLookup reads active AWS resources, DNS records, and GitOps applications;
// *storage/postgres/kubernetes.CrossScopeStore implements it.
type CloudLookup interface {
	LookupAWSResources(ctx context.Context, keys, resourceTypes []string) ([]facts.Envelope, error)
	LookupAWSResourcesByARN(ctx context.Context, arns []string) ([]facts.Envelope, error)
	LookupAWSLoadBalancers(ctx context.Context, hosts []string) ([]facts.Envelope, error)
	LookupDNSRecords(ctx context.Context, names, aliasTargets, recordTypes []string) ([]k8sstore.DNSRecordCandidate, error)
	LookupGitOpsApplications(ctx context.Context, names []string) ([]facts.Envelope, error)
	LookupGitOpsApplicationsByDestinationServers(ctx context.Context, servers []string) ([]facts.Envelope, error)
}

// RepositoryLister lists active repository facts; the reducer Postgres
// FactStore implements it.
type RepositoryLister interface {
	ListActiveRepositoryFacts(ctx context.Context) ([]facts.Envelope, error)
}

// WorkloadInstanceLookup reads WorkloadInstance candidates from the graph;
// *storage/cypher/kubernetes/topology.WorkloadInstanceReader implements it.
type WorkloadInstanceLookup interface {
	LookupWorkloadInstances(ctx context.Context, repoIDs, environments, names []string) ([]WorkloadInstanceCandidate, error)
}

// CrossScopeSources composes the three readers into a CrossScopeLookup. It
// holds no logic; each embedded reader serves its own methods.
type CrossScopeSources struct {
	CloudLookup
	RepositoryLister
	WorkloadInstanceLookup
}

var _ CrossScopeLookup = CrossScopeSources{}
