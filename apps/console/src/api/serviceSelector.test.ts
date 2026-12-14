import { describe, expect, it } from "vitest";

import {
  appendServiceIdQuery,
  canonicalServiceIdParam,
  resolveCatalogServiceId,
} from "./serviceSelector";
import type { ServiceRow } from "../console/types";

describe("serviceSelector", () => {
  it("recognizes canonical repo-scoped workload/service IDs only", () => {
    expect(canonicalServiceIdParam("workload:repository:r_2136d26e:android-github-runner")).toBe(
      "workload:repository:r_2136d26e:android-github-runner",
    );
    expect(canonicalServiceIdParam("svc:checkout-service")).toBeNull();
    expect(canonicalServiceIdParam("checkout-service")).toBeNull();
  });

  it("appends service_id query param preserving existing query strings", () => {
    expect(
      appendServiceIdQuery(
        "/api/v0/services/android-github-runner/story",
        "workload:repository:r_2136d26e:android-github-runner",
      ),
    ).toBe(
      "/api/v0/services/android-github-runner/story?service_id=workload%3Arepository%3Ar_2136d26e%3Aandroid-github-runner",
    );
    expect(
      appendServiceIdQuery(
        "/api/v0/services/android-github-runner/context?downstream_read_limit=25",
        "workload:repository:r_2136d26e:android-github-runner",
      ),
    ).toBe(
      "/api/v0/services/android-github-runner/context?downstream_read_limit=25&service_id=workload%3Arepository%3Ar_2136d26e%3Aandroid-github-runner",
    );
    expect(
      appendServiceIdQuery("/api/v0/services/checkout-service/story", "svc:checkout-service"),
    ).toBe("/api/v0/services/checkout-service/story");
  });

  it("resolves catalog service ID by ID or name", () => {
    const services: readonly ServiceRow[] = [
      {
        id: "workload:repository:r_2136d26e:android-github-runner",
        name: "android-github-runner",
        kind: "service",
        repo: "github-pipeline-mobile",
        environments: [],
        truth: "derived",
        freshness: "fresh",
      },
    ];
    expect(resolveCatalogServiceId(services, "android-github-runner")).toBe(
      "workload:repository:r_2136d26e:android-github-runner",
    );
  });
});
