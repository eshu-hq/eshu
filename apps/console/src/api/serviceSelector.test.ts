import { describe, expect, it } from "vitest";

import {
  appendServiceIdQuery,
  canonicalServiceIdParam,
  resolveCatalogServiceId,
  serviceContextPathSegment,
} from "./serviceSelector";
import type { ServiceRow } from "../console/types";

function row(id: string, name: string): ServiceRow {
  return {
    id,
    name,
    kind: "service",
    lang: "Go",
    repo: "repo",
    status: "healthy",
  } as unknown as ServiceRow;
}

describe("serviceSelector", () => {
  it("accepts only canonical workload/service repository IDs", () => {
    expect(canonicalServiceIdParam("workload:repository:r_abc123:checkout")).toBe(
      "workload:repository:r_abc123:checkout",
    );
    expect(canonicalServiceIdParam("service:repository:r_abc123:checkout")).toBe(
      "service:repository:r_abc123:checkout",
    );
    expect(canonicalServiceIdParam("checkout")).toBeNull();
    expect(canonicalServiceIdParam("")).toBeNull();
    expect(canonicalServiceIdParam(undefined)).toBeNull();
  });

  it("appends encoded service_id query parameter only when canonical", () => {
    expect(
      appendServiceIdQuery(
        "/api/v0/services/checkout/story",
        "workload:repository:r_abc123:checkout",
      ),
    ).toBe(
      "/api/v0/services/checkout/story?service_id=workload%3Arepository%3Ar_abc123%3Acheckout",
    );

    expect(
      appendServiceIdQuery(
        "/api/v0/services/checkout/story?downstream_read_limit=25",
        "workload:repository:r_abc123:checkout",
      ),
    ).toBe(
      "/api/v0/services/checkout/story?downstream_read_limit=25&service_id=workload%3Arepository%3Ar_abc123%3Acheckout",
    );

    expect(appendServiceIdQuery("/api/v0/services/checkout/story", "checkout")).toBe(
      "/api/v0/services/checkout/story",
    );
  });

  it("uses canonical service ID as the /context path segment when available", () => {
    expect(serviceContextPathSegment("checkout", "workload:repository:r_abc123:checkout")).toBe(
      "workload:repository:r_abc123:checkout",
    );
    expect(serviceContextPathSegment("checkout", "checkout")).toBe("checkout");
    expect(serviceContextPathSegment("  checkout  ")).toBe("checkout");
  });

  it("resolves unique names and exact IDs, but returns undefined for ambiguous duplicate names", () => {
    const services: readonly ServiceRow[] = [
      row("workload:repository:r_111111:runner", "runner"),
      row("workload:repository:r_222222:runner", "runner"),
      row("workload:repository:r_333333:billing", "billing"),
    ];

    expect(resolveCatalogServiceId(services, "billing")).toBe(
      "workload:repository:r_333333:billing",
    );
    expect(resolveCatalogServiceId(services, "workload:repository:r_222222:runner")).toBe(
      "workload:repository:r_222222:runner",
    );
    expect(resolveCatalogServiceId(services, "runner")).toBeUndefined();
    expect(resolveCatalogServiceId(services, "missing")).toBeUndefined();
  });
});
