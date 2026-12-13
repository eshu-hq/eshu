import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadAwsRuntimeDriftFindings,
  loadCloudRuntimeDriftFindings,
  loadIaCManagementExplanation,
  loadTerraformImportPlanCandidates,
  loadUnmanagedCloudResources,
} from "./cloudDrift";
import { loadCloudRuntimeDriftPacket } from "./investigationPacket";

const ok = {
  data: {},
  error: null,
  truth: {
    capability: "cloud_runtime_drift.readback.list",
    freshness: { state: "fresh" },
    level: "exact",
    profile: "production",
  },
};

// The workbench aborts superseded reads (#12733), so every drift loader must
// hand the caller's signal to the client; callers that pass no options keep
// the original two-argument client call.
describe("cloud drift loaders forward the caller signal", () => {
  const query = { accountId: "123456789012", limit: 50, offset: 0, provider: "aws" as const };
  const loaders = [
    ["cloud runtime drift", loadCloudRuntimeDriftFindings],
    ["aws runtime drift", loadAwsRuntimeDriftFindings],
    ["unmanaged resources", loadUnmanagedCloudResources],
    ["import plan", loadTerraformImportPlanCandidates],
  ] as const;

  for (const [name, load] of loaders) {
    it(`passes { signal } for ${name} and keeps two-argument calls`, async () => {
      const post = vi.fn(async (..._args: unknown[]) => ok);
      const client = { post } as unknown as EshuApiClient;
      const controller = new AbortController();

      await load(client, query, { signal: controller.signal });
      expect(post.mock.calls[0]).toHaveLength(3);
      expect(post.mock.calls[0]?.[2]).toEqual({ signal: controller.signal });

      await load(client, query);
      expect(post.mock.calls[1]).toHaveLength(2);
    });
  }

  it("passes { signal } for the management explanation", async () => {
    const post = vi.fn(async (..._args: unknown[]) => ok);
    const client = { post } as unknown as EshuApiClient;
    const controller = new AbortController();

    await loadIaCManagementExplanation(
      client,
      { accountId: "123456789012", arn: "arn:aws:s3:::bucket" },
      { signal: controller.signal },
    );
    expect(post.mock.calls[0]?.[2]).toEqual({ signal: controller.signal });
  });

  it("passes { signal } for the drift evidence packet", async () => {
    const get = vi.fn(async (..._args: unknown[]) => ok);
    const client = { get } as unknown as EshuApiClient;
    const controller = new AbortController();

    await loadCloudRuntimeDriftPacket(
      client,
      { accountId: "123456789012", maxSourceFacts: 50 },
      { signal: controller.signal },
    );
    expect(get).toHaveBeenCalledWith(
      "/api/v0/investigations/drift/packet?account_id=123456789012&max_source_facts=50",
      { signal: controller.signal },
    );

    await loadCloudRuntimeDriftPacket(client, { accountId: "123456789012" });
    expect(get.mock.calls[1]).toHaveLength(1);
  });
});
