// api/eshuServiceCloud.ts
// Builds the "cloud resources & endpoints" rows for the service drawer from
// the story + context cloud_resources / uncorrelated_cloud_resources and
// hostnames / entrypoints lists. Correlated rows are confirmed attachments;
// uncorrelated rows stay labelled as candidates and never shadow a confirmed
// row for the same resource.

import type {
  CloudResourceRecord,
  ContextResponse,
  EntrypointRecord,
  HostnameRecord,
  StoryResponse,
  UncorrelatedCloudResourceRecord,
} from "./eshuServiceContext";
import { asList, text } from "./eshuServiceContext";

export interface ServiceCloudResource {
  readonly id: string;
  readonly name: string;
  readonly provider: string;
  readonly resourceType: string;
  readonly region: string;
  readonly accountId: string;
  readonly environment: string;
  readonly correlated: boolean;
  readonly basis: string;
}

export interface ServiceEndpoint {
  readonly target: string;
  readonly kind: string;
  readonly environment: string;
  readonly visibility: string;
  readonly filePath: string;
}

type CloudInput = Pick<
  ContextResponse,
  "cloud_resources" | "uncorrelated_cloud_resources" | "uncorrelated_cloud_resources_truncated"
>;
type EndpointInput = Pick<ContextResponse, "hostnames" | "entrypoints">;

function firstText(...values: readonly unknown[]): string {
  for (const value of values) {
    const trimmed = text(value);
    if (trimmed) return trimmed;
  }
  return "";
}

interface CloudCandidate {
  readonly resource: ServiceCloudResource;
  readonly arn: string;
  readonly rawId: string;
}

function cloudCandidate(
  row: CloudResourceRecord | UncorrelatedCloudResourceRecord | null | undefined,
  correlated: boolean,
): CloudCandidate[] {
  if (!row || typeof row !== "object") return [];
  const id = text(row.id);
  const arn = text(row.arn);
  const resourceId = text(row.resource_id);
  const name = firstText(row.name, resourceId, arn, id);
  if (!name) return [];
  const resourceService = "resource_service" in row ? text(row.resource_service) : "";
  const basis = correlated
    ? text((row as CloudResourceRecord).relationship_basis)
    : firstText(
        (row as UncorrelatedCloudResourceRecord).candidate_status,
        (row as UncorrelatedCloudResourceRecord).missing_relationship,
      );
  return [
    {
      arn,
      rawId: id,
      resource: {
        id: firstText(id, arn, resourceId, name),
        name,
        provider: text(row.provider),
        resourceType: firstText(row.resource_type, row.kind, resourceService),
        region: text(row.region),
        accountId: text(row.account_id),
        environment: text(row.environment),
        correlated,
        basis,
      },
    },
  ];
}

function compositeKey(resource: ServiceCloudResource): string {
  return [
    resource.provider,
    resource.resourceType,
    resource.name,
    resource.region,
    resource.accountId,
  ]
    .join("\u0000")
    .toLowerCase();
}

export function serviceCloudResourceKey(resource: ServiceCloudResource): string {
  return [
    resource.id,
    resource.provider,
    resource.resourceType,
    resource.environment,
    resource.region,
    resource.accountId,
    resource.name,
    resource.correlated ? "correlated" : "uncorrelated",
  ].join("\u0000");
}

function compareCloud(a: ServiceCloudResource, b: ServiceCloudResource): number {
  if (a.correlated !== b.correlated) return a.correlated ? -1 : 1;
  return (
    a.provider.localeCompare(b.provider) ||
    a.resourceType.localeCompare(b.resourceType) ||
    a.environment.localeCompare(b.environment) ||
    a.name.localeCompare(b.name) ||
    a.id.localeCompare(b.id)
  );
}

/**
 * Unions correlated and uncorrelated cloud resources from context and story.
 * A resource seen as correlated wins over the same resource (by id, arn, or
 * provider+type+name+region+account) seen as an uncorrelated candidate.
 */
export function buildCloudResources(
  ctx: CloudInput,
  story: Pick<
    StoryResponse,
    "cloud_resources" | "uncorrelated_cloud_resources" | "uncorrelated_cloud_resources_truncated"
  >,
): readonly ServiceCloudResource[] {
  const correlated = [
    ...asList<CloudResourceRecord>(ctx.cloud_resources).flatMap((row) => cloudCandidate(row, true)),
    ...asList<CloudResourceRecord>(story.cloud_resources).flatMap((row) =>
      cloudCandidate(row, true),
    ),
  ];
  const uncorrelated = [
    ...asList<UncorrelatedCloudResourceRecord>(ctx.uncorrelated_cloud_resources).flatMap((row) =>
      cloudCandidate(row, false),
    ),
    ...asList<UncorrelatedCloudResourceRecord>(story.uncorrelated_cloud_resources).flatMap((row) =>
      cloudCandidate(row, false),
    ),
  ];
  const seenIds = new Set<string>();
  const seenArns = new Set<string>();
  const seenComposites = new Set<string>();
  const seenNoIdComposites = new Set<string>();
  const seenRenderKeys = new Set<string>();
  const kept: ServiceCloudResource[] = [];
  for (const candidate of [...correlated, ...uncorrelated]) {
    const { resource, arn, rawId } = candidate;
    const composite = compositeKey(resource);
    const hasCompositeDetail = Boolean(
      resource.provider || resource.resourceType || resource.region || resource.accountId,
    );
    const idKey = rawId.toLowerCase();
    const arnKey = arn.toLowerCase();
    const renderKey = serviceCloudResourceKey(resource).toLowerCase();
    const compositeCollision =
      hasCompositeDetail &&
      seenComposites.has(composite) &&
      (!idKey || seenNoIdComposites.has(composite));
    if (
      (idKey && seenIds.has(idKey)) ||
      (arnKey && seenArns.has(arnKey)) ||
      compositeCollision ||
      seenRenderKeys.has(renderKey)
    ) {
      continue;
    }
    if (idKey) seenIds.add(idKey);
    if (arnKey) seenArns.add(arnKey);
    if (hasCompositeDetail) {
      seenComposites.add(composite);
      if (!idKey) seenNoIdComposites.add(composite);
    }
    seenRenderKeys.add(renderKey);
    kept.push(resource);
  }
  return kept.sort(compareCloud);
}

