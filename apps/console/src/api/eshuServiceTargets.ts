// api/eshuServiceTargets.ts
// Builds the "where is it deployed" rows for the service drawer from the
// context's runtime instances and (as a last resort) the story's deployment
// lanes. Pure functions; nothing here fabricates pairings the API did not
// report.

import type {
  ContextResponse,
  DeploymentLane,
  InstanceRecord,
  PlatformRecord,
  StoryResponse,
} from "./eshuServiceContext";
import { asList, humanizeProvenanceList, text, uniqueStrings } from "./eshuServiceContext";

export interface DeployedTarget {
  /** runtime = observed instance, lane = story lane fallback. */
  readonly basis: "runtime" | "lane";
  readonly environments: readonly string[];
  readonly platformKinds: readonly string[];
  readonly platformNames: readonly string[];
  readonly provenance: readonly string[];
}

function runtimeTarget(
  environment: string,
  provenance: readonly string[],
  platform: PlatformRecord | undefined,
): DeployedTarget {
  const kind = text(platform?.platform_kind);
  const name = text(platform?.platform_name);
  return {
    basis: "runtime",
    environments: environment ? [environment] : [],
    platformKinds: kind ? [kind] : [],
    platformNames: name ? [name] : [],
    provenance,
  };
}

function instanceTargets(instance: InstanceRecord | null | undefined): DeployedTarget[] {
  if (!instance || typeof instance !== "object") return [];
  const environment = text(instance.environment);
  const provenance = humanizeProvenanceList(asList(instance.materialization_provenance));
  const platforms = asList<PlatformRecord>(instance.platforms).filter(
    (platform) => platform && typeof platform === "object",
  );
  if (platforms.length > 0) {
    return platforms.map((platform) => runtimeTarget(environment, provenance, platform));
  }
  if (text(instance.platform_name) || text(instance.platform_kind)) {
    return [
      runtimeTarget(environment, provenance, {
        platform_name: instance.platform_name,
        platform_kind: instance.platform_kind,
      }),
    ];
  }
  return environment ? [runtimeTarget(environment, provenance, undefined)] : [];
}

/**
 * Story lanes report environments, platform kinds, and platform names as
 * independent sets rather than paired rows, so each lane becomes a single row
 * preserving those sets without fabricating cross-product pairings.
 */
function laneTarget(lane: DeploymentLane | null | undefined): DeployedTarget[] {
  if (!lane || typeof lane !== "object") return [];
  const environments = uniqueStrings(asList(lane.environments));
  const platformKinds = uniqueStrings(asList(lane.platform_kinds));
  const platformNames = uniqueStrings(asList(lane.runtime_platforms));
  const provenance = humanizeProvenanceList([text(lane.lane_type)]);
  if (environments.length === 0 && platformKinds.length === 0 && platformNames.length === 0) {
    return [];
  }
  return [{ basis: "lane", environments, platformKinds, platformNames, provenance }];
}

export function deployedTargetKey(target: DeployedTarget): string {
  return [
    target.basis,
    target.environments.join(","),
    target.platformKinds.join(","),
    target.platformNames.join(","),
  ]
    .join("\u0000")
    .toLowerCase();
}

function merge(existing: DeployedTarget, incoming: DeployedTarget): DeployedTarget {
  return {
    ...existing,
    provenance: uniqueStrings([...existing.provenance, ...incoming.provenance]),
  };
}

function compareTargets(a: DeployedTarget, b: DeployedTarget): number {
  const envA = a.environments.join(",");
  const envB = b.environments.join(",");
  // Blank environments sort last so named environments lead.
  if (!envA !== !envB) return envA ? -1 : 1;
  return (
    envA.localeCompare(envB) ||
    a.platformKinds.join(",").localeCompare(b.platformKinds.join(",")) ||
    a.platformNames.join(",").localeCompare(b.platformNames.join(","))
  );
}

/**
 * Combines runtime instances into deduplicated, stably ordered deployment
 * targets. Story deployment lanes are used only when the context reports no
 * runtime instances.
 */
export function buildDeployedTargets(
  ctx: Pick<ContextResponse, "instances">,
  story: Pick<StoryResponse, "deployment_lanes">,
): readonly DeployedTarget[] {
  const instances = asList<InstanceRecord>(ctx.instances);
  const candidates: DeployedTarget[] =
    instances.length > 0
      ? instances.flatMap(instanceTargets)
      : asList<DeploymentLane>(story.deployment_lanes).flatMap(laneTarget);
  const byKey = new Map<string, DeployedTarget>();
  for (const candidate of candidates) {
    const key = deployedTargetKey(candidate);
    const existing = byKey.get(key);
    byKey.set(key, existing ? merge(existing, candidate) : candidate);
  }
  return [...byKey.values()].sort(compareTargets);
}

/** Unions the environment lists from the story, the context, and the targets. */
export function collectEnvironments(
  overview: readonly string[] | undefined,
  context: readonly string[] | undefined,
  targets: readonly Pick<DeployedTarget, "environments">[],
): string[] {
  return uniqueStrings([
    ...asList(overview),
    ...asList(context),
    ...targets.flatMap((target) => target.environments),
  ]);
}
