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

  it("keeps a plain error body without a code as a bare status error", async () => {
    const fetcher = async (): Promise<Response> =>
      Response.json({ error: "Not Found", detail: "ref not found" }, { status: 404 });
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    const error = await client
      .get("/api/v0/repositories/repo-1/tree?ref=nope")
      .then(() => null)
      .catch((e: unknown) => e);

    expect(error).toBeInstanceOf(EshuApiHttpError);
    expect((error as EshuApiHttpError).error).toBeNull();
    expect((error as EshuApiHttpError).message).toBe("Eshu API request failed with HTTP 404");
  });
});
