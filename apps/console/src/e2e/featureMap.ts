// Parser and parity check for specs/console-feature-map.v1.yaml.
//
// The map is YAML written in JSON syntax (plus full-line `#` comments), so it
// parses with JSON.parse and needs no YAML dependency. Unknown keys are errors:
// a typo must not silently drop an invariant.

import { matchPath, matchRoutes } from "react-router";

import { missingProductionRoutePaths, unknownRoutePaths } from "../appRoutePaths";

export type FeatureInteraction =
  // observe is the flow on a read-only surface: the target only has to be shown.
  | { readonly action: "click" | "observe"; readonly target: string; readonly purpose: string }
  | {
      readonly action: "fill" | "select";
      readonly target: string;
      readonly value: string;
      readonly purpose: string;
    };

export interface ConsoleFeature {
  readonly id: string;
  readonly name: string;
  readonly route: string;
  readonly entry: string;
  readonly catalog_workflow: string;
  readonly interactions: readonly FeatureInteraction[];
  readonly invariants: {
    readonly visible: readonly string[];
    readonly requests: readonly string[];
  };
  readonly capture: { readonly target: string; readonly artifact: string };
}

export interface ConsoleFeatureMap {
  readonly features: readonly ConsoleFeature[];
}

const requestPattern = /^(GET|POST|PUT|PATCH|DELETE) \/api\/v0\/[^\s?#]+$/;
const slugPattern = /^[a-z0-9]+(-[a-z0-9]+)*$/;

type JsonObject = Readonly<Record<string, unknown>>;

function fail(where: string, problem: string): never {
  throw new Error(`console feature map: ${where}: ${problem}`);
}

function objectWithKeys(value: unknown, where: string, keys: readonly string[]): JsonObject {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    fail(where, "expected an object");
  }
  const unknown = Object.keys(value).find((key) => !keys.includes(key));
  if (unknown !== undefined) fail(where, `unknown key "${unknown}"`);
  return value as JsonObject;
}

function text(source: JsonObject, key: string, where: string): string {
  const value = source[key];
  if (typeof value !== "string" || value.trim() === "") {
    fail(where, `"${key}" must be a non-empty string`);
  }
  return value;
}

function list(source: JsonObject, key: string, where: string): readonly unknown[] {
  const value = source[key];
  if (!Array.isArray(value)) fail(where, `"${key}" must be a list`);
  return value;
}

function interaction(value: unknown, where: string): FeatureInteraction {
  const source = objectWithKeys(value, where, ["action", "target", "value", "purpose"]);
  const action = text(source, "action", where);
  const target = text(source, "target", where);
  const purpose = text(source, "purpose", where);
  if (action === "click" || action === "observe") {
    if (source.value !== undefined) fail(where, `"${action}" takes no "value"`);
    return { action, target, purpose };
  }
  if (action !== "fill" && action !== "select") {
    fail(where, `"action" must be click, fill, select, or observe, not "${action}"`);
  }
  return { action, target, value: text(source, "value", where), purpose };
}

function invariants(value: unknown, where: string): ConsoleFeature["invariants"] {
  const source = objectWithKeys(value, where, ["visible", "requests"]);
  const visible = list(source, "visible", where);
  const requests = list(source, "requests", where);
  if (visible.length === 0 || !visible.every((item) => typeof item === "string" && item !== "")) {
    fail(where, `"visible" must list at least one selector`);
  }
  if (!requests.every((item) => typeof item === "string" && requestPattern.test(item))) {
    fail(where, `"requests" entries must look like "GET /api/v0/..."`);
  }
  return { visible: visible as string[], requests: requests as string[] };
}

function feature(value: unknown, index: number): ConsoleFeature {
  const keys = [
    "id",
    "name",
    "route",
    "entry",
    "catalog_workflow",
    "interactions",
    "invariants",
    "capture",
  ];
  const source = objectWithKeys(value, `features[${index}]`, keys);
  const id = text(source, "id", `features[${index}]`);
  if (!slugPattern.test(id)) fail(id, `"id" must be a lowercase slug`);
  const route = text(source, "route", id);
  const entry = text(source, "entry", id);
  const entryPath = entry.split("?")[0];
  if (!entry.startsWith("/") || matchPath({ path: route, end: true }, entryPath) === null) {
    fail(id, `entry "${entry}" does not match route "${route}"`);
  }
  const interactions = list(source, "interactions", id);
  if (interactions.length === 0) fail(id, `"interactions" must not be empty`);
  const capture = objectWithKeys(source.capture, id, ["target", "artifact"]);
  const artifact = text(capture, "artifact", id);
  if (!slugPattern.test(artifact)) fail(id, `"artifact" must be a lowercase slug`);

  return {
    id,
    name: text(source, "name", id),
    route,
    entry,
    catalog_workflow: text(source, "catalog_workflow", id),
    interactions: interactions.map((item, at) => interaction(item, `${id}.interactions[${at}]`)),
    invariants: invariants(source.invariants, id),
    capture: { target: text(capture, "target", id), artifact },
  };
}

export function parseFeatureMap(source: string): ConsoleFeatureMap {
  const withoutComments = source
    .split("\n")
    .filter((line) => !line.trimStart().startsWith("#"))
    .join("\n");
  const document = objectWithKeys(JSON.parse(withoutComments) as unknown, "document", [
    "schema_version",
    "features",
  ]);
  if (document.schema_version !== 1) fail("document", `"schema_version" must be 1`);
  const features = list(document, "features", "document").map(feature);
  const seen = new Set<string>();
  for (const entry of features) {
    for (const key of [`id ${entry.id}`, `route ${entry.route}`]) {
      if (seen.has(key)) fail(entry.id, `duplicate ${key}`);
      seen.add(key);
    }
  }
  return { features };
}

// featureForPath names the feature whose route a pathname is on, ranking routes
// as the Console router does, or undefined when no mapped route matches.
export function featureForPath(
  features: readonly ConsoleFeature[],
  pathname: string,
): ConsoleFeature | undefined {
  const matches = matchRoutes(
    features.map((entry) => ({ path: entry.route, id: entry.id })),
    pathname,
  );
  const id = matches?.[matches.length - 1]?.route.id;
  return features.find((entry) => entry.id === id);
}

// featureMapRouteDrift reports both ways the map can fall out of step with
// APP_ROUTE_PATHS. Both lists are empty when they agree.
export function featureMapRouteDrift(features: readonly ConsoleFeature[]): {
  readonly missing: readonly string[];
  readonly stale: readonly string[];
} {
  const routes = features.map((entry) => entry.route);
  return { missing: missingProductionRoutePaths(routes), stale: unknownRoutePaths(routes) };
}
