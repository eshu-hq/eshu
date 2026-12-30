// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"strings"

	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// Reducer conflict domains name the key spaces the claim conflict keys serialize on.
const (
	// ReducerConflictDomainScope serializes claims within one scope.
	ReducerConflictDomainScope                       = "scope"
	reducerConflictDomainCodeGraph                   = "code_graph"
	ReducerConflictDomainPlatformGraph               = "platform_graph"
	reducerConflictDomainResourceScope               = "resource_scope"
	reducerConflictDomainCloudResourceNode           = "cloud_resource_node"
	reducerConflictDomainAdvisoryGroup               = "advisory_group"
	reducerConflictDomainSecurityAlertReconciliation = "security_alert_reconciliation"

	reducerConflictKeyPrefixResourceScope               = "resource-scope:v1:"
	reducerConflictKeyPrefixCloudResourceNode           = "cloud-resource-node:v1:"
	reducerConflictKeyPrefixAdvisoryGroup               = "advisory-group:v1:"
	reducerConflictKeyPrefixSecurityAlertReconciliation = "security-alert-reconciliation:v1:"

	// reducerConflictKeyPrefixPlatformGraph is the versioned prefix for all
	// platform_graph conflict keys. The key is hashed over a partition token plus
	// the scope so that non-conflicting platform-graph work drains concurrently
	// while true same-target conflicts still serialize.
	//
	// Two partition tokens exist under this prefix:
	//   - "platform-node-writer:<scope>" — shared by WorkloadMaterialization and
	//     DeploymentMapping (both MERGE the same (p:Platform {id}) node and
	//     WorkloadMaterialization holds no advisory lock, so they must serialize).
	//   - "<domain>:<scope>" — one key per non-Platform-writing domain
	//     (WorkloadIdentity, CloudAssetResolution, DeployableUnitCorrelation),
	//     which drain concurrently with each other and with the Platform pair.
	//
	// Version history:
	//   v1 (pre-#3672): raw scopeKey — all 5 platform-graph domains shared one
	//     coarse key per scope, serializing ~26k intents into a 25-min queue wait.
	//   v2 (#3672): partitioned by graph-write target — Platform-node writers share
	//     one key; non-Platform domains get per-domain keys. Removes the false
	//     serialization while preserving the real same-Platform-node MERGE fence.
	reducerConflictKeyPrefixPlatformGraph = "platform-graph:v2:"
)

type reducerResourceConflictStatus string

const (
	reducerResourceConflictStatusSafe    reducerResourceConflictStatus = "safe"
	reducerResourceConflictStatusRisky   reducerResourceConflictStatus = "risky"
	reducerResourceConflictStatusBlocked reducerResourceConflictStatus = "blocked"
)

type reducerResourceConflictPolicy struct {
	Domain   reducercontract.Domain
	Status   reducerResourceConflictStatus
	Evidence string
}

var reducerResourceConflictPolicies = []reducerResourceConflictPolicy{
	{
		Domain:   reducercontract.DomainAWSResourceMaterialization,
		Status:   reducerResourceConflictStatusSafe,
		Evidence: "scope-generation node writer is idempotent by CloudResource uid and has no scope-wide retract",
	},
	{
		Domain:   reducercontract.DomainGCPResourceMaterialization,
		Status:   reducerResourceConflictStatusRisky,
		Evidence: "scope-generation node writer is idempotent, but promotion needs provider-specific contention proof",
	},
	{
		Domain:   reducercontract.DomainAzureResourceMaterialization,
		Status:   reducerResourceConflictStatusRisky,
		Evidence: "scope-generation node writer is idempotent, but promotion needs Azure case-fold contention proof",
	},
	{
		Domain:   reducercontract.DomainEC2InstanceNodeMaterialization,
		Status:   reducerResourceConflictStatusRisky,
		Evidence: "scope-generation EC2 node writer needs partition-filtered load proof before promotion",
	},
	{
		Domain:   reducercontract.DomainKubernetesWorkloadMaterialization,
		Status:   reducerResourceConflictStatusRisky,
		Evidence: "scope-generation workload node writer needs namespace/uid partition proof before promotion",
	},
	{
		Domain:   reducercontract.DomainSecurityGroupCidrMaterialization,
		Status:   reducerResourceConflictStatusRisky,
		Evidence: "endpoint-node materialization shares the security-group scope trigger until partitioned loads exist",
	},
	{
		Domain:   reducercontract.DomainSecurityGroupRuleMaterialization,
		Status:   reducerResourceConflictStatusRisky,
		Evidence: "rule-node materialization shares the security-group scope trigger until partitioned loads exist",
	},
	blockedResourceConflictPolicy(reducercontract.DomainAWSRelationshipMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainGCPRelationshipMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainAzureRelationshipMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainWorkloadCloudRelationshipMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainIAMCanAssumeMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainIAMEscalationMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainIAMCanPerformMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainS3LogsToMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainS3ExternalPrincipalGrantMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainS3InternetExposureMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainRDSPostureMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainEC2UsesProfileMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainIAMInstanceProfileRoleMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainEC2InternetExposureMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainKubernetesCorrelationMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainKubernetesTopologyMaterialization),
	blockedResourceConflictPolicy(reducercontract.DomainSecurityGroupReachabilityMaterialization),
}

