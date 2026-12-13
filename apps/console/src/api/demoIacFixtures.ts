// api/demoIacFixtures.ts
// Wire-shaped Terraform/IaC demo rows (#12728) in the exact JSON field names
// the Go handlers emit: GET /api/v0/iac/resources rows (all five kinds) and
// the provider/module declaration rows behind GET /api/v0/terraform/providers
// and GET /api/v0/terraform/modules. demoTerraformCatalog.ts serves the
// catalog rows for demo mode; e2e/mockApiIac.ts serves all of them to the
// mocked browser suites. Every repository and host is a neutral sample.

type WireRow = Readonly<Record<string, unknown>>;

const UPDATED_AT = "2026-12-01T12:00:00Z";

function provider(
  repo: string,
  path: string,
  line: number,
  name: string,
  source: string,
  kind: string,
  raw: string,
  spec: string,
  version: readonly [number | null, number | null, number | null],
  extra: WireRow = {},
): WireRow {
  return {
    constraints: kind === "lockfile" || kind === "required_providers" ? raw : "",
    generation_id: `gen-${repo}`,
    hash_count: kind === "lockfile" ? 4 : 0,
    line_number: line,
    provider_name: name,
    provider_source: source,
    raw_version: raw,
    relative_path: path,
    repo_id: repo === "" ? "" : `repository:${repo}`,
    scope_id: repo === "" ? "scope-state-prod" : `scope-${repo}`,
    source_kind: kind,
    spec_kind: spec,
    updated_at: UPDATED_AT,
    version_major: version[0],
    version_minor: version[1],
    version_patch: version[2],
    ...extra,
  };
}

const AWS = "registry.terraform.io/hashicorp/aws";
const GOOGLE = "registry.terraform.io/hashicorp/google";
const RANDOM = "registry.terraform.io/hashicorp/random";

export const DEMO_TERRAFORM_PROVIDER_ROWS: readonly WireRow[] = [
  provider(
    "checkout-service",
    ".terraform.lock.hcl",
    3,
    "aws",
    AWS,
    "lockfile",
    "5.42.0",
    "exact",
    [5, 42, 0],
  ),
  provider(
    "checkout-service",
    "versions.tf",
    6,
    "aws",
    AWS,
    "required_providers",
    "~> 5.40",
    "range",
    [null, null, null],
  ),
  provider(
    "checkout-service",
    "providers.tf",
    1,
    "aws",
    AWS,
    "provider_block",
    "",
    "unresolved",
    [null, null, null],
    { provider_alias: "replica" },
  ),
  provider(
    "payments-api",
    ".terraform.lock.hcl",
    3,
    "aws",
    AWS,
    "lockfile",
    "4.67.0",
    "exact",
    [4, 67, 0],
  ),
  provider("payments-api", "versions.tf", 5, "aws", AWS, "required_providers", "4.67", "partial", [
    4,
    67,
    null,
  ]),
  provider(
    "payments-api",
    ".terraform.lock.hcl",
    14,
    "random",
    RANDOM,
    "lockfile",
    "3.6.0",
    "exact",
    [3, 6, 0],
  ),
  provider(
    "infra-config",
    ".terraform.lock.hcl",
    3,
    "google",
    GOOGLE,
    "lockfile",
    "6.8.0",
    "exact",
    [6, 8, 0],
  ),
  provider(
    "infra-config",
    "versions.tf",
    9,
    "google",
    GOOGLE,
    "required_providers",
    ">= 5.0, < 7.0",
    "range",
    [null, null, null],
  ),
  provider("", "", 0, "aws", AWS, "applied_state", "5.31.0", "exact", [5, 31, 0]),
];

function moduleRow(
  repo: string,
  path: string,
  line: number,
  name: string,
  source: string,
  normalized: string,
  kind: string,
  raw: string,
  spec: string,
  version: readonly [number | null, number | null, number | null],
  resolvedRepo = "",
): WireRow {
  return {
    generation_id: `gen-${repo}`,
    line_number: line,
    module_name: name,
    normalized_source: normalized,
    raw_version: raw,
    relative_path: path,
    repo_id: `repository:${repo}`,
    scope_id: `scope-${repo}`,
    source,
    source_kind: kind,
    spec_kind: spec,
    updated_at: UPDATED_AT,
    version_major: version[0],
    version_minor: version[1],
    version_patch: version[2],
    ...(resolvedRepo === "" ? {} : { resolved_repo_id: `repository:${resolvedRepo}` }),
  };
}

