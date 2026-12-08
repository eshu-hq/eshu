import { readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";

import { contractsJsonPath } from "../../../../../../scripts/console-contract-types.mjs";
import { validateShape } from "../contractShape.testSupport";
import type { StatusCollectorReadinessWire } from "./StatusCollectorReadinessWire";

const snapshot = JSON.parse(readFileSync(contractsJsonPath, "utf8")) as Record<string, unknown>;

describe("StatusCollectorReadinessWire", () => {
  it("accepts retired_disabled_count and retired_disabled_instances against the contract snapshot", () => {
    const sample: StatusCollectorReadinessWire = {
      count: 1,
      readiness: [
        {
          claim_driven: true,
          collector_kind: "aws_cloud",
          instance_id: "ext-aws-satellite",
          promotion_state: "implemented",
          recommended_next_action: "none",
          reducer_readback: "available",
          retired_disabled_count: 1,
          retired_disabled_instances: [
            {
              instance_id: "legacy-aws-disabled",
              deactivated_at: "2026-10-01T00:00:00Z",
            },
          ],
        },
      ],
    };
    const schema = snapshot["GET /api/v0/status/collector-readiness"];
    expect(schema).toBeDefined();
    expect(validateShape(sample, schema)).toEqual([]);
  });

  it("accepts denied_services, skipped_services, warning_count, and warnings_truncated against the contract snapshot", () => {
    const sample: StatusCollectorReadinessWire = {
      count: 1,
      readiness: [
        {
          claim_driven: true,
          collector_kind: "aws_cloud",
          denied_services: ["ec2", "iam"],
          instance_id: "ext-aws-satellite",
          promotion_state: "partial",
          recommended_next_action: "grant_permissions",
          reducer_readback: "available",
          skipped_services: ["eks"],
          warning_count: 3,
          warnings_truncated: true,
        },
      ],
    };
    const schema = snapshot["GET /api/v0/status/collector-readiness"];
    expect(schema).toBeDefined();
    expect(validateShape(sample, schema)).toEqual([]);
  });
});