func blockedResourceConflictPolicy(domain reducercontract.Domain) reducerResourceConflictPolicy {
	return reducerResourceConflictPolicy{
		Domain:   domain,
		Status:   reducerResourceConflictStatusBlocked,
		Evidence: "handler still performs scope-wide load, readiness, write, or retract semantics",
	}
}

// ReducerConflictDomainKey returns the durable claim fence for one reducer
// intent. The key remains scope-scoped so newer generations cannot overtake
// older work for the same repo, while the domain separates graph families that
// do not share the same graph write-hot spots.
//
// Platform-graph partition (#3672): before this change all five platform-graph
// domains shared a single coarse (platform_graph, scopeKey) pair, so only one
// of them could be in-flight per scope. ~26k intents drained serially (~25-min
// queue wait). The partition splits the conflict key by the actual graph-write
// target so non-conflicting work drains concurrently while true write conflicts
// still serialize.
//
// Verified write-target analysis (source-confirmed, see the per-domain table in
// go/internal/storage/postgres/README.md):
//
//	| Domain                      | Write target                              | MERGEs :Platform {id}? |
//	|-----------------------------|-------------------------------------------|------------------------|
//	| WorkloadMaterialization     | MERGE (p:Platform {id}) + Workload/Endpoint| YES (PlatformGraphLocker) |
//	| DeploymentMapping           | MERGE (p:Platform {id}) + PROVISIONS_PLATFORM | YES (PlatformGraphLocker) |
//	| WorkloadIdentity            | Postgres fact_records ON CONFLICT (domain_family, fact_id)| no (idempotent upsert) |
//	| CloudAssetResolution        | Postgres fact_records ON CONFLICT (domain_family, fact_id)| no (idempotent upsert) |
//	| DeployableUnitCorrelation   | MERGE (Repository)-[:CORRELATES_DEPLOYABLE_UNIT]->(Repository) | no |
//
// WorkloadMaterialization and DeploymentMapping BOTH run
// MERGE (p:Platform {id: row.platform_id}) over the same platform_id namespace.
// Both now hold the PlatformGraphLocker advisory lock for exact graph conflict
// keys. The queue's shared scope key remains a conservative first fence for
// these two domains, preserving the #3672 scheduling contract and avoiding a
// same-scope handoff through graph-lock contention.
//
// Therefore the two Platform-node writers share ONE conflict key (the
// platform-node-writer group token + scope) so the queue fence still serializes
// them exactly as before. The three non-Platform-writing domains each get their
// own per-domain key so they drain concurrently with each other and with the
// platform-node-writer pair. This is the smallest provably-correct partition:
// it removes the false serialization between the graph-edge / Postgres-fact
// domains while preserving the real same-target Platform MERGE serialization.
func ReducerConflictDomainKey(intent projectorcontract.ReducerIntent[reducercontract.Domain]) (string, string) {
	scopeKey := strings.TrimSpace(intent.ScopeID)
	if policy, ok := reducerResourceConflictPolicyFor(intent.Domain); ok {
		if policy.Status == reducerResourceConflictStatusSafe {
			if key, ok := reducerCloudResourceNodeConflictKey(intent); ok {
				return reducerConflictDomainCloudResourceNode, key
			}
		}
		return reducerConflictDomainResourceScope, reducerResourceScopeConflictKey(scopeKey)
	}
	switch intent.Domain {
	case reducercontract.DomainAdvisoryGroupProjection:
		// #10411: the projection reconciles one AdvisoryGroup node and its
		// AFFECTED_BY edges per intent, keyed by the group id in the entity
		// key. Partition by that key: the same group never reconciles
		// concurrently from two scopes (which could interleave an older
		// winners read over a newer one), while disjoint groups — including
		// many groups touched by one scope pass — drain in parallel instead
		// of serializing on the scope key. A blank entity key falls back to
		// the scope key rather than one global key for every group.
		if entityKey := strings.TrimSpace(intent.EntityKey); entityKey != "" {
			return reducerConflictDomainAdvisoryGroup, reducerHashedConflictKey(reducerConflictKeyPrefixAdvisoryGroup, entityKey)
		}
		return reducerConflictDomainAdvisoryGroup, reducerHashedConflictKey(reducerConflictKeyPrefixAdvisoryGroup, scopeKey)
	case reducercontract.DomainSecurityAlertReconciliation:
		// #12475: partitioned org-wide security_alert_reconciliation intents
		// carry a ":part:" suffix on EntityKey and own disjoint repository
		// alert subsets written via idempotent ON CONFLICT (domain_family, fact_id) upserts.
		// Partition them onto their own conflict domain keyed by EntityKey so
		// an org-wide supply_chain_impact backlog cannot starve alert readback
		// and disjoint partitions drain concurrently while same-partition
		// retries stay serialized. Unpartitioned single-repo intents retain
		// the coarse (scope, scopeID) fence (#8827).
		if entityKey := strings.TrimSpace(intent.EntityKey); isSecurityAlertReconciliationPartitionEntityKey(entityKey) {
			return reducerConflictDomainSecurityAlertReconciliation, reducerHashedConflictKey(reducerConflictKeyPrefixSecurityAlertReconciliation, entityKey)
		}
		return ReducerConflictDomainScope, scopeKey
	case reducercontract.DomainCodeCallMaterialization,
		reducercontract.DomainSemanticEntityMaterialization,
		reducercontract.DomainSQLRelationshipMaterialization,
		reducercontract.DomainShellExecMaterialization,
		reducercontract.DomainInheritanceMaterialization:
		return reducerConflictDomainCodeGraph, scopeKey
	case reducercontract.DomainWorkloadMaterialization,
		reducercontract.DomainPlatformInfraMaterialization,
		reducercontract.DomainDeploymentMapping:
		// One shared, scope-keyed conflict key serializes three domains that must
		// not overlap for the same scope:
		//   - WorkloadMaterialization and PlatformInfraMaterialization both
		//     MERGE (p:Platform {id}) over the same platform_id namespace, and
		//     WorkloadMaterialization holds no advisory lock, so they must
		//     serialize to avoid a commit-time MERGE race (#3672 review P1).
		//   - DeploymentMapping does not MERGE Platform, but its cross-repo
		//     resolution requeues workload materialization via
		//     ReplayWorkloadMaterialization, which can only reopen a SUCCEEDED
		//     workload row; if a same-scope workload item is claimed/running the
		//     replay's ON CONFLICT DO NOTHING re-enqueue is silently lost and the
		//     in-flight workload commits without the stronger deployment evidence.
		//     Sharing this key keeps DeploymentMapping and WorkloadMaterialization
		//     from running concurrently for a scope, preserving replay ordering.
		return ReducerConflictDomainPlatformGraph, reducerPlatformNodeWriterConflictKey(scopeKey)
	case reducercontract.DomainWorkloadIdentity,
		reducercontract.DomainDeployableUnitCorrelation,
		reducercontract.DomainCloudAssetResolution:
		// None of these MERGE a :Platform node and none requeue workload
		// materialization: WorkloadIdentity and CloudAssetResolution upsert
		// Postgres fact_records keyed by intent id (idempotent), and
		// DeployableUnitCorrelation MERGEs only
		// (Repository)-[:CORRELATES_DEPLOYABLE_UNIT]->(Repository) edges. They do
		// not conflict with the Platform-node writers or with each other, so each
		// gets its own per-domain key and drains concurrently.
		return ReducerConflictDomainPlatformGraph, ReducerPlatformGraphConflictKey(intent.Domain, scopeKey)
	default:
		return ReducerConflictDomainScope, scopeKey
	}
}

