import { readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";

import { contractsJsonPath } from "../../../../../../scripts/console-contract-types.mjs";
import { validateShape } from "../contractShape.testSupport";
import type { CatalogWire } from "./CatalogWire";

const snapshot = JSON.parse(readFileSync(contractsJsonPath, "utf8")) as Record<string, unknown>;

describe("CatalogWire", () => {
  it("accepts owned and unlinked ownership_status values against the contract snapshot", () => {
    const sample: CatalogWire = {
      count: 3,
      counts: { repositories: 1, services: 2, workloads: 2 },
      limit: 2000,
      repositories: [
        {
          has_remote: true,
          id: "repository:r_api",
          name: "orders-api",
        },
      ],
      services: [
        {
          environments: ["prod"],
          id: "workload:repository:r_api:orders-api",
          instance_count: 2,
          kind: "service",
          name: "orders-api",
          ownership_status: "owned",
          repo_id: "repository:r_api",
          repo_name: "orders-api",
          same_name_siblings: 0,
        },
        {
          environments: ["prod"],
          id: "workload:legacy-orphan",
          instance_count: 1,
          kind: "service",
          name: "legacy-orphan",
          ownership_status: "unlinked",
          same_name_siblings: 0,
        },
      ],
      truncated: false,
      workloads: [
        {
          environments: ["prod"],
          id: "workload:repository:r_api:orders-api",
          instance_count: 2,
          kind: "service",
          name: "orders-api",
          ownership_status: "owned",
          repo_id: "repository:r_api",
          repo_name: "orders-api",
          same_name_siblings: 0,
        },
        {
          environments: ["prod"],
          id: "workload:legacy-orphan",
          instance_count: 1,
          kind: "service",
          name: "legacy-orphan",
          ownership_status: "unlinked",
          same_name_siblings: 0,
        },
      ],
      workloads_truncated: false,
    };
    const schema = snapshot["GET /api/v0/catalog"];
    expect(schema).toBeDefined();
    expect(validateShape(sample, schema)).toEqual([]);
  });

  it("rejects undocumented ownership_status enum values against the contract snapshot", () => {
    const schema = snapshot["GET /api/v0/catalog"];
    expect(schema).toBeDefined();
    const errors = validateShape(
      {
        count: 1,
        counts: { repositories: 0, services: 0, workloads: 1 },
        limit: 2000,
        repositories: [],
        services: [],
        truncated: false,
        workloads: [
          {
            id: "workload:orphan",
            instance_count: 1,
            kind: "worker",
            name: "orphan",
            ownership_status: "invalid_state",
            same_name_siblings: 0,
          },
        ],
        workloads_truncated: false,
      },
      schema,
    );
    expect(errors.length).toBeGreaterThan(0);
  });

  it("validates repository role, workload_count, platforms, and infra_families against the snapshot", () => {
    const schema = snapshot["GET /api/v0/catalog"];
    expect(schema).toBeDefined();
    const sample: CatalogWire = {
      count: 1,
      counts: { repositories: 1, services: 0, workloads: 0 },
      limit: 2000,
      repositories: [
        {
          has_remote: true,
          id: "repository:r_api",
          infra_families: ["helm", "terraform"],
          name: "orders-api",
          platforms: ["eks"],
          role: "service",
          workload_count: 2,
        },
      ],
      services: [],
      truncated: false,
      workloads: [],
      workloads_truncated: false,
    };
    expect(validateShape(sample, schema)).toEqual([]);

    const badRole = validateShape(
      {
        ...sample,
        repositories: [{ ...sample.repositories?.[0], role: "unknown_role" }],
      },
      schema,
    );
    expect(badRole.length).toBeGreaterThan(0);
  });
});
