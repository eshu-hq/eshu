import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { demoReplatformingRogueResponse } from "./demoReplatformingPosture";
import { loadReplatformingPosture, loadRogueCloudResources } from "./replatformingPosture";
import { replatformingTruth } from "../test/replatformingFixtures";

describe("replatformingPosture", () => {
  it("preserves unknown portability tier and migration effort instead of silently coercing", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: {
          target_cloud: "gcp",
          include_ephemeral: false,
          summary: { total_cloud_resources: 1 },
          iac_footprint: {},
          migration_readiness: {},
          by_account: [],
          by_resource_type: [
            {
              provider: "aws",
              resource_type: "aws_custom_future_service",
              total: 1,
              managed_by_iac: 0,
              rogue_count: 1,
              ephemeral: false,
              portability_tier: "future_tier",
              target_equivalent: "Manual review",
              migration_effort: "extreme",
              migration_notes: "Future wire enum",
            },
          ],
          limitations: [],
        },
        error: null,
        truth: replatformingTruth("replatforming.posture"),
      })),
    } as unknown as EshuApiClient;

    const posture = await loadReplatformingPosture(client, { targetCloud: "gcp" });
    expect(posture.byResourceType[0]?.portabilityTier).toBe("unknown");
    expect(posture.byResourceType[0]?.migrationEffort).toBe("unknown");
  });

  it("normalizes rogue resources with unknown effort and forwards limit/offset", async () => {
    const get = vi.fn(async () => ({
      data: {
        target_cloud: "azure",
        include_ephemeral: false,
        total_count: 1,
        limit: 25,
        offset: 50,
        next_offset: null,
        truncated: false,
        resources: [
          {
            uid: "cloud:1",
            name: "bucket-a",
            resource_id: "bucket-a",
            resource_type: "aws_s3_bucket",
            provider: "aws",
            account_id: "111122223333",
            region: "us-east-1",
            arn: "arn:aws:s3:::bucket-a",
            ephemeral: false,
            portability_tier: "unrecognized",
            target_equivalent: "Azure Blob",
            migration_effort: "mystery",
            migration_notes: "",
          },
        ],
        limitations: [],
      },
      error: null,
      truth: replatformingTruth("replatforming.rogue_resources"),
    }));
    const client = { get } as unknown as EshuApiClient;

    const page = await loadRogueCloudResources(client, {
      targetCloud: "azure",
      limit: 25,
      offset: 50,
      q: "bucket-a",
    });

    expect(get).toHaveBeenCalledWith(
      "/api/v0/replatforming/rogue-resources?target_cloud=azure&q=bucket-a&limit=25&offset=50",
      {},
    );
    expect(page.resources[0]?.portabilityTier).toBe("unknown");
    expect(page.resources[0]?.migrationEffort).toBe("unknown");
  });

  it("pages demo rogue resources using limit, offset, and next_offset", () => {
    const first = demoReplatformingRogueResponse(new URLSearchParams("limit=2&offset=0"));
    expect(first.ok).toBe(true);
    if (!first.ok) return;
    const firstData = first.data as Record<string, unknown>;
    expect((firstData.resources as unknown[]).length).toBe(2);
    expect(firstData.limit).toBe(2);
    expect(firstData.offset).toBe(0);
    expect(firstData.next_offset).toBe(2);
    expect(firstData.truncated).toBe(true);

    const second = demoReplatformingRogueResponse(new URLSearchParams("limit=2&offset=2"));
    expect(second.ok).toBe(true);
    if (!second.ok) return;
    const secondData = second.data as Record<string, unknown>;
    expect((secondData.resources as unknown[]).length).toBeGreaterThan(0);
    expect(secondData.offset).toBe(2);
  });
});