// reducerPlatformNodeWriterConflictKey returns the shared, scope-keyed conflict
// key for the reducer domains that must serialize for a scope:
// WorkloadMaterialization, PlatformInfraMaterialization, and DeploymentMapping.
// All three produce the IDENTICAL key for a scope so the queue fence keeps them
// from being claimed concurrently. WorkloadMaterialization and
// PlatformInfraMaterialization both MERGE (p:Platform {id}); WorkloadMaterialization
// holds no advisory lock, so this fence prevents an unprotected concurrent MERGE
// on the same Platform node (#3672 review P1). DeploymentMapping does not MERGE
// Platform but requeues workload materialization via ReplayWorkloadMaterialization
// (reopen-succeeded-only), so it must not overlap a same-scope in-flight workload
// item or the replay is silently lost.
func reducerPlatformNodeWriterConflictKey(scopeKey string) string {
	return reducerHashedConflictKey(
		reducerConflictKeyPrefixPlatformGraph,
		"platform-node-writer:"+strings.TrimSpace(scopeKey),
	)
}

// ReducerPlatformGraphConflictKey returns a versioned hashed conflict key for a
// non-Platform-writing platform-graph domain. It encodes both the domain name
// and the scope so that different such domains for the same scope produce
// distinct conflict keys (enabling concurrent drain) while the same domain and
// scope always produce the same key (preserving same-scope serialization within
// a domain). It MUST NOT be used for the Platform-node writers
// (WorkloadMaterialization, DeploymentMapping) — those share one key via
// reducerPlatformNodeWriterConflictKey.
func ReducerPlatformGraphConflictKey(domain reducercontract.Domain, scopeKey string) string {
	return reducerHashedConflictKey(
		reducerConflictKeyPrefixPlatformGraph,
		string(domain)+":"+strings.TrimSpace(scopeKey),
	)
}

