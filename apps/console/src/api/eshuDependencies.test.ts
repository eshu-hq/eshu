import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import { dependencyRowFromRecord, loadDependencies } from "./eshuDependencies";

describe("loadDependencies", () => {
  it("propagates Eshu error envelopes instead of rendering an empty dependency graph", async () => {
    const client = {
      get: async () => ({
        data: null,
        error: {
          code: "unsupported_runtime_profile",
          message: "dependency graph is unavailable in this profile",
          capability: "dependencies.list",
        },
        truth: null,
      }),
    } as unknown as EshuApiClient;

    await expect(loadDependencies(client, { direction: "forward", limit: 50 })).rejects.toThrow(
      "unsupported_runtime_profile",
    );
  });
});

describe("dependencyRowFromRecord", () => {
  it("keeps the server edge id when present", () => {
    expect(dependencyRowFromRecord({ edge_id: "edge-9", related_package: "a" }, 0).edgeId).toBe(
      "edge-9",
    );
  });

  it("derives a content key without edge_id so rows on different pages never collide", () => {
    // Index 0 on page one and index 0 on page two are different edges; an
    // index-only fallback would make page-append dedup drop the second.
    const first = dependencyRowFromRecord(
      { anchor_package_id: "npm://a", related_package_id: "npm://x", dependency_range: "^1" },
      0,
    );
    const second = dependencyRowFromRecord(
      { anchor_package_id: "npm://a", related_package_id: "npm://y", dependency_range: "^1" },
      0,
    );
    expect(first.edgeId).not.toBe(second.edgeId);
    expect(first.edgeId).toBe(
      dependencyRowFromRecord(
        { anchor_package_id: "npm://a", related_package_id: "npm://x", dependency_range: "^1" },
        7,
      ).edgeId,
    );
  });

  it("includes direction and optionality in the derived content key", () => {
    const req = dependencyRowFromRecord(
      { anchor_package_id: "npm://a", related_package_id: "npm://x", optional: false },
      0,
    );
    const opt = dependencyRowFromRecord(
      { anchor_package_id: "npm://a", related_package_id: "npm://x", optional: true },
      0,
    );
    const rev = dependencyRowFromRecord(
      {
        direction: "reverse",
        anchor_package_id: "npm://a",
        related_package_id: "npm://x",
        optional: false,
      },
      0,
    );
    expect(req.edgeId).not.toBe(opt.edgeId);
    expect(req.edgeId).not.toBe(rev.edgeId);
  });

  it("falls back to the row index only when the record carries no identifying fields", () => {
    expect(dependencyRowFromRecord({}, 3).edgeId).toBe("dep-3");
  });
});
