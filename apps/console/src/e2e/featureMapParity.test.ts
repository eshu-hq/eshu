import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import {
  featureForPath,
  featureMapRouteDrift,
  parseFeatureMap,
  type ConsoleFeature,
} from "./featureMap";
import { consoleRoutes } from "./routeAssertions";
import { APP_ROUTE_PATHS } from "../appRoutePaths";

const repoRoot = process.cwd().endsWith("apps/console")
  ? resolve(process.cwd(), "../..")
  : process.cwd();
const mapText = readFileSync(resolve(repoRoot, "specs/console-feature-map.v1.yaml"), "utf8");
const { features } = parseFeatureMap(mapText);

function catalogEntryFor(route: string) {
  return consoleRoutes.find((entry) => entry.productionPaths?.includes(route));
}

function withFeature(patch: Record<string, unknown>): string {
  const base = {
    id: "status",
    name: "Status",
    route: "/status",
    entry: "/status",
    catalog_workflow: "status-live-overview",
    interactions: [{ action: "click", target: "button", purpose: "Refresh" }],
    invariants: { visible: [".status-hero"], requests: [] },
    capture: { target: ".page", artifact: "status" },
  };
  return JSON.stringify({ schema_version: 1, features: [{ ...base, ...patch }] });
}

describe("console feature map parity", () => {
  it("maps every production route and names no removed route", () => {
    expect(featureMapRouteDrift(features)).toEqual({ missing: [], stale: [] });
    expect(features).toHaveLength(Object.values(APP_ROUTE_PATHS).length);
  });

  it("resolves each entry path, and nothing unmapped, back to its feature", () => {
    const resolved = features.map(
      (feature) => featureForPath(features, feature.entry.split("?")[0])?.id,
    );

    expect(resolved).toEqual(features.map((feature) => feature.id));
    expect(featureForPath(features, "/service-story/another-service")?.id).toBe(
      features.find((feature) => feature.route === APP_ROUTE_PATHS.serviceStoryDetail)?.id,
    );
    expect(featureForPath(features, "/no-such-page")).toBeUndefined();
  });

  it("reports a Console route that has no feature-map entry", () => {
    const withoutWorkspace = features.filter(
      (feature) => feature.route !== APP_ROUTE_PATHS.workspace,
    );

    expect(featureMapRouteDrift(withoutWorkspace)).toEqual({
      missing: [APP_ROUTE_PATHS.workspace],
      stale: [],
    });
  });

  it("reports a map entry that names a removed route", () => {
    const removed: ConsoleFeature = { ...features[0], id: "removed", route: "/removed-page" };

    expect(featureMapRouteDrift([...features, removed])).toEqual({
      missing: [],
      stale: ["/removed-page"],
    });
  });

  it("points each feature at the live catalog workflow that covers its route", () => {
    const drifted = features.flatMap((feature) => {
      const expected = catalogEntryFor(feature.route)?.workflow?.id;
      return expected === feature.catalog_workflow
        ? []
        : [{ id: feature.id, expected, actual: feature.catalog_workflow }];
    });

    expect(drifted).toEqual([]);
  });

  it("reuses the catalog label for routes the catalog names directly", () => {
    const drifted = features.flatMap((feature) => {
      const direct = consoleRoutes.find((entry) => entry.path === feature.route);
      return direct === undefined || direct.label === feature.name
        ? []
        : [{ id: feature.id, expected: direct.label, actual: feature.name }];
    });

    expect(drifted).toEqual([]);
  });

  it("covers the form fields the live catalog drives for each route", () => {
    const missing = features.flatMap((feature) => {
      const direct = consoleRoutes.find((entry) => entry.path === feature.route);
      const workflow = direct?.workflow;
      const selectors =
        workflow?.kind === "submit"
          ? workflow.fields.map((field) => field.selector)
          : workflow?.kind === "fill"
            ? [workflow.selector]
            : workflow?.kind === "askExactCount"
              ? [workflow.fieldSelector]
              : [];
      const targets = new Set(feature.interactions.map((interaction) => interaction.target));
      return selectors
        .filter((selector) => !targets.has(selector))
        .map((selector) => `${feature.id}: ${selector}`);
    });

    expect(missing).toEqual([]);
  });

  it.each([
    ["an unknown feature key", { screenshot: "x" }, /unknown key "screenshot"/],
    ["an entry that does not match its route", { entry: "/catalog" }, /does not match route/],
    [
      "an unknown interaction action",
      { interactions: [{ action: "hover", target: "a", purpose: "x" }] },
      /action/,
    ],
    [
      "a fill without a value",
      { interactions: [{ action: "fill", target: "input", purpose: "x" }] },
      /value/,
    ],
    ["no interactions", { interactions: [] }, /interactions/],
    ["no visible invariant", { invariants: { visible: [], requests: [] } }, /visible/],
    [
      "a request invariant without a method",
      { invariants: { visible: [".page"], requests: ["/api/v0/status"] } },
      /requests/,
    ],
    ["a path-like artifact name", { capture: { target: ".page", artifact: "../x" } }, /artifact/],
  ])("rejects %s", (_label, patch, message) => {
    expect(() => parseFeatureMap(withFeature(patch))).toThrow(message);
  });

  it("rejects duplicate feature ids", () => {
    const document = JSON.parse(withFeature({})) as { features: unknown[] };
    const duplicated = { ...document, features: [...document.features, ...document.features] };

    expect(() => parseFeatureMap(JSON.stringify(duplicated))).toThrow(/duplicate/);
  });
});
