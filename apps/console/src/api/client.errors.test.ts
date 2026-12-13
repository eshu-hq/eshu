// api/client.errors.test.ts
// Structured error preservation for non-2xx responses (#12492), split out of
// client.test.ts to keep that file under the 500-line cap.
import { describe, expect, it } from "vitest";

import { EshuApiClient, EshuApiHttpError } from "./client";

describe("EshuApiClient structured errors", () => {
  it("preserves error.details from a structured error envelope", async () => {
    const fetcher = async (): Promise<Response> =>
      Response.json(
        {
          data: null,
          error: {
            code: "ref_not_indexed",
            message: "selected ref is not indexed",
            capability: "platform_impact.context_overview",
            details: {
              requested_ref: "main",
              requested_ref_head_sha: "def456",
              indexed_ref: "abc123",
            },
          },
          truth: null,
        },
        { status: 409 },
      );
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    const error = await client
      .get("/api/v0/repositories/repo-1/tree?ref=main")
      .then(() => null)
      .catch((e: unknown) => e);

    expect(error).toBeInstanceOf(EshuApiHttpError);
    expect((error as EshuApiHttpError).status).toBe(409);
    expect((error as EshuApiHttpError).error?.code).toBe("ref_not_indexed");
    expect((error as EshuApiHttpError).error?.details).toEqual({
      requested_ref: "main",
      requested_ref_head_sha: "def456",
      indexed_ref: "abc123",
    });
  });

  it("preserves a plain structured error body that carries a code", async () => {
    const fetcher = async (): Promise<Response> =>
      Response.json(
        {
          requested_ref: "main",
          indexed_ref: "abc123",
          code: "ref_not_indexed",
          error: "Conflict",
          detail: "selected ref is not indexed",
        },
        { status: 409 },
      );
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    const error = await client
      .get("/api/v0/repositories/repo-1/tree?ref=main")
      .then(() => null)
      .catch((e: unknown) => e);

    expect(error).toBeInstanceOf(EshuApiHttpError);
    expect((error as EshuApiHttpError).status).toBe(409);
    expect((error as EshuApiHttpError).error).toEqual({
      code: "ref_not_indexed",
      message: "selected ref is not indexed",
      details: { requested_ref: "main", indexed_ref: "abc123" },
    });
  });

  it("preserves plain Go WriteError detail without a code using a status-derived code", async () => {
    const notFoundClient = new EshuApiClient({
      baseUrl: "/eshu-api/",
      fetcher: async (): Promise<Response> =>
        Response.json({ error: "Not Found", detail: "ref not found" }, { status: 404 }),
    });

    const notFoundErr = await notFoundClient
      .get("/api/v0/repositories/repo-1/tree?ref=nope")
      .then(() => null)
      .catch((e: unknown) => e);

    expect(notFoundErr).toBeInstanceOf(EshuApiHttpError);
    expect((notFoundErr as EshuApiHttpError).status).toBe(404);
    expect((notFoundErr as EshuApiHttpError).error).toEqual({
      code: "not_found",
      message: "ref not found",
    });

    const badReqClient = new EshuApiClient({
      baseUrl: "/eshu-api/",
      fetcher: async (): Promise<Response> =>
        Response.json(
          { error: "Bad Request", detail: "limit must be between 1 and 200" },
          { status: 400 },
        ),
    });

    const badReqErr = await badReqClient
      .get("/api/v0/supply-chain/impact/findings?cve_id=CVE-2024-0001&limit=201")
      .then(() => null)
      .catch((e: unknown) => e);

    expect(badReqErr).toBeInstanceOf(EshuApiHttpError);
    expect((badReqErr as EshuApiHttpError).status).toBe(400);
    expect((badReqErr as EshuApiHttpError).error).toEqual({
      code: "invalid_argument",
      message: "limit must be between 1 and 200",
    });
  });

  it("keeps error bodies without a detail string as bare status errors", async () => {
    const fetcher = async (): Promise<Response> =>
      Response.json({ error: "Not Found" }, { status: 404 });
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    const error = await client
      .get("/api/v0/repositories/repo-1/tree?ref=nope")
      .then(() => null)
      .catch((e: unknown) => e);

    expect(error).toBeInstanceOf(EshuApiHttpError);
    expect((error as EshuApiHttpError).error).toBeNull();
    expect((error as EshuApiHttpError).message).toBe("Eshu API request failed with HTTP 404");
  });

  it("maps Go canonical status codes, http_N fallback, extra details, and trims explicit codes", async () => {
    const cases: ReadonlyArray<{
      readonly status: number;
      readonly body: Record<string, unknown>;
      readonly expected: { code: string; message: string; details?: Record<string, unknown> };
    }> = [
      {
        status: 401,
        body: { error: "Unauthorized", detail: "session expired" },
        expected: { code: "unauthenticated", message: "session expired" },
      },
      {
        status: 403,
        body: { error: "Forbidden", detail: "scope denied" },
        expected: { code: "permission_denied", message: "scope denied" },
      },
      {
        status: 429,
        body: { error: "Too Many Requests", detail: "rate limit exceeded", retry_after: 5 },
        expected: {
          code: "overloaded",
          message: "rate limit exceeded",
          details: { retry_after: 5 },
        },
      },
      {
        status: 422,
        body: { error: "Unprocessable Entity", detail: "bad filter", code: 422 },
        expected: { code: "http_422", message: "bad filter" },
      },
      {
        status: 409,
        body: { error: "Conflict", detail: "", code: "  ref_not_indexed  " },
        expected: { code: "ref_not_indexed", message: "", details: {} },
      },
    ];

    for (const c of cases) {
      const client = new EshuApiClient({
        baseUrl: "/eshu-api/",
        fetcher: async (): Promise<Response> => Response.json(c.body, { status: c.status }),
      });
      const err = await client
        .get("/api/v0/test")
        .then(() => null)
        .catch((e: unknown) => e);
      expect(err).toBeInstanceOf(EshuApiHttpError);
      expect((err as EshuApiHttpError).error).toEqual(c.expected);
    }

    // Hybrid body carrying `data` is treated as an envelope, not a plain WriteError.
    const hybridClient = new EshuApiClient({
      baseUrl: "/eshu-api/",
      fetcher: async (): Promise<Response> =>
        Response.json({ data: null, error: "Bad Request", detail: "ignored" }, { status: 400 }),
    });
    const hybridErr = await hybridClient
      .get("/api/v0/test")
      .then(() => null)
      .catch((e: unknown) => e);
    expect(hybridErr).toBeInstanceOf(EshuApiHttpError);
    expect((hybridErr as EshuApiHttpError).error).toBeNull();
  });
});