func reducerResourceConflictPolicyFor(domain reducercontract.Domain) (reducerResourceConflictPolicy, bool) {
	for _, policy := range reducerResourceConflictPolicies {
		if policy.Domain == domain {
			return policy, true
		}
	}
	return reducerResourceConflictPolicy{}, false
}

func reducerCloudResourceNodeConflictKey(intent projectorcontract.ReducerIntent[reducercontract.Domain]) (string, bool) {
	entityKey := strings.TrimSpace(intent.EntityKey)
	if !strings.HasPrefix(entityKey, "aws_resource_materialization:") {
		return "", false
	}
	if reducerConflictValueHasRawLocator(entityKey) {
		return "", false
	}
	return reducerHashedConflictKey(reducerConflictKeyPrefixCloudResourceNode, entityKey), true
}

func reducerResourceScopeConflictKey(scopeKey string) string {
	return reducerHashedConflictKey(reducerConflictKeyPrefixResourceScope, scopeKey)
}

func reducerHashedConflictKey(prefix string, value string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(value)))
	return prefix + hex.EncodeToString(sum[:])
}

// isSecurityAlertReconciliationPartitionEntityKey matches only projector-emitted
// partitioned security_alert_reconciliation keys ending in ":part:<16-hex>"
// so a scope ID containing ":part:" cannot accidentally bypass the #8827 fence.
func isSecurityAlertReconciliationPartitionEntityKey(entityKey string) bool {
	const marker = ":part:"
	const digestLen = 16
	idx := strings.LastIndex(entityKey, marker)
	if idx <= 0 {
		return false
	}
	digest := entityKey[idx+len(marker):]
	if len(digest) != digestLen {
		return false
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func reducerConflictValueHasRawLocator(value string) bool {
	raw := strings.TrimSpace(strings.ToLower(value))
	for _, marker := range []string{
		"arn" + ":",
		"/sub" + "scriptions/",
		"//",
		"/",
		"credential",
		"secret",
		"token",
	} {
		if strings.Contains(raw, marker) {
			return true
		}
	}
	return reducerConflictValueHasIPv4(raw)
}

func reducerConflictValueHasIPv4(value string) bool {
	candidates := strings.FieldsFunc(value, func(r rune) bool {
		return (r < '0' || r > '9') && r != '.'
	})
	for _, candidate := range candidates {
		if strings.Count(candidate, ".") != 3 {
			continue
		}
		ip := net.ParseIP(candidate)
		if ip != nil && ip.To4() != nil {
			return true
		}
	}
	return false
}