/** True when either read reported that uncorrelated candidate discovery was truncated. */
export function cloudResourcesTruncated(
  ctx: Pick<ContextResponse, "uncorrelated_cloud_resources_truncated">,
  story: Pick<StoryResponse, "uncorrelated_cloud_resources_truncated">,
): boolean {
  return (
    ctx.uncorrelated_cloud_resources_truncated === true ||
    story.uncorrelated_cloud_resources_truncated === true
  );
}

function fromEntrypoint(row: EntrypointRecord | null | undefined): ServiceEndpoint[] {
  if (!row || typeof row !== "object") return [];
  const target = text(row.target);
  if (!target) return [];
  return [
    {
      target,
      kind: text(row.type) || "entrypoint",
      environment: text(row.environment),
      visibility: text(row.visibility),
      filePath: text(row.relative_path),
    },
  ];
}

function fromHostname(row: HostnameRecord | null | undefined): ServiceEndpoint[] {
  if (!row || typeof row !== "object") return [];
  const target = text(row.hostname);
  if (!target) return [];
  return [
    {
      target,
      kind: "hostname",
      environment: text(row.environment),
      visibility: "",
      filePath: text(row.relative_path),
    },
  ];
}

export function serviceEndpointKey(endpoint: ServiceEndpoint): string {
  return [
    endpoint.target,
    endpoint.environment,
    endpoint.kind,
    endpoint.visibility,
    endpoint.filePath,
  ].join("\u0000");
}

function endpointIdentity(endpoint: ServiceEndpoint): string {
  return [endpoint.target.toLowerCase(), endpoint.environment.toLowerCase()].join("\u0000");
}

function visibilityRank(endpoint: ServiceEndpoint): number {
  const visibility = endpoint.visibility.toLowerCase();
  if (visibility === "public") return 0;
  if (visibility === "internal") return 1;
  return 2;
}

function compareEndpoints(a: ServiceEndpoint, b: ServiceEndpoint): number {
  const aNamed = a.environment ? 0 : 1;
  const bNamed = b.environment ? 0 : 1;
  return (
    aNamed - bNamed ||
    visibilityRank(a) - visibilityRank(b) ||
    a.environment.localeCompare(b.environment) ||
    a.target.localeCompare(b.target) ||
    a.kind.localeCompare(b.kind)
  );
}

function isGenericEndpointKind(kind: string): boolean {
  const lower = kind.toLowerCase();
  return lower === "" || lower === "hostname" || lower === "entrypoint";
}

function mergeEndpoint(existing: ServiceEndpoint, incoming: ServiceEndpoint): ServiceEndpoint {
  return {
    ...existing,
    kind: !isGenericEndpointKind(existing.kind)
      ? existing.kind
      : !isGenericEndpointKind(incoming.kind)
        ? incoming.kind
        : existing.kind || incoming.kind,
    visibility: existing.visibility || incoming.visibility,
    filePath: existing.filePath || incoming.filePath,
  };
}

/**
 * Unions entrypoints and hostnames from context and story. Duplicates matching
 * on target + environment merge missing visibility, specific kind, and file
 * path so a bare record never hides a richer sibling's metadata.
 */
export function buildEndpoints(
  ctx: EndpointInput,
  story: Pick<StoryResponse, "hostnames" | "entrypoints">,
): readonly ServiceEndpoint[] {
  const entrypoints = [
    ...asList<EntrypointRecord>(ctx.entrypoints).flatMap(fromEntrypoint),
    ...asList<EntrypointRecord>(story.entrypoints).flatMap(fromEntrypoint),
  ];
  const hostnames = [
    ...asList<HostnameRecord>(ctx.hostnames).flatMap(fromHostname),
    ...asList<HostnameRecord>(story.hostnames).flatMap(fromHostname),
  ];
  const byIdentity = new Map<string, ServiceEndpoint>();
  for (const endpoint of [...entrypoints, ...hostnames]) {
    const identity = endpointIdentity(endpoint);
    const existing = byIdentity.get(identity);
    byIdentity.set(identity, existing ? mergeEndpoint(existing, endpoint) : endpoint);
  }
  return [...byIdentity.values()].sort(compareEndpoints);
}