const VPC = "registry.terraform.io/sample/vpc/aws";
const NETWORK = "git.example.test/platform/terraform-modules//network";

export const DEMO_TERRAFORM_MODULE_ROWS: readonly WireRow[] = [
  moduleRow(
    "checkout-service",
    "network.tf",
    4,
    "vpc",
    "sample/vpc/aws",
    VPC,
    "registry",
    "5.1.2",
    "exact",
    [5, 1, 2],
  ),
  moduleRow(
    "payments-api",
    "network.tf",
    8,
    "vpc",
    "sample/vpc/aws",
    VPC,
    "registry",
    "~> 4.0",
    "range",
    [null, null, null],
  ),
  moduleRow(
    "infra-config",
    "main.tf",
    12,
    "vpc",
    "sample/vpc/aws",
    VPC,
    "registry",
    "4.2",
    "partial",
    [4, 2, null],
  ),
  moduleRow(
    "checkout-service",
    "edge.tf",
    2,
    "network",
    `git::https://${NETWORK}?ref=v2.3.0`,
    NETWORK,
    "git",
    "v2.3.0",
    "exact",
    [2, 3, 0],
    "platform-modules",
  ),
  moduleRow(
    "payments-api",
    "edge.tf",
    2,
    "network",
    `git::https://${NETWORK}?ref=v1.9.4`,
    NETWORK,
    "git",
    "v1.9.4",
    "exact",
    [1, 9, 4],
    "platform-modules",
  ),
  moduleRow(
    "checkout-service",
    "storage.tf",
    1,
    "assets",
    "./modules/storage",
    "./modules/storage",
    "local",
    "",
    "unresolved",
    [null, null, null],
  ),
];

function iacRow(
  kind: string,
  id: string,
  name: string,
  fields: WireRow,
  repo = "checkout-service",
): WireRow {
  return { id, kind, name, repo_id: `repository:${repo}`, ...fields };
}

export const DEMO_IAC_RESOURCE_ROWS: readonly WireRow[] = [
  iacRow("resource", "tf-demo-1", 'module."checkout".aws_iam_role.this', {
    line_number: 12,
    module: "checkout",
    provider: "aws",
    relative_path: "iam.tf",
    resource_category: "iam",
    resource_name: "this",
    resource_service: "aws.iam",
    type: "aws_iam_role",
  }),
  iacRow("resource", "tf-demo-2", "aws_s3_bucket.assets", {
    line_number: 8,
    provider: "aws",
    relative_path: "storage.tf",
    resource_category: "storage",
    resource_name: "assets",
    resource_service: "aws.s3",
    type: "aws_s3_bucket",
  }),
  iacRow(
    "resource",
    "tf-demo-3",
    "aws_lb.frontend",
    {
      line_number: 3,
      provider: "aws",
      relative_path: "edge.tf",
      resource_category: "network",
      resource_name: "frontend",
      resource_service: "aws.elb",
      type: "aws_lb",
    },
    "infra-config",
  ),
  iacRow("module", "tf-demo-mod-1", "vpc", {
    line_number: 4,
    relative_path: "network.tf",
    source: "sample/vpc/aws",
    version: "5.1.2",
  }),
  iacRow(
    "module",
    "tf-demo-mod-2",
    "network",
    {
      line_number: 2,
      relative_path: "edge.tf",
      source: `git::https://${NETWORK}?ref=v1.9.4`,
      version: "v1.9.4",
    },
    "payments-api",
  ),
  iacRow("data-source", "tf-demo-data-1", "data.aws_caller_identity.current", {
    line_number: 1,
    provider: "aws",
    relative_path: "data.tf",
    type: "aws_caller_identity",
  }),
  iacRow("state-resource", "tf-demo-state-1", "aws_s3_bucket.assets", {
    provider: "aws",
    relative_path: "",
    resource_name: "assets",
    type: "aws_s3_bucket",
  }),
  iacRow("backend", "tf-demo-backend-1", "s3", {
    line_number: 2,
    relative_path: "backend.tf",
    type: "s3",
  }),
];
