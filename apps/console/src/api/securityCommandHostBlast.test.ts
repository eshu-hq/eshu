import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { loadHostBlastRadius } from "./securityCommand";

describe("loadHostBlastRadius", () => {
  it("calls only POST /api/v0/impact/host-blast-radius and never hits the legacy /impact/resource-to-code route when provenance is unobserved", async () => {
    const post = vi.fn(async (path: string) => {
      expect(path).toBe("/api/v0/impact/host-blast-radius");
      return {
        data: {
          host: {
            resource_id: "i-0123456789abcdef0",
            name: "web-01",
            account_id: "111122223333",
            account_name: "staging",
          },
          code_and_iac_ownership: { status: "NOT_OBSERVED" },
        },
        error: null,
        truth: null,
      };
    });
    const client = { post } as unknown as EshuApiClient;

    const result = await loadHostBlastRadius(client, "i-0123456789abcdef0");

    expect(post).toHaveBeenCalledTimes(1);
    expect(post).toHaveBeenCalledWith("/api/v0/impact/host-blast-radius", {
      instance_id: "i-0123456789abcdef0",
    });
    expect(result.host.resource_id).toBe("i-0123456789abcdef0");
    expect(result.code_and_iac.observed).toBe(false);
  });
});
