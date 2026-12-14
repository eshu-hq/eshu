// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package portability

import (
	"cmp"
	"slices"
)

// prefixRules covers resource-type families no exact rule names. Classify
// walks them longest prefix first, so a narrow family (aws_ec2_transit_)
// wins over a broad one (aws_ec2_).
var prefixRules = sortedLongestFirst([]prefixRule{
	{prefix: "aws_vpc", rule: networkRule},
	{prefix: "aws_ec2_subnet", rule: networkRule},
	{prefix: "aws_ec2_vpc", rule: networkRule},
	{prefix: "aws_ec2_transit_gateway", rule: rule{
		gcp:   m(me, "Network Connectivity Center hub", hi),
		azure: m(me, "Virtual WAN hub", hi),
		k8s:   m(dc, "cluster networking (no direct equivalent)", hi),
		notes: "hub-and-spoke routing must be redesigned on the target network",
	}},
	{prefix: "aws_ec2_", rule: rule{
		gcp:   m(me, "Compute Engine resource", md),
		azure: m(me, "Azure compute resource", md),
		k8s:   m(me, "node or Pod-level resource", md),
		notes: "EC2 sub-resource; follows its parent instance or network",
	}},
	{prefix: "aws_rds_", rule: databaseRule},
	{prefix: "aws_db_", rule: databaseRule},
	{prefix: "aws_elasticache_", rule: rule{
		gcp:   m(me, "Memorystore", md),
		azure: m(me, "Azure Cache for Redis", md),
		k8s:   m(pt, "Redis or Valkey operator", md),
		notes: "cache data is usually rebuilt; check cluster mode and auth",
	}},
	{prefix: "aws_s3_", rule: rule{
		gcp:   m(me, "Cloud Storage bucket setting", lo),
		azure: m(me, "Blob Storage setting", lo),
		k8s:   m(me, "object store setting", md),
		notes: "bucket sub-configuration; migrate with its bucket",
	}},
	{prefix: "aws_iam_", rule: rule{
		gcp:   m(dc, "Cloud IAM", hi),
		azure: m(dc, "Entra ID / Azure RBAC", hi),
		k8s:   m(dc, "Kubernetes RBAC", hi),
		notes: "identity constructs are provider-specific; re-derive on the target",
	}},
	{prefix: "aws_lambda_", rule: rule{
		gcp:   m(me, "Cloud Run function setting", md),
		azure: m(me, "Azure Functions setting", md),
		k8s:   m(me, "Knative Service setting", md),
		notes: "function sub-resource; migrate with its function",
	}},
	{prefix: "aws_cloudwatch_", rule: rule{
		gcp:   m(me, "Cloud Monitoring / Cloud Logging", md),
		azure: m(me, "Azure Monitor", md),
		k8s:   m(me, "Prometheus / Grafana / Loki", md),
		notes: "alarms, dashboards, and metric filters need rewriting against target metrics",
	}},
	{prefix: "aws_eventbridge_", rule: rule{
		gcp:   m(me, "Eventarc", md),
		azure: m(me, "Event Grid", md),
		k8s:   m(me, "Knative Eventing", md),
		notes: "event routing needs rewriting against target event schemas",
	}},
	{prefix: "aws_route53", rule: rule{
		gcp:   m(me, "Cloud DNS", md),
		azure: m(me, "Azure DNS", md),
		k8s:   m(me, "CoreDNS / ExternalDNS", md),
		notes: "resolver rules and health checks need target equivalents",
	}},
	{prefix: "aws_elbv2_", rule: rule{
		gcp:   m(me, "Cloud Load Balancing component", md),
		azure: m(me, "Application Gateway component", md),
		k8s:   m(pt, "Ingress / Gateway API route", md),
		notes: "load balancer sub-resource; migrate with its balancer",
	}},
	{prefix: "aws_ecs_", rule: rule{
		gcp:   m(me, "Cloud Run / GKE construct", md),
		azure: m(me, "Container Apps / AKS construct", md),
		k8s:   m(pt, "Kubernetes workload construct", md),
		notes: "ECS construct; translate to the target container platform",
	}},
	{prefix: "aws_ecr_", rule: rule{
		gcp:   m(pt, "Artifact Registry setting", lo),
		azure: m(pt, "Azure Container Registry setting", lo),
		k8s:   m(pt, "registry setting", lo),
		notes: "registry sub-resource; migrate with its repository",
	}},
	{prefix: "aws_eks_", rule: rule{
		gcp:   m(pt, "GKE component", md),
		azure: m(pt, "AKS component", md),
		k8s:   m(pt, "cluster add-on", md),
		notes: "EKS add-ons and OIDC providers have managed-cluster equivalents",
	}},
	{prefix: "aws_kms_", rule: rule{
		gcp:   m(me, "Cloud KMS", md),
		azure: m(me, "Key Vault", md),
		k8s:   m(me, "Vault transit", md),
		notes: "key material cannot leave KMS; re-encrypt under target keys",
	}},
	{prefix: "aws_sqs_", rule: messagingRule},
	{prefix: "aws_sns_", rule: messagingRule},
	{prefix: "aws_kinesis", rule: messagingRule},
	{prefix: "aws_apigateway", rule: rule{
		gcp:   m(me, "API Gateway / Apigee", md),
		azure: m(me, "API Management", md),
		k8s:   m(me, "Gateway API", md),
		notes: "API gateway sub-resource; migrate with its API",
	}},
	{prefix: "aws_cognito_", rule: rule{
		gcp:   m(dc, "Identity Platform", hi),
		azure: m(dc, "Entra External ID", hi),
		k8s:   m(dc, "Keycloak", hi),
		notes: "user-pool constructs require identity redesign",
	}},
	{prefix: "aws_waf", rule: rule{
		gcp:   m(me, "Cloud Armor policy", md),
		azure: m(me, "Azure WAF policy", md),
		k8s:   m(dc, "ingress WAF (ModSecurity/Coraza)", hi),
		notes: "managed rule groups do not translate; rebuild rules on the target",
	}},
	{prefix: "aws_efs_", rule: rule{
		gcp:   m(me, "Filestore", md),
		azure: m(me, "Azure Files", md),
		k8s:   m(me, "ReadWriteMany PersistentVolume", md),
		notes: "shared filesystems need data copy and mount updates",
	}},
	{prefix: "aws_", rule: fallbackRule},
	{prefix: "cloudflare_", rule: rule{
		gcp:   m(pt, "Cloudflare resource (provider-neutral; keep as is)", lo),
		azure: m(pt, "Cloudflare resource (provider-neutral; keep as is)", lo),
		k8s:   m(pt, "Cloudflare resource (provider-neutral; keep as is)", lo),
		notes: "Cloudflare sits in front of any cloud; only origins change",
	}},
})

