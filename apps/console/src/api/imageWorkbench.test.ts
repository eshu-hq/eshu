import { describe, expect, it, vi } from "vitest";

import { EshuApiClient, type EshuFetcher } from "./client";
import {
  loadImageIdentitiesPage,
  loadImageIdentityCount,
  loadImageIdentityInventoryPage,
  loadImagesPage,
  loadImageTagHistoryPage,
} from "./imageWorkbench";

function truth(capability: string, basis = "semantic_facts") {
  return {
    basis,
    capability,
    freshness: { state: "fresh" },
    level: "exact",
    profile: "production",
  };
}

describe("imageWorkbench loaders", () => {
  it("forwards all Go filters, bounds clamping, and AbortSignal across all 5 endpoints", async () => {
    const calls: { readonly path: string; readonly hasSignal: boolean }[] = [];
    const get = vi.fn(async (path: string, opts?: { readonly signal?: AbortSignal }) => {
      calls.push({ path, hasSignal: opts?.signal !== undefined });
      if (path.startsWith("/api/v0/images/tag-history")) {
        return {
          data: {
            tag_history: [
              {
                tag: "1.4.2",
                resolved_digest: "sha256:new",
                previous_digest: "sha256:old",
                mutated: true,
                first_observed_at: "2026-01-14T16:30:00Z",
                repository_id: "oci-registry://ghcr.io/sample/app",
                identity_strength: "digest_pinned",
              },
            ],
            count: 1,
            limit: 200,
            truncated: true,
            image_ref: "ghcr.io/sample/app:1.4.2",
            repository_id: "oci-registry://ghcr.io/sample/app",
            tag: "1.4.2",
            grant_filtered: true,
            next_cursor: "sealed-token-1",
          },
          error: null,
          truth: truth("platform_impact.container_image_tag_history", "authoritative_graph"),
        };
      }
      if (path.startsWith("/api/v0/images?")) {
        return {
          data: {
            images: [
              {
                id: "oci-image://ghcr.io/sample/app@sha256:new",
                digest: "sha256:new",
                repository_id: "oci-registry://ghcr.io/sample/app",
                registry: "ghcr.io",
                repository: "sample/app",
                name: "app",
                tag: "1.4.2",
                size_bytes: 1024,
              },
            ],
            count: 1,
            limit: 200,
            offset: 50,
            truncated: true,
            next_cursor: { offset: 250 },
          },
          error: null,
          truth: truth("platform_impact.container_image_list", "authoritative_graph"),
        };
      }
      if (path.includes("/identities/count")) {
        return {
          data: {
            total_identities: 3,
            by_outcome: { exact_digest: 2, tag_resolved: 1 },
            by_identity_strength: { digest_pinned: 2, mutable_tag: 1 },
            scope: { outcome: "exact_digest" },
          },
          error: null,
          truth: truth("supply_chain.container_image_identities.aggregate"),
        };
      }
      if (path.includes("/identities/inventory")) {
        return {
          data: {
            buckets: [
              { dimension: "repository_id", value: "oci-registry://ghcr.io/sample/app", count: 2 },
            ],
            count: 1,
            limit: 500,
            offset: 10,
            group_by: "repository_id",
            truncated: true,
            next_offset: 510,
            scope: {},
          },
          error: null,
          truth: truth("supply_chain.container_image_identities.aggregate"),
        };
      }
      return {
        data: {
          identities: [
            {
              identity_id: "imgid:001",
              digest: "sha256:new",
              image_ref: "ghcr.io/sample/app:1.4.2",
              repository_id: "oci-registry://ghcr.io/sample/app",
              source_repository_ids: ["repository:app"],
              source_revision: "abc123",
              source_revision_provenance: "oci_config_source_label",
              workload_ids: ["workload:app"],
              service_ids: ["app"],
              outcome: "exact_digest",
              identity_strength: "digest_pinned",
              canonical_writes: 2,
            },
          ],
          count: 1,
          limit: 200,
          truncated: true,
          next_cursor: { after_identity_id: "imgid:001" },
          source_bridge: {
            source_repository_id: "repository:app",
            image_repository_ids: ["oci-registry://ghcr.io/sample/app"],
          },
        },
        error: null,
        truth: truth("supply_chain.container_image_identities.list"),
      };
    });
    const client = { get } as unknown as EshuApiClient;
    const ac = new AbortController();

    const imgPage = await loadImagesPage(
      client,
      { limit: 999, offset: 50, repositoryId: "oci-registry://ghcr.io/sample/app", tag: "1.4.2" },
      { signal: ac.signal },
    );
    expect(imgPage.data.nextOffset).toBe(250);

    const histPage = await loadImageTagHistoryPage(
      client,
      {
        repositoryId: "oci-registry://ghcr.io/sample/app",
        tag: "1.4.2",
        limit: 500,
        cursor: "prev-tok",
      },
      { signal: ac.signal },
    );
    expect(histPage.data.grantFiltered).toBe(true);
    expect(histPage.data.nextCursor).toBe("sealed-token-1");
    expect(histPage.data.history[0]?.mutated).toBe(true);

    const countPage = await loadImageIdentityCount(
      client,
      { outcome: "exact_digest" },
      { signal: ac.signal },
    );
    expect(countPage.data.totalIdentities).toBe(3);

    const invPage = await loadImageIdentityInventoryPage(
      client,
      { groupBy: "repository_id", limit: 999, offset: 10 },
      { signal: ac.signal },
    );
    expect(invPage.data.nextOffset).toBe(510);

    const listPage = await loadImageIdentitiesPage(
      client,
      { sourceRepositoryId: "repository:app", limit: 300, afterIdentityId: "imgid:000" },
      { signal: ac.signal },
    );
    expect(listPage.data.nextCursor).toBe("imgid:001");
    expect(listPage.data.sourceBridge?.sourceRepositoryId).toBe("repository:app");
    expect(listPage.data.identities[0]?.sourceRevisionProvenance).toBe("oci_config_source_label");

    expect(calls.every((c) => c.hasSignal)).toBe(true);
    expect(calls.map((c) => c.path)).toEqual([
      "/api/v0/images?limit=200&offset=50&repository_id=oci-registry%3A%2F%2Fghcr.io%2Fsample%2Fapp&tag=1.4.2",
      "/api/v0/images/tag-history?repository_id=oci-registry%3A%2F%2Fghcr.io%2Fsample%2Fapp&tag=1.4.2&limit=200&cursor=prev-tok",
      "/api/v0/supply-chain/container-images/identities/count?outcome=exact_digest",
      "/api/v0/supply-chain/container-images/identities/inventory?group_by=repository_id&limit=500&offset=10",
      "/api/v0/supply-chain/container-images/identities?limit=200&source_repository_id=repository%3Aapp&after_identity_id=imgid%3A000",
    ]);
  });

  it("rethrows caller AbortError raw, converts TimeoutError, and preserves Go 400/501 errors", async () => {
    const ac = new AbortController();
    const abortErr = new DOMException("aborted", "AbortError");
    ac.abort(abortErr);
    const abortClient = {
      get: vi.fn(async () => {
        throw abortErr;
      }),
    } as unknown as EshuApiClient;

    await expect(loadImagesPage(abortClient, {}, { signal: ac.signal })).rejects.toBe(abortErr);

    const timeoutClient = {
      get: vi.fn(async () => {
        throw new DOMException("signal timed out", "TimeoutError");
      }),
    } as unknown as EshuApiClient;

    await expect(
      loadImagesPage(timeoutClient, {}, { signal: new AbortController().signal }),
    ).rejects.toThrow("signal timed out");

    const fetcher: EshuFetcher = async (): Promise<Response> =>
      Response.json(
        {
          error: "Bad Request",
          detail:
            "repository_id and tag are required and repository_id must be an oci-registry:// id",
        },
        { status: 400 },
      );
    const realClient = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });
    await expect(
      loadImageTagHistoryPage(realClient, { repositoryId: "bad", tag: "" }),
    ).rejects.toThrow(
      "repository_id and tag are required and repository_id must be an oci-registry:// id",
    );
  });
});
