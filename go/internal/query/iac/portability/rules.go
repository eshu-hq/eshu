// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package portability

// Shorthand tiers and efforts keep the rule tables to one line per target.
const (
	pt = TierPortable
	me = TierManagedEquivalent
	dc = TierDeepCoupling
	lo = EffortLow
	md = EffortMedium
	hi = EffortHigh
)

// exactRules maps a normalized resource type to its per-target verdict. The
// table covers the AWS and Cloudflare types the collectors emit most often;
// families of related types are covered by prefixRules.
var exactRules = map[string]rule{
	"aws_s3_bucket": {
		gcp:   m(me, "Cloud Storage bucket", lo),
		azure: m(me, "Blob Storage container", lo),
		k8s:   m(me, "S3-compatible object store (MinIO or Rook-Ceph)", md),
		notes: "object storage maps cleanly; re-check bucket policies, lifecycle rules, and event notifications",
	},
	"aws_ec2_instance": {
		gcp:   m(pt, "Compute Engine instance", md),
		azure: m(pt, "Azure Virtual Machine", md),
		k8s:   m(me, "Deployment (containerize the workload)", hi),
		notes: "lift-and-shift VMs move with image rebuild; containerizing is a larger change",
	},
	"aws_instance": {
		gcp:   m(pt, "Compute Engine instance", md),
		azure: m(pt, "Azure Virtual Machine", md),
		k8s:   m(me, "Deployment (containerize the workload)", hi),
		notes: "lift-and-shift VMs move with image rebuild; containerizing is a larger change",
	},
	"aws_db_instance": {
		gcp:   m(me, "Cloud SQL instance", md),
		azure: m(me, "Azure Database for PostgreSQL/MySQL", md),
		k8s:   m(me, "database operator (CloudNativePG or similar)", hi),
		notes: "engine-compatible move; plan replication cutover, parameter groups, and backups",
	},
	"aws_rds_db_instance": {
		gcp:   m(me, "Cloud SQL instance", md),
		azure: m(me, "Azure Database for PostgreSQL/MySQL", md),
		k8s:   m(me, "database operator (CloudNativePG or similar)", hi),
		notes: "engine-compatible move; plan replication cutover, parameter groups, and backups",
	},
	"aws_dynamodb_table": {
		gcp:   m(dc, "Firestore or Bigtable", hi),
		azure: m(dc, "Cosmos DB", hi),
		k8s:   m(dc, "ScyllaDB Alternator or Cassandra operator", hi),
		notes: "DynamoDB key design, streams, and capacity modes need a data-model redesign",
	},
	"aws_sqs_queue": {
		gcp:   m(me, "Pub/Sub subscription", md),
		azure: m(me, "Service Bus queue", md),
		k8s:   m(me, "RabbitMQ or NATS JetStream", md),
		notes: "queue semantics differ (visibility timeout, FIFO, DLQ); verify consumers",
	},
	"aws_sns_topic": {
		gcp:   m(me, "Pub/Sub topic", lo),
		azure: m(me, "Service Bus topic or Event Grid", md),
		k8s:   m(me, "NATS or Knative Eventing broker", md),
		notes: "fan-out topics map well; re-create subscriptions and filter policies",
	},
	"aws_sns_topic_subscription": {
		gcp:   m(me, "Pub/Sub subscription", lo),
		azure: m(me, "Service Bus subscription", lo),
		k8s:   m(me, "NATS or Knative trigger", md),
		notes: "subscriptions follow their topic; re-create filter policies",
	},
	"aws_lambda_function": {
		gcp:   m(me, "Cloud Run function", md),
		azure: m(me, "Azure Functions app", md),
		k8s:   m(me, "Knative Service", md),
		notes: "handler code ports; event sources, IAM, and runtime limits need rework",
	},
	"aws_iam_role": {
		gcp:   m(dc, "service account + IAM bindings", hi),
		azure: m(dc, "managed identity + role assignments", hi),
		k8s:   m(dc, "ServiceAccount + RBAC Role (plus workload identity)", hi),
		notes: "IAM models differ fundamentally; re-derive least privilege per workload",
	},
	"aws_iam_policy": {
		gcp:   m(dc, "custom IAM role", hi),
		azure: m(dc, "custom role definition", hi),
		k8s:   m(dc, "RBAC Role / ClusterRole", hi),
		notes: "policy documents do not translate; rewrite against target permissions",
	},
	"aws_iam_instance_profile": {
		gcp:   m(dc, "VM-attached service account", md),
		azure: m(dc, "VM managed identity", md),
		k8s:   m(dc, "pod ServiceAccount with workload identity", md),
		notes: "instance credentials become an attached identity on the target",
	},
	"aws_iam_user": {
		gcp:   m(dc, "Cloud Identity user or service account key", md),
		azure: m(dc, "Entra ID user or service principal", md),
		k8s:   m(dc, "external OIDC identity", md),
		notes: "long-lived IAM users should become federated identities",
	},
	"aws_secretsmanager_secret": {
		gcp:   m(me, "Secret Manager secret", lo),
		azure: m(me, "Key Vault secret", lo),
		k8s:   m(me, "External Secrets + Vault or Secret", md),
		notes: "secret values migrate; rotation Lambdas need a target rotation mechanism",
	},
	"aws_ssm_parameter": {
		gcp:   m(me, "Secret Manager secret or runtime config", lo),
		azure: m(me, "App Configuration key or Key Vault secret", lo),
		k8s:   m(me, "ConfigMap or Secret", lo),
		notes: "parameters are simple key/value; update consumers' lookup paths",
	},
	"aws_route53_hosted_zone": {
		gcp:   m(pt, "Cloud DNS managed zone", lo),
		azure: m(pt, "Azure DNS zone", lo),
		k8s:   m(me, "ExternalDNS against a managed DNS provider", md),
		notes: "zones export as standard records; alias records need target equivalents",
	},
	"aws_route53_record": {
		gcp:   m(pt, "Cloud DNS record set", lo),
		azure: m(pt, "Azure DNS record set", lo),
		k8s:   m(me, "ExternalDNS-managed record", lo),
		notes: "standard records move as is; alias records need explicit targets",
	},
	"aws_elbv2_load_balancer": {
		gcp:   m(me, "Cloud Load Balancing (HTTP(S) or network)", md),
		azure: m(me, "Application Gateway or Azure Load Balancer", md),
		k8s:   m(pt, "Ingress / Gateway API + Service type LoadBalancer", md),
		notes: "listeners, rules, and target groups re-express as target LB config",
	},
	"aws_elb_load_balancer": {
		gcp:   m(me, "Cloud Load Balancing (network)", md),
		azure: m(me, "Azure Load Balancer", md),
		k8s:   m(pt, "Service type LoadBalancer", md),
		notes: "classic ELB: migrate straight to the target L4/L7 balancer",
	},
	"aws_ecr_repository": {
		gcp:   m(pt, "Artifact Registry repository", lo),
		azure: m(pt, "Azure Container Registry", lo),
		k8s:   m(pt, "OCI registry (Harbor or cloud registry)", lo),
		notes: "OCI images copy across registries; update image references and pull auth",
	},
	"aws_eks_cluster": {
		gcp:   m(pt, "GKE cluster", md),
		azure: m(pt, "AKS cluster", md),
		k8s:   m(pt, "conformant Kubernetes cluster", md),
		notes: "workload manifests port; IRSA, storage classes, and LB annotations need rework",
	},
	"aws_eks_nodegroup": {
		gcp:   m(pt, "GKE node pool", lo),
		azure: m(pt, "AKS node pool", lo),
		k8s:   m(pt, "cluster node pool", lo),
		notes: "node pools re-create on the target cluster",
	},
	"aws_ecs_cluster": {
		gcp:   m(me, "GKE Autopilot or Cloud Run", md),
		azure: m(me, "AKS or Container Apps environment", md),
		k8s:   m(me, "Kubernetes namespace", md),
		notes: "ECS clusters become a runtime boundary on the target",
	},
	"aws_ecs_service": {
		gcp:   m(me, "Cloud Run service or GKE Deployment", md),
		azure: m(me, "Container Apps app or AKS Deployment", md),
		k8s:   m(pt, "Deployment + Service", md),
		notes: "translate task definitions to the target container spec",
	},
	"aws_ecs_task_definition": {
		gcp:   m(me, "Cloud Run revision spec", md),
		azure: m(me, "Container Apps revision template", md),
		k8s:   m(pt, "Pod template", lo),
		notes: "container definitions map; IAM task roles and log drivers need rework",
	},
	"aws_ec2_security_group": {
		gcp:   m(me, "VPC firewall rules", md),
		azure: m(me, "network security group", md),
		k8s:   m(me, "NetworkPolicy", md),
		notes: "stateful SG references by group ID need tag- or label-based rules",
	},
	"aws_security_group": {
		gcp:   m(me, "VPC firewall rules", md),
		azure: m(me, "network security group", md),
		k8s:   m(me, "NetworkPolicy", md),
		notes: "stateful SG references by group ID need tag- or label-based rules",
	},
	"aws_eventbridge_rule": {
		gcp:   m(me, "Eventarc trigger or Cloud Scheduler job", md),
		azure: m(me, "Event Grid subscription or Logic App trigger", md),
		k8s:   m(me, "CronJob or Knative trigger", md),
		notes: "event patterns need rewriting against target event schemas",
	},
	"aws_eventbridge_event_bus": {
		gcp:   m(dc, "Eventarc channel", hi),
		azure: m(dc, "Event Grid topic", hi),
		k8s:   m(dc, "Knative Eventing broker", hi),
		notes: "AWS-native event sources have no target emitter; redesign producers",
	},
	"aws_kms_key": {
		gcp:   m(me, "Cloud KMS key", md),
		azure: m(me, "Key Vault key", md),
		k8s:   m(me, "Vault transit or cloud KMS via CSI", md),
		notes: "keys cannot be exported; re-encrypt data under target keys",
	},
	"aws_cloudfront_distribution": {
		gcp:   m(me, "Cloud CDN + external HTTP(S) LB", md),
		azure: m(me, "Azure Front Door", md),
		k8s:   m(me, "external CDN in front of Ingress", md),
		notes: "behaviors, origins, and edge functions need re-expression",
	},
	"aws_acm_certificate": {
		gcp:   m(pt, "Certificate Manager certificate", lo),
		azure: m(pt, "Key Vault certificate", lo),
		k8s:   m(pt, "cert-manager Certificate", lo),
		notes: "re-issue managed certificates on the target; DNS validation re-runs",
	},
	"aws_stepfunctions_state_machine": {
		gcp:   m(dc, "Workflows", hi),
		azure: m(dc, "Logic Apps or Durable Functions", hi),
		k8s:   m(dc, "Argo Workflows or Temporal", hi),
		notes: "Amazon States Language and service integrations require rewriting",
	},
	"aws_kinesis_data_stream": {
		gcp:   m(me, "Pub/Sub or Dataflow", md),
		azure: m(me, "Event Hubs", md),
		k8s:   m(me, "Kafka (Strimzi)", md),
		notes: "shard semantics and consumer checkpointing differ",
	},
	"aws_opensearch_domain": {
		gcp:   m(me, "Elastic Cloud on GCP", md),
		azure: m(me, "Elastic on Azure", md),
		k8s:   m(pt, "OpenSearch operator", md),
		notes: "snapshot and restore indices into the target cluster",
	},
	"aws_apigateway_rest_api": {
		gcp:   m(me, "API Gateway or Apigee", md),
		azure: m(me, "API Management", md),
		k8s:   m(me, "Gateway API with an API gateway controller", md),
		notes: "integrations and authorizers need re-expression",
	},
	"aws_apigatewayv2_api": {
		gcp:   m(me, "API Gateway or Apigee", md),
		azure: m(me, "API Management", md),
		k8s:   m(me, "Gateway API with an API gateway controller", md),
		notes: "routes, integrations, and authorizers need re-expression",
	},
	"aws_cognito_user_pool": {
		gcp:   m(dc, "Identity Platform", hi),
		azure: m(dc, "Entra External ID", hi),
		k8s:   m(dc, "Keycloak", hi),
		notes: "user migration and hosted UI/trigger Lambdas require redesign",
	},
	"cloudflare_dns_record": {
		gcp:   m(pt, "Cloudflare DNS record (provider-neutral; keep as is)", lo),
		azure: m(pt, "Cloudflare DNS record (provider-neutral; keep as is)", lo),
		k8s:   m(pt, "Cloudflare DNS record via ExternalDNS", lo),
		notes: "Cloudflare is provider-neutral; repoint record targets at the new origins",
	},
	"cloudflare_zone": {
		gcp:   m(pt, "Cloudflare zone (keep as is)", lo),
		azure: m(pt, "Cloudflare zone (keep as is)", lo),
		k8s:   m(pt, "Cloudflare zone (keep as is)", lo),
		notes: "zones stay on Cloudflare; only origins move",
	},
	"cloudflare_workers_script": {
		gcp:   m(pt, "Cloudflare Worker (keep as is)", lo),
		azure: m(pt, "Cloudflare Worker (keep as is)", lo),
		k8s:   m(pt, "Cloudflare Worker (keep as is)", lo),
		notes: "edge code stays on Cloudflare; update origin bindings",
	},
	"cloudflare_zero_trust_tunnel": {
		gcp:   m(pt, "Cloudflare Tunnel (re-home cloudflared)", lo),
		azure: m(pt, "Cloudflare Tunnel (re-home cloudflared)", lo),
		k8s:   m(pt, "cloudflared Deployment", lo),
		notes: "run cloudflared next to the migrated origins",
	},
}
