import { describe, expect, it } from "vitest";

import { EshuApiClient } from "./client";

// post() must combine a caller AbortSignal with its per-request timeout, the
// same way get() and postJson() do, so a superseded drift read is cancelled
// on the wire instead of only being ignored (#12733).
describe("EshuApiClient.post caller signal", () => {
  it("aborts the request when the caller signal is already aborted", async () => {
    const requestSignals: AbortSignal[] = [];
    const fetcher = async (_input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      if (init?.signal instanceof AbortSignal) requestSignals.push(init.signal);
      return Response.json({ data: {}, error: null, truth: null });
    };
    const controller = new AbortController();
    controller.abort(new DOMException("scope changed", "AbortError"));
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    await client.post(
      "/api/v0/cloud/runtime-drift/findings",
      { scope_id: "aws:1" },
      {
        signal: controller.signal,
      },
    );

    expect(requestSignals).toHaveLength(1);
    expect(requestSignals[0]?.aborted).toBe(true);
  });

  it("keeps two-argument callers on the timeout-only signal", async () => {
    const requestSignals: AbortSignal[] = [];
    const fetcher = async (_input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      if (init?.signal instanceof AbortSignal) requestSignals.push(init.signal);
      return Response.json({ data: {}, error: null, truth: null });
    };
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    await client.post("/api/v0/cloud/runtime-drift/findings", { scope_id: "aws:1" });

    expect(requestSignals).toHaveLength(1);
    expect(requestSignals[0]?.aborted).toBe(false);
  });
});