var networkRule = rule{
	gcp:   m(me, "VPC network / subnetwork / Cloud NAT", md),
	azure: m(me, "Virtual Network / subnet / NAT Gateway", md),
	k8s:   m(me, "cluster CNI networking + NetworkPolicy", md),
	notes: "network topology re-creates on the target; re-plan CIDRs and peering",
}

var databaseRule = rule{
	gcp:   m(me, "Cloud SQL", md),
	azure: m(me, "Azure Database for PostgreSQL/MySQL", md),
	k8s:   m(me, "database operator (CloudNativePG or similar)", hi),
	notes: "relational database construct; migrate with its instance",
}

var messagingRule = rule{
	gcp:   m(me, "Pub/Sub", md),
	azure: m(me, "Service Bus / Event Hubs", md),
	k8s:   m(me, "NATS / Kafka (Strimzi)", md),
	notes: "messaging construct; verify delivery semantics on the target",
}

// sortedLongestFirst orders rules by descending prefix length, then prefix,
// so lookups are deterministic and the most specific family wins.
func sortedLongestFirst(rules []prefixRule) []prefixRule {
	slices.SortStableFunc(rules, func(a, b prefixRule) int {
		if c := cmp.Compare(len(b.prefix), len(a.prefix)); c != 0 {
			return c
		}
		return cmp.Compare(a.prefix, b.prefix)
	})
	return rules
}
