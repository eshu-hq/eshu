import { describe, expect, it } from "vitest";

import { buildCodeWorkbenchResponse } from "./mockApiCodeWorkbench.ts";

describe("mockApiCodeWorkbench wire fidelity", () => {
  it("builds paginated call-chain and route-caller responses", () => {
    const chain = buildCodeWorkbenchResponse(
      "/api/v0/code/call-chain",
      "POST",
      new URLSearchParams(),
      {
        end: "chargeCard",
        limit: 5,
        offset: 0,
        start: "handleCheckout",
      },
    );
    expect(chain?.status).toBe(200);
    if (chain?.status !== 200) return;
    expect((chain.data.chains as unknown[]).length).toBe(5);
    expect(chain.data.next_offset).toBe(5);

    const route = buildCodeWorkbenchResponse(
      "/api/v0/code/routes/callers",
      "POST",
      new URLSearchParams(),
      { limit: 25, offset: 0, path: "/api/checkout", repo_id: "repository:checkout-service" },
    );
    expect(route?.status).toBe(200);
    if (route?.status !== 200) return;
    expect(route.data.status).toBe("complete");
    expect((route.data.callers as unknown[]).length).toBeGreaterThan(0);
  });

  it("answers Go-exact 400 messages", () => {
    const compare = buildCodeWorkbenchResponse(
      "/api/v0/code/call-chain/compare",
      "POST",
      new URLSearchParams(),
      { cross_repo: true, end: "b", repo_id: "repository:r1", start: "a" },
    );
    expect(compare?.status).toBe(400);
    if (compare?.status === 400) {
      expect(compare.error).toBe(
        "cross_repo compare is not supported; scope both entities to repo_id",
      );
    }
    const hints = buildCodeWorkbenchResponse(
      "/api/v0/semantic/code-hints",
      "GET",
      new URLSearchParams(),
      null,
    );
    expect(hints?.status).toBe(400);
    if (hints?.status === 400) {
      expect(hints.error).toContain("semantic evidence reads require");
    }
    const flow = buildCodeWorkbenchResponse(
      "/api/v0/code/flow/pdg-summary",
      "POST",
      new URLSearchParams(),
      { repo_id: "repository:r1", offset: 10001 },
    );
    expect(flow?.status).toBe(400);
    if (flow?.status === 400) {
      expect(flow.error).toBe("offset must be <= 10000");
    }
  });

  it("paginates divergence findings and hint cursors", () => {
    const findings = buildCodeWorkbenchResponse(
      "/api/v0/code/divergence/findings",
      "POST",
      new URLSearchParams(),
      { limit: 25, offset: 25, repo_id: "repository:checkout-service" },
    );
    expect(findings?.status).toBe(200);
    if (findings?.status !== 200) return;
    expect((findings.data.findings as unknown[]).length).toBe(5);

    const hints = buildCodeWorkbenchResponse(
      "/api/v0/semantic/code-hints",
      "GET",
      new URLSearchParams("repo=repository:checkout-service&limit=25&cursor=25"),
      null,
    );
    expect(hints?.status).toBe(200);
    if (hints?.status !== 200) return;
    expect((hints.data.code_hints as unknown[]).length).toBe(5);
    expect(hints.data.next_cursor).toBeUndefined();
  });
});
