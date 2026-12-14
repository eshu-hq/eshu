import { describe, expect, it, vi } from "vitest";

import { EshuApiClient, type EshuFetcher } from "./client";
import { loadRelationshipEdgesPage, loadRelationshipsCatalog } from "./relationshipsCatalog";

interface Deferred<T> {
  readonly promise: Promise<T>;
  readonly reject: (reason?: unknown) => void;
  readonly resolve: (value: T | PromiseLike<T>) => void;
}

function deferred<T>(): Deferred<T> {
  let reject: Deferred<T>["reject"] = () => undefined;
  let resolve: Deferred<T>["resolve"] = () => undefined;
  const promise = new Promise<T>((promiseResolve, promiseReject) => {
    reject = promiseReject;
    resolve = promiseResolve;
  });
  return { promise, reject, resolve };
}

function catalogResponse(
  totalEdges: number,
  extra: Readonly<Record<string, unknown>> = {},
): Response {
  return Response.json({
    data: {
      count: 1,
      layer_count: 1,
      limit: 100,
      offset: 0,
      total_edges: totalEdges,
      truncated: false,
      verb_count: 1,
      verbs: [
        {
          count: totalEdges,
          detail: "observed edges",
          evidence: "graph",
          layer: "code",
          verb: "CALLS",
        },
      ],
      ...extra,
    },
    error: null,
    truth: null,
  });
}

describe("loadRelationshipsCatalog", () => {
  it("coalesces only concurrent loads for one client and fetches fresh data after completion", async () => {
    const firstResponse = deferred<Response>();
    const fetcher = vi
      .fn<EshuFetcher>()
      .mockImplementationOnce(() => firstResponse.promise)
      .mockResolvedValueOnce(catalogResponse(9));
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    const first = loadRelationshipsCatalog(client);
    const replay = loadRelationshipsCatalog(client);

    expect(fetcher).toHaveBeenCalledTimes(1);
    firstResponse.resolve(catalogResponse(7));
    const [firstResult, replayResult] = await Promise.all([first, replay]);
    expect(replayResult).toBe(firstResult);
    expect(firstResult.totalEdges).toBe(7);

    const laterResult = await loadRelationshipsCatalog(client);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(laterResult.totalEdges).toBe(9);
    expect(laterResult).not.toBe(firstResult);
  });

  it("evicts a rejected load so concurrent callers share the error and a retry stays available", async () => {
    const failedResponse = deferred<Response>();
    const fetcher = vi
      .fn<EshuFetcher>()
      .mockImplementationOnce(() => failedResponse.promise)
      .mockResolvedValueOnce(catalogResponse(11));
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });
    const failure = new Error("catalog unavailable");

    const first = loadRelationshipsCatalog(client);
    const replay = loadRelationshipsCatalog(client);

    expect(fetcher).toHaveBeenCalledTimes(1);
    failedResponse.reject(failure);
    const [firstResult, replayResult] = await Promise.allSettled([first, replay]);
    expect(firstResult).toEqual({ status: "rejected", reason: failure });
    expect(replayResult).toEqual({ status: "rejected", reason: failure });

    await expect(loadRelationshipsCatalog(client)).resolves.toMatchObject({ totalEdges: 11 });
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("does not coalesce requests from different clients", async () => {
    const fetcher = vi.fn<EshuFetcher>().mockImplementation(async () => catalogResponse(5));
    const firstClient = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });
    const secondClient = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    await Promise.all([
      loadRelationshipsCatalog(firstClient),
      loadRelationshipsCatalog(secondClient),
    ]);

    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("isolates individual AbortSignals without poisoning sibling callers", async () => {
    const pending = deferred<Response>();
    const fetcher = vi.fn<EshuFetcher>().mockImplementationOnce(() => pending.promise);
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    const firstController = new AbortController();
    const secondController = new AbortController();

    const first = loadRelationshipsCatalog(client, {}, { signal: firstController.signal });
    const second = loadRelationshipsCatalog(client, {}, { signal: secondController.signal });

    expect(fetcher).toHaveBeenCalledTimes(1);
    firstController.abort();
    await expect(first).rejects.toThrow();

    pending.resolve(catalogResponse(13));
    await expect(second).resolves.toMatchObject({ totalEdges: 13 });
  });

  it("forwards limit and offset and normalizes offset pagination metadata", async () => {
    const fetcher = vi.fn<EshuFetcher>().mockResolvedValueOnce(
      catalogResponse(25, {
        count: 1,
        limit: 1,
        next_offset: 2,
        offset: 1,
        pagination: {
          current_page: 2,
          has_more: true,
          limit: 1,
          mode: "offset",
          returned: 1,
          total_count: 5,
          total_count_accuracy: "exact",
          total_pages: 5,
        },
        truncated: true,
        verb_count: 5,
      }),
    );
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    const res = await loadRelationshipsCatalog(client, { limit: 1, offset: 1 });
    const rawBody = fetcher.mock.calls[0]?.[1]?.body;
    const sentBody = JSON.parse(typeof rawBody === "string" ? rawBody : "{}") as Record<
      string,
      unknown
    >;
    expect(sentBody).toEqual({ limit: 1, offset: 1 });
    expect(res.truncated).toBe(true);
    expect(res.nextOffset).toBe(2);
    expect(res.pagination).toEqual({
      currentPage: 2,
      hasMore: true,
      limit: 1,
      mode: "offset",
      returned: 1,
      totalCount: 5,
      totalCountAccuracy: "exact",
      totalPages: 5,
    });
  });
});

describe("loadRelationshipEdgesPage", () => {
  it("forwards verb, limit, source_tool, cursor, and AbortSignal and normalizes cursor pagination", async () => {
    const fetcher = vi.fn<EshuFetcher>().mockResolvedValueOnce(
      Response.json({
        data: {
          count: 1,
          detail: "Workload or repository depends on another",
          edges: [
            {
              evidence: "terraform module dependency",
              source_id: "repository:stack-01",
              source_name: "stack-01",
              source_tool: "terraform",
              target_id: "repository:payments-api",
              target_name: "payments-api",
            },
          ],
          evidence: "Runtime dependency",
          has_more: true,
          layer: "runtime",
          limit: 25,
          next_cursor: "opaque-cursor-2",
          pagination: {
            current_page: 0,
            has_more: true,
            limit: 25,
            mode: "cursor",
            returned: 1,
            total_count: 2,
            total_count_accuracy: "lower_bound",
            total_pages: 1,
          },
          source_tool: "terraform",
          truncated: true,
          verb: "DEPENDS_ON",
        },
        error: null,
        truth: null,
      }),
    );
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });
    const controller = new AbortController();

    const res = await loadRelationshipEdgesPage(
      client,
      { cursor: "opaque-cursor-1", limit: 25, sourceTool: "terraform", verb: "DEPENDS_ON" },
      { signal: controller.signal },
    );

    const rawBody = fetcher.mock.calls[0]?.[1]?.body;
    const sentBody = JSON.parse(typeof rawBody === "string" ? rawBody : "{}") as Record<
      string,
      unknown
    >;
    expect(sentBody).toEqual({
      cursor: "opaque-cursor-1",
      limit: 25,
      source_tool: "terraform",
      verb: "DEPENDS_ON",
    });
    expect(res.hasMore).toBe(true);
    expect(res.nextCursor).toBe("opaque-cursor-2");
    expect(res.sourceTool).toBe("terraform");
    expect(res.pagination?.mode).toBe("cursor");
    expect(res.edges).toHaveLength(1);
  });
});
