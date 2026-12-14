import { describe, expect, it, vi } from "vitest";

import { EshuApiHttpError } from "./client";
import type { EshuApiClient } from "./client";
import { loadGraphEntities } from "./graphEntities";

function clientOf(get: (path: string, init?: unknown) => Promise<unknown>): EshuApiClient {
  return { get } as unknown as EshuApiClient;
}

const truth = {
  level: "exact",
  capability: "platform_impact.context_overview",
  freshness: { state: "fresh" },
  profile: "production",
};

describe("loadGraphEntities", () => {
  it("sends bounded limit/offset, trims q, and passes the abort signal through", async () => {
    const get = vi.fn(async () => ({ data: { kinds: [], entities: [] }, error: null, truth }));
    const controller = new AbortController();
    await loadGraphEntities(
      clientOf(get),
      { kind: "services", q: "  api ", limit: 9999, offset: -4 },
      { signal: controller.signal },
    );
    expect(get).toHaveBeenCalledWith(
      "/api/v0/graph/entities?limit=200&offset=0&kind=services&q=api",
      {
        signal: controller.signal,
      },
    );
  });

  it("sends q even without a kind, so the search probe still reaches the server", async () => {
    const get = vi.fn(async (_path: string) => ({ data: {}, error: null, truth }));
    await loadGraphEntities(clientOf(get), { q: "repository" });
    expect(get.mock.calls[0]?.[0]).toBe("/api/v0/graph/entities?limit=50&offset=0&q=repository");
  });

  it("uses the wire next_offset and truncated flag as the last-page signal", async () => {
    const page = (data: Record<string, unknown>) =>
      loadGraphEntities(
        clientOf(async () => ({ data, error: null, truth })),
        {
          kind: "services",
          limit: 2,
          offset: 4,
        },
      );
    const entities = [
      { id: "a", name: "a", kind: "services", account: "" },
      { id: "b", name: "b", kind: "services", account: "" },
    ];
    expect(await page({ entities, truncated: true, next_offset: 6 })).toMatchObject({
      nextOffset: 6,
      truncated: true,
      offset: 4,
    });
    expect(await page({ entities, truncated: false, next_offset: null })).toMatchObject({
      nextOffset: null,
      truncated: false,
    });
    // A truncated page that omits next_offset falls back to offset + rows.
    expect(await page({ entities, truncated: true })).toMatchObject({ nextOffset: 6 });
  });

  it("rejects on an envelope error and on a transport failure", async () => {
    await expect(
      loadGraphEntities(
        clientOf(async () => ({
          data: null,
          truth: null,
          error: { code: "invalid_argument", message: "unsupported kind" },
        })),
        { kind: "bogus" },
      ),
    ).rejects.toThrow("unsupported kind");
    await expect(
      loadGraphEntities(
        clientOf(async () => {
          throw new Error("network down");
        }),
      ),
    ).rejects.toThrow("network down");
  });

  it("resolves a genuine unsupported-capability answer to an unavailable page", async () => {
    const byCode = await loadGraphEntities(
      clientOf(async () => ({
        data: null,
        truth: null,
        error: { code: "unsupported_capability", message: "no graph" },
      })),
    );
    expect(byCode.provenance).toBe("unavailable");
    const byStatus = await loadGraphEntities(
      clientOf(async () => {
        throw new EshuApiHttpError(501);
      }),
    );
    expect(byStatus.provenance).toBe("unavailable");
    await expect(
      loadGraphEntities(
        clientOf(async () => {
          throw new EshuApiHttpError(503);
        }),
      ),
    ).rejects.toThrow("503");
  });
});
