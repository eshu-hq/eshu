# AWS Collector Security And Config

Use this page for AWS collector credentials, target scopes, IAM guardrails, and
redaction. The overview lives in [AWS Cloud Collector](collector-aws-cloud.md).

## Required Configuration (Satellite Activation)

The extracted satellite (`eshu-hq/eshu-collector-aws-cloud`) resolves
credentials, target scopes, and redaction through its activation config (see
the satellite repo's `config.example.yaml`), not through in-tree process
environment. It collects with ambient workload credentials only (IRSA,
container, or instance role); no credential key exists in config.

| Setting | Purpose |
| --- | --- |
| Satellite redaction key | Required when any target scope enables Batch, CloudWatch, CodeBuild, Cognito, ECS, Lambda, Security Hub, Organizations, or IAM Identity Center (`ssoadmin`). Batch job-definition container environment values can carry secrets and are redacted before persistence; CloudWatch alarm metric dimension values can be customer-tag-named and are redacted before persistence; CodeBuild environment-variable PLAINTEXT values may carry secrets and are redacted before persistence (name and type only); Cognito redacts identity-pool developer provider names and group descriptions; Identity Center principal display names are redacted before persistence. |

Claim polling, lease TTL, and heartbeat are satellite activation settings
(heartbeat must stay below the lease TTL).

## Target Scopes

Each scope must name:

- a 12-digit `account_id`
- concrete `allowed_regions`
- concrete `allowed_services`
- one credential mode

Wildcard regions and services are rejected. `allowed_services` must name a
supported scanner from [AWS Collector Scanner Coverage](collector-aws-cloud-scanners.md).
`max_concurrent_claims=0` or unset means one active claim per account; positive
values raise the collector-side per-account limit.

### Activation `host.scope.id` Grammar And Service Slices

Each active claiming AWS activation declares a `host.scope.id` matching one of
two forms:

- single-activation regional scope: `aws:<12-digit-account>:<region>`
- service-sliced activation scope: `aws:<12-digit-account>:<region>:<slice>`,
  where `<slice>` matches `[a-z0-9-]+`

The workflow coordinator validates these scope IDs fail-closed at startup:

- Any `aws:`-prefixed `host.scope.id` that does not match the 3-part regional
  or 4-part service-slice grammar (wrong segment count, non-12-digit account
  ID, or invalid region/slice characters) fails startup.
- Any duplicate `host.scope.id` shared by two active claiming activations fails
  startup so sibling activations cannot supersede each other's generations.
- When splitting one account and region across multiple sibling AWS
  activations, assign each activation a distinct 4-part
  `aws:<12-digit-account>:<region>:<slice>` scope ID and disjoint
  `allowed_services` lists so each slice owns an isolated generation lifecycle
  without overwriting sibling facts.

The cloud security finding pass also reads the slice. `guardduty`,
`securityhub`, `inspector2` (or `inspector`), `config`, `health`,
`trustedadvisor`, and `organizations` (or `org`) dedicate a scope to that one
service. Any other label, such as `core`, marks a multi-service shard, which
retracts vanished findings the way a regional scope does.

A multi-service shard such as `aws:<account>:<region>:security` retracts and
prunes only what its own scope ID wrote, never a sibling shard's findings. A
service you remove from the shard's `allowed_services` retracts on the shard's
next pass that retracts findings. Two cases keep a silent service's findings, on
a regional scope too: a generation whose only security evidence is not about
findings, such as Trusted Advisor checks or an Organizations account, and a
generation with no security evidence at all, which schedules no pass.

A dedicated slice may collect only its own service. The coordinator fails
startup when an active AWS activation's slice names one of those services and
any `target_scopes[].allowed_services` entry names another, or when
`target_scopes` is missing or unreadable. For example,
`:guardduty` with `[guardduty, inspector2]` is refused. Limit the list to the
slice's service, or rename the slice to a label such as `core`. If findings for
another service reach a dedicated scope anyway, the graph and the Postgres
finding store retract the same source services and keep the rest.

## Credential Modes

| Mode | Required | Rejected |
| --- | --- | --- |
| `central_assume_role` | `role_arn`, `external_id`; role ARN account must match `account_id` | static access keys |
| `local_workload_identity` | local AWS SDK chain | `role_arn`, `external_id`, static access keys |

Static access-key fields are rejected during configuration parsing.

## IAM And Redaction

Keep permissions read-only and service-scoped. Grant only metadata `List*`,
`Describe*`, and safe `Get*` calls required by enabled scanners. Do not grant
mutation APIs or data-plane reads for secret values, SSM parameter values, SQS
messages, DynamoDB items, log events, API execution payloads, S3 object
contents, database contents, Lambda packages, GuardDuty finding bodies,
GuardDuty filter criteria, GuardDuty threat intel/IP list contents, WAFv2 IP
set address lists, WAFv2 regex pattern bodies, WAFv2 rule `Statement` bodies,
Network Firewall rule group rule sources (Suricata signature bodies),
Inspector v2 code snippets or SBOM exports, Inspector v2 filter criteria, or
Inspector v2 CIS scan results.

CloudWatch, CodeBuild, ECS, Lambda, Security Hub, Organizations, and IAM
Identity Center (`ssoadmin`) scans require the satellite redaction key before
startup because sensitive-derived fields are redacted before persistence. The
key produces deterministic HMAC markers; it is not stored in facts. Security Hub
action target descriptions and Organizations account email/name values pass
through the shared redaction helper, CloudWatch alarm metric dimension values
whose names look like customer tags pass through the same helper, CodeBuild
environment-variable PLAINTEXT values pass through the same helper, and Identity
Center principal display names resolved from the identity store pass through the
same helper.

IAM Identity Center permission set inline policy bodies
(`GetInlinePolicyForPermissionSet`), permissions boundary bodies
(`GetPermissionsBoundaryForPermissionSet`), customer-managed policy bodies, and
application access-scope attributes (`GetApplicationAccessScope`,
`ListApplicationAccessScopes`) are not read or persisted. Do not grant Identity
Center mutation APIs to the collector role: `CreatePermissionSet`,
`UpdatePermissionSet`, `DeletePermissionSet`, `PutInlinePolicyToPermissionSet`,
`DeleteInlinePolicyFromPermissionSet`, `PutPermissionsBoundaryToPermissionSet`,
`DeletePermissionsBoundaryFromPermissionSet`, `AttachManagedPolicyToPermissionSet`,
`DetachManagedPolicyFromPermissionSet`,
`AttachCustomerManagedPolicyReferenceToPermissionSet`,
`DetachCustomerManagedPolicyReferenceFromPermissionSet`,
`CreateAccountAssignment`, `DeleteAccountAssignment`, `CreateApplication`,
`UpdateApplication`, `DeleteApplication`, or `ProvisionPermissionSet`.

Security Hub finding bodies and insight filters are not persisted. Finding
aggregate counts grouped by severity, standard, control, compliance status, and
workflow status are in scope. Finding resource identifiers, resource details,
remediation text, product fields, user-defined fields, note text, network
details, and process details are out of scope.

Do not grant Security Hub mutation APIs to the collector role:
`BatchUpdateFindings`, `BatchImportFindings`, `CreateInsight`, `DeleteInsight`,
`UpdateInsight`, `EnableSecurityHub`, `DisableSecurityHub`, `EnableStandards`,
`DisableStandards`, `CreateActionTarget`, `DeleteActionTarget`,
`UpdateActionTarget`, `BatchEnableStandards`, or `BatchDisableStandards`.

Organizations scopes must run with management-account or delegated-administrator
credentials and `allowed_regions=["us-east-1"]`. Non-org-aware credentials emit
bounded org-access-skipped warning/status/metric evidence instead of partial
organization facts.

WAFv2 IP set address lists, regex pattern set bodies, and rule `Statement`
bodies are not persisted. The scanner persists the IP set address count and IP
version, the regex pattern count, web ACL and rule group rule counts, managed
rule set references (vendor and name), and reference ARNs only. IP set
addresses, regex detection bodies, and `Statement` search strings
(`AndStatement`/`OrStatement`/`NotStatement`/`ByteMatchStatement`) reveal threat
hypotheses and are out of scope. Do not grant WAFv2 mutation APIs to the
collector role: `CreateWebACL`, `UpdateWebACL`, `DeleteWebACL`,
`AssociateWebACL`, `DisassociateWebACL`, `Create`/`Update`/`Delete` for rule
groups, IP sets, and regex pattern sets, `PutLoggingConfiguration`,
`PutManagedRuleSetVersions`, `PutPermissionPolicy`, `TagResource`, or
`UntagResource`. WAF Classic (v1) is out of scope by construction: the scanner
imports only the WAFv2 SDK, which cannot surface `waf` or `waf-regional` v1
resources. A reflection test over the SDK adapter's API interface fails the
build path if a mutation or data-plane method is added.

Network Firewall rule group rule sources are not persisted. The rule source
holds Suricata signature bodies and stateless rule definitions, which are
threat-detection intelligence. The scanner reads rule group metadata through
`DescribeRuleGroupMetadata`, which returns only the rule group type
(`STATEFUL`/`STATELESS`), configured capacity, and identity; it never calls
`DescribeRuleGroup`, whose output carries the rule source. Firewall policy facts
carry the AWS-defined default-action names (for example `aws:forward_to_sfe`,
`aws:drop_strict`), consumed rule capacity, and rule group / TLS inspection
configuration reference ARNs only, never the full policy rule body. TLS
inspection configuration facts carry identity, status, and association count
only, never certificate bodies or TLS scope rule bodies. Firewall facts carry
identity, VPC id, subnet mapping ids, protection flags, and readiness status.
Do not grant Network Firewall mutation APIs to the collector role:
`CreateFirewall`, `DeleteFirewall`, `Update*` (delete protection, description,
encryption, policy/subnet/availability-zone change protection),
`AssociateFirewallPolicy`, `Associate`/`DisassociateSubnets`,
`Associate`/`DisassociateAvailabilityZones`, `Create`/`Update`/`Delete` for
firewall policies, rule groups, and TLS inspection configurations,
`PutResourcePolicy`, `UpdateLoggingConfiguration`, `TagResource`, or
`UntagResource`. A reflection test over the SDK adapter's API interface fails
the build path if a mutation method or `DescribeRuleGroup` is added, and a
struct reflection test fails if a scanner-owned type gains a rule-body field.

The Inspector v2 scanner needs four read APIs:
`inspector2:BatchGetAccountStatus` (account status and enabled scan features),
`inspector2:ListFindingAggregations` (account severity totals),
`inspector2:ListCoverage`, and `inspector2:ListFindings` (per-resource
vulnerability posture rows and bounded `cloud_security_finding` summaries). A
summary carries the CVE ID, package name, installed and fixed versions,
remediation, EPSS score, and affected resources, so treat these facts as
exploitation-surface data. The finding `Description`, vulnerable package
`FilePath`, exploit prose, and code snippets are never persisted. The scanner
reads no member accounts, findings filters, or CIS scan configurations or
results.

When the satellite stops its Inspector v2 vulnerability posture read early, the
extension host carries the unread posture rows forward from the previous
generation. See
[Cut Inspector2 posture reads](collector-aws-cloud.md#cut-inspector2-posture-reads).

Do not grant Inspector v2 mutation APIs to the collector role: `Enable`,
`Disable`, `EnableDelegatedAdminAccount`, `DisableDelegatedAdminAccount`,
`AssociateMember`, `DisassociateMember`, `CreateFilter`, `UpdateFilter`,
`DeleteFilter`, `CreateCisScanConfiguration`, `UpdateCisScanConfiguration`,
`DeleteCisScanConfiguration`, or `BatchUpdateMemberEc2DeepInspectionStatus`. Do
not grant `GetFilter`, `GetFindings`, `BatchGetFindingDetails`,
`BatchGetCodeSnippet`, `GetSbomExport`, `GetCisScanReport`, or
`GetCisScanResultDetails`.

OpenSearch is the collector's highest index/search-data exposure surface and is
metadata-only by construction. The scanner reaches the control plane through
`ListDomainNames`, `DescribeDomains`, `DescribePackages`,
`ListDomainsForPackage`, `ListTags`, `ListCollections`, `BatchGetCollection`,
`ListSecurityConfigs`, `ListVpcEndpoints`, and `BatchGetVpcEndpoint` only. It
never reaches the OpenSearch HTTP API (`_search`, `_msearch`, `_index`, `_doc`,
`_bulk`, and similar): that API is served by the domain HTTP endpoint, which the
scanner never constructs, and the SDK adapter interfaces carry no such method
and no `GetIndex` on either service. A reflection gate over the `domainAPI` and
`serverlessAPI` interfaces fails the build path if a mutation, inbound-connection
acceptance, index, search, or data method is added. Master user passwords are
never persisted: `DescribeDomains` does not return the password, and the
scanner-owned `Domain` type has no password-, secret-, token-, or
credential-shaped field, enforced by a struct-shape test. Domain endpoint
contents, the domain `Endpoints` map, the access policy body, custom package
bodies, and serverless saved-object bodies are out of scope; only IAM role ARNs
referenced by the access policy are resolved for relationship evidence and the
policy body itself is dropped. Do not grant OpenSearch mutation APIs to the
collector role: `CreateDomain`, `DeleteDomain`, `UpdateDomainConfig`,
`CreatePackage`, `DeletePackage`, `AssociatePackage`, `DissociatePackage`,
`AcceptInboundConnection`, `RejectInboundConnection`, `CreateCollection`,
`DeleteCollection`, `UpdateCollection`, `CreateSecurityConfig`,
`CreateVpcEndpoint`, or `DeleteVpcEndpoint`; do not grant `GetIndex` on either
service. OpenSearch does not require the satellite redaction key.

Do not persist credential material, bearer tokens, session tokens, presigned
query parameters, secret values, policy JSON payload bodies, queue messages, log
events, database rows, object contents, Lambda package contents, GuardDuty
finding bodies, GuardDuty filter criteria, GuardDuty list contents, Inspector v2
finding descriptions, package file paths, or code snippets, Inspector v2 filter
criteria, Inspector v2 CIS scan results, or raw AWS error payloads in facts or
metric labels.

## Helm Notes

Helm renders collector instances, instance selector, owner ID, Postgres env,
OTEL env, probes, metrics Service, optional `ServiceMonitor`, NetworkPolicy,
and PodDisruptionBudget.

Use `awsCloudCollector.serviceAccount.create=true` for IRSA so AWS permissions
do not attach to API, reducer, ingester, or other pods in the same release.

## Related Docs

- [AWS Cloud Collector](collector-aws-cloud.md)
- [AWS Collector Scanner Coverage](collector-aws-cloud-scanners.md)
- [Helm Collector And Webhook Values](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-collector-and-webhook-values.md)
- [Collector Environment](../reference/environment-collectors.md)
