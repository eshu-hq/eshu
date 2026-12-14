import { describe, expect, it, vi } from "vitest";

import { EshuApiHttpError } from "./client";
import type { EshuApiClient } from "./client";
import { ENTITY_NOT_FOUND_MESSAGE, loadEntityContext } from "./graphEntityContext";

function clientOf(get: (path: string, init?: unknown) => Promise<unknown>): EshuApiClient {
  return { get } as unknown as EshuApiClient;
}

const truth = {
  level: "derived",
  capability: "code_search.fuzzy_symbol",
  freshness: { state: "fresh" },
  profile: "production",
};

describe("loadEntityContext", () => {
  it("encodes the id as one path segment and passes the signal", async () => {
    const get = vi.fn(async () => ({ data: { id: "workload:a/b" }, error: null, truth }));
    const controller = new AbortController();
    await loadEntityContext(clientOf(get), " workload:a/b ", { signal: controller.signal });
    expect(get).toHaveBeenCalledWith("/api/v0/entities/workload%3Aa%2Fb/context", {
      signal: controller.signal,
    });
  });

  it("normalizes relationships, limits, partial reasons, and bounded scalar metadata", async () => {
    const context = await loadEntityContext(
      clientOf(async () => ({
        error: null,
        truth,
        data: {
          id: "workload:a",
          name: "a",
          labels: ["Workload", 7],
          relationships: [
            { type: "DEPENDS_ON", target_name: "b", target_id: "cloud:b" },
            { type: "", target_name: "dropped" },
          ],
          relationships_complete: false,
          relationships_truncation_reason: "github_actions_source_cache_truncated",
          result_limits: { limit: 50, relationship_count: 63, truncated: true },
          partial_reasons: ["limited_evidence"],
          metadata: { z: 1, a: "x".repeat(400), nested: { skip: true }, ok: true },
        },
      })),
      "workload:a",
    );
    expect(context.labels).toEqual(["Workload"]);
    expect(context.relationships).toEqual([
      { type: "DEPENDS_ON", direction: "outgoing", peerName: "b", peerId: "cloud:b" },
    ]);
    expect(context).toMatchObject({
      relationshipCount: 63,
      relationshipLimit: 50,
      relationshipsCapped: true,
      relationshipsComplete: false,
      truncationReason: "github_actions_source_cache_truncated",
      partialReasons: ["limited_evidence"],
    });
    expect(context.metadata.map((m) => m.key)).toEqual(["a", "ok", "z"]);
    expect(context.metadata[0]?.value.endsWith("…")).toBe(true);
    expect(context.truth?.level).toBe("derived");
  });

  it("never reports fewer relationships than it returned", async () => {
    const context = await loadEntityContext(
      clientOf(async () => ({
        error: null,
        truth,
        data: {
          relationships: [{ type: "T", target_name: "x", target_id: "x" }],
          result_limits: { relationship_count: 0, limit: 50, truncated: false },
        },
      })),
      "e",
    );
    expect(context.relationshipCount).toBe(1);
    expect(context.relationshipsCapped).toBe(false);
    expect(context.relationshipsComplete).toBe(true);
  });

  // Go (entity/context_limits.go) sets result_limits.truncated=true whenever
  // relationships_complete=false, even when the 50-row cap never applied. The
  // cap is only what relationship_count says it is.
  it("does not treat an incomplete-scan truncated flag as the server cap", async () => {
    const context = await loadEntityContext(
      clientOf(async () => ({
        error: null,
        truth,
        data: {
          relationships: [
            { type: "SELECTS", target_name: "a", target_id: "k8s:a" },
            { type: "SELECTS", target_name: "b", target_id: "k8s:b" },
            { type: "SELECTS", target_name: "c", target_id: "k8s:c" },
          ],
          relationships_complete: false,
          result_limits: { limit: 50, relationship_count: 3, truncated: true },
        },
      })),
      "e",
    );
    expect(context.relationshipsCapped).toBe(false);
    expect(context.relationshipsComplete).toBe(false);
    expect(context.relationshipCount).toBe(3);
  });

  it("reads incoming content-backed relationships from source_id and source_name", async () => {
    const context = await loadEntityContext(
      clientOf(async () => ({
        error: null,
        truth,
        data: {
          relationships: [
            { type: "REFERENCES", source_name: "App", source_id: "content:app", reason: "jsx" },
            { type: "REFERENCES", source_name: "Shell", source_id: "content:shell" },
            { type: "REFERENCES", target_name: "Button", target_id: "content:button" },
          ],
          result_limits: { limit: 50, relationship_count: 3, truncated: false },
        },
      })),
      "e",
    );
    expect(context.relationships).toEqual([
      { type: "REFERENCES", direction: "incoming", peerName: "App", peerId: "content:app" },
      { type: "REFERENCES", direction: "incoming", peerName: "Shell", peerId: "content:shell" },
      { type: "REFERENCES", direction: "outgoing", peerName: "Button", peerId: "content:button" },
    ]);
  });

  it("maps a 404 (HTTP or envelope) to the plain-language not-found message", async () => {
    await expect(
      loadEntityContext(
        clientOf(async () => {
          throw new EshuApiHttpError(404);
        }),
        "e",
      ),
    ).rejects.toThrow(ENTITY_NOT_FOUND_MESSAGE);
    await expect(
      loadEntityContext(
        clientOf(async () => ({
          data: null,
          truth: null,
          error: { code: "not_found", message: "entity not found" },
        })),
        "e",
      ),
    ).rejects.toThrow(ENTITY_NOT_FOUND_MESSAGE);
  });

  it("propagates other failures and rejects a blank id without a request", async () => {
    const get = vi.fn(async () => {
      throw new EshuApiHttpError(503);
    });
    await expect(loadEntityContext(clientOf(get), "e")).rejects.toThrow("503");
    get.mockClear();
    await expect(loadEntityContext(clientOf(get), "   ")).rejects.toThrow("entity_id is required");
    expect(get).not.toHaveBeenCalled();
  });
});
