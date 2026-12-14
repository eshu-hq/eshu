// e2e/mockApiRelationships.test.ts
import type { Route } from "playwright";
import { describe, expect, it } from "vitest";

import { handleRelationshipsRoute } from "./mockApiRelationships.ts";

interface FulfilledResponse {
  readonly status: number;
  readonly body: unknown;
}

function makeStubRoute(rawBody: string | null): {
  readonly route: Route;
  readonly getResponse: () => FulfilledResponse | null;
} {
  let response: FulfilledResponse | null = null;
  const route = {
    fulfill: async (opts: { readonly status?: number; readonly body?: string }) => {
      response = {
        body: opts.body ? JSON.parse(opts.body) : null,
        status: opts.status ?? 200,
      };
    },
    request: () => ({
      postData: () => rawBody,
      postDataJSON: () => (rawBody ? JSON.parse(rawBody) : null),
    }),
  } as unknown as Route;
  return { getResponse: () => response, route };
}

describe("handleRelationshipsRoute", () => {
  it("ignores non-matching paths and methods", async () => {
    const stub = makeStubRoute(null);
    expect(await handleRelationshipsRoute(stub.route, "/api/v0/relationships/catalog", "GET")).toBe(
      false,
    );
    expect(await handleRelationshipsRoute(stub.route, "/api/v0/repositories", "POST")).toBe(false);
    expect(stub.getResponse()).toBeNull();
  });

  it("serves paginated catalog and keyset-paginated edges with Go validation parity", async () => {
    const catStub = makeStubRoute(JSON.stringify({ limit: 5, offset: 0 }));
    expect(
      await handleRelationshipsRoute(catStub.route, "/api/v0/relationships/catalog", "POST"),
    ).toBe(true);
    const catRes = catStub.getResponse();
    expect(catRes?.status).toBe(200);
    const catData = (catRes?.body as { data: Record<string, unknown> }).data;
    expect((catData.verbs as unknown[]).length).toBe(5);
    expect(catData.truncated).toBe(true);
    expect(catData.next_offset).toBe(5);

    const edgeStub = makeStubRoute(
      JSON.stringify({ limit: 10, source_tool: "terraform", verb: "DEPENDS_ON" }),
    );
    expect(
      await handleRelationshipsRoute(edgeStub.route, "/api/v0/relationships/edges", "POST"),
    ).toBe(true);
    const edgeRes = edgeStub.getResponse();
    expect(edgeRes?.status).toBe(200);
    const edgeData = (edgeRes?.body as { data: Record<string, unknown> }).data;
    expect((edgeData.edges as unknown[]).length).toBe(10);
    expect(edgeData.has_more).toBe(true);
    expect(typeof edgeData.next_cursor).toBe("string");

    const badJsonStub = makeStubRoute("{broken");
    expect(
      await handleRelationshipsRoute(badJsonStub.route, "/api/v0/relationships/edges", "POST"),
    ).toBe(true);
    expect(badJsonStub.getResponse()).toMatchObject({
      body: { detail: expect.stringMatching(/^invalid JSON:/), error: "Bad Request" },
      status: 400,
    });

    const badVerbStub = makeStubRoute(JSON.stringify({ verb: "UNKNOWN" }));
    expect(
      await handleRelationshipsRoute(badVerbStub.route, "/api/v0/relationships/edges", "POST"),
    ).toBe(true);
    expect(badVerbStub.getResponse()).toMatchObject({
      body: { detail: "unknown relationship verb", error: "Bad Request" },
      status: 400,
    });
  });
});
