import { describe, expect, it, vi } from "vitest";

import { loadCloudDriftSurfaces } from "./cloudDriftLoad";
import type { EshuApiClient } from "../api/client";

function failingClient(): {
  readonly client: EshuApiClient;
  readonly post: ReturnType<typeof vi.fn>;
} {
  const post = vi.fn(async (..._args: unknown[]) => {
    throw new Error("read failed");
  });
  return { client: { post } as unknown as EshuApiClient, post };
}

const QUERY = { accountId: "123456789012", limit: 50, offset: 0, provider: "aws" as const };

describe("loadCloudDriftSurfaces", () => {
  it("forwards the caller's abort signal to all four surface reads", async () => {
    const { client, post } = failingClient();
    const controller = new AbortController();
    await loadCloudDriftSurfaces(client, QUERY, true, controller.signal);
    expect(post).toHaveBeenCalledTimes(4);
    for (const call of post.mock.calls) {
      expect(call[2]).toEqual({ signal: controller.signal });
    }
  });

  it("keeps two-argument reads when no signal is given and skips AWS surfaces when disabled", async () => {
    const { client, post } = failingClient();
    const result = await loadCloudDriftSurfaces(client, QUERY, false);
    expect(post.mock.calls.map((call) => call.length)).toEqual([2]);
    expect(result.state).toEqual({ aws: null, importPlan: null, multi: null, unmanaged: null });
    expect(result.errors.multi).toBe("read failed");
    expect(result.errors.aws).toBe("");
  });
});
