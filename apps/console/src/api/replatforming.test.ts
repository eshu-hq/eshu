import type { EshuApiClient } from "./client";
import {
  loadReplatformingOwnership,
  loadReplatformingPlan,
  loadReplatformingRollups,
  replatformingAnchorReason,
} from "./replatforming";
import {
  replatformingOwnershipWire,
  replatformingPlanWire,
  replatformingRollupsWire,
  replatformingTruth,
} from "../test/replatformingFixtures";

function okClient(data: Record<string, unknown>, capability: string) {
  const post = vi.fn(async () => ({ data, error: null, truth: replatformingTruth(capability) }));
  return { client: { post } as unknown as EshuApiClient, post };
}

const scopedInput = {
  accountId: "123456789012",
  findingKinds: ["unmanaged_cloud_resource", "orphaned_cloud_resource"],
  limit: 900,
  offset: 25,
  region: "us-east-1",
  scopeKind: "account" as const,
};

describe("replatforming section loaders", () => {
  it("posts only Go managementRequest keys to rollups and clamps limit to 500", async () => {
    const { client, post } = okClient(
      replatformingRollupsWire({ limit: 500, offset: 25 }),
      "replatforming.rollups.readiness",
    );
    const controller = new AbortController();

    const page = await loadReplatformingRollups(client, scopedInput, { signal: controller.signal });

    expect(post).toHaveBeenCalledWith(
      "/api/v0/replatforming/rollups",
      {
        account_id: "123456789012",
        finding_kinds: ["unmanaged_cloud_resource", "orphaned_cloud_resource"],
        limit: 500,
        offset: 25,
        region: "us-east-1",
      },
      { signal: controller.signal },
    );
    expect(page.truth?.capability).toBe("replatforming.rollups.readiness");
    expect(page.data.readinessTotals).toEqual({ importReady: 1, needsReview: 2, refused: 1 });
    expect(page.data.dimensions.service[0]?.key).toBe("payments-api");
    expect(page.data.offset).toBe(25);
  });

  it("adds scope_kind and narrowing keys only to the plan body", async () => {
    const { client, post } = okClient(replatformingPlanWire(), "replatforming.plan.readiness");

    const page = await loadReplatformingPlan(client, {
      ...scopedInput,
      environment: "prod",
      serviceName: "payments-api",
    });

    expect(post).toHaveBeenCalledWith(
      "/api/v0/replatforming/plans",
      {
        account_id: "123456789012",
        environment: "prod",
        finding_kinds: ["unmanaged_cloud_resource", "orphaned_cloud_resource"],
        limit: 500,
        offset: 25,
        region: "us-east-1",
        scope_kind: "account",
        service_name: "payments-api",
      },
      { signal: undefined },
    );
    expect(page.data.items.map((item) => item.itemId)).toEqual([
      "fact:ready-lambda",
      "fact:blocked-role",
    ]);
    expect(page.data.items[1]?.importCandidate.refusalReasons).toEqual([
      "security_review_required",
    ]);
    expect(page.data.nonGoals).toHaveLength(4);
  });

  it("posts managementRequest keys to ownership-packets and maps truncation", async () => {
    const { client, post } = okClient(
      replatformingOwnershipWire({ next_offset: 100, total_findings_count: 250, truncated: true }),
      "replatforming.ownership.candidates",
    );

    const page = await loadReplatformingOwnership(client, {
      accountId: "123456789012",
      scopeKind: "region",
      region: "us-east-1",
    });

    expect(post).toHaveBeenCalledWith(
      "/api/v0/replatforming/ownership-packets",
      { account_id: "123456789012", limit: 100, offset: 0, region: "us-east-1" },
      { signal: undefined },
    );
    expect(page.data.truncated).toBe(true);
    expect(page.data.nextOffset).toBe(100);
    expect(page.data.totalFindingsCount).toBe(250);
    expect(page.data.packets[0]?.missingEvidence).toEqual(["terraform_state_address"]);
  });

  it("throws the Go envelope error so the workbench can clear rows and offer Retry", async () => {
    const post = vi.fn(async () => ({
      data: null,
      error: { code: "invalid_argument", message: "account_id must be a 12-digit AWS account ID" },
      truth: null,
    }));
    const client = { post } as unknown as EshuApiClient;

    await expect(
      loadReplatformingRollups(client, { accountId: "123456789012", scopeKind: "account" }),
    ).rejects.toThrow("account_id must be a 12-digit AWS account ID");
  });

  it("rejects a success envelope without data", async () => {
    const post = vi.fn(async () => ({ data: null, error: null, truth: null }));
    const client = { post } as unknown as EshuApiClient;

    await expect(
      loadReplatformingPlan(client, { accountId: "123456789012", scopeKind: "account" }),
    ).rejects.toThrow("missing data");
  });

  it("refuses to post without an account_id or scope_id anchor", async () => {
    const post = vi.fn();
    const client = { post } as unknown as EshuApiClient;

    await expect(loadReplatformingOwnership(client, { scopeKind: "account" })).rejects.toThrow(
      "scope_id or account_id is required",
    );
    expect(post).not.toHaveBeenCalled();
    expect(replatformingAnchorReason({ region: "us-east-1" })).toContain(
      "region requires account_id or scope_id",
    );
    expect(replatformingAnchorReason({ scopeId: "aws:123456789012:us-east-1" })).toBeNull();
  });
});
