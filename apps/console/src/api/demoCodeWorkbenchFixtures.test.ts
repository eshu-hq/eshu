import { describe, expect, it } from "vitest";

import { demoCodeWorkbenchResponse } from "./demoCodeWorkbenchFixtures";

const noParams = new URLSearchParams();

describe("demoCodeWorkbenchFixtures", () => {
  it("returns paginated call chains and Go-exact validation errors", () => {
    const ok = demoCodeWorkbenchResponse("/api/v0/code/call-chain", "POST", noParams, {
      end: "chargeCard",
      limit: 5,
      offset: 0,
      start: "handleCheckout",
    });
    expect(ok?.error).toBeUndefined();
    const data = ok?.data as { chains: unknown[]; next_offset: number | null };
    expect(data.chains).toHaveLength(5);
    expect(data.next_offset).toBe(5);

    const page2 = demoCodeWorkbenchResponse("/api/v0/code/call-chain", "POST", noParams, {
      end: "chargeCard",
      limit: 5,
      offset: 5,
      start: "handleCheckout",
    });
    const data2 = page2?.data as { chains: { chain: { name: string }[] }[] };
    expect(data2.chains[0]?.chain[1]?.name).toBe("step6");

    const bad = demoCodeWorkbenchResponse("/api/v0/code/call-chain", "POST", noParams, {
      end: "chargeCard",
    });
    expect(bad?.error?.message).toBe("start or start_entity_id is required");
    const badOffset = demoCodeWorkbenchResponse("/api/v0/code/call-chain", "POST", noParams, {
      end: "b",
      offset: 1001,
      start: "a",
    });
    expect(badOffset?.error?.message).toBe("offset must be <= 1000");
  });

  it("validates compare, route callers, divergence, flow, and hints like Go", () => {
    expect(
      demoCodeWorkbenchResponse("/api/v0/code/call-chain/compare", "POST", noParams, {
        end: "b",
        start: "a",
      })?.error?.message,
    ).toBe("repo_id is required");
    expect(
      demoCodeWorkbenchResponse("/api/v0/code/routes/callers", "POST", noParams, {
        repo_id: "repository:r1",
      })?.error?.message,
    ).toBe("path is required");
    expect(
      demoCodeWorkbenchResponse("/api/v0/code/routes/callers", "POST", noParams, {
        path: "/api/a",
      })?.error?.message,
    ).toBe("repo_id, service_id, or service_name is required");
    expect(
      demoCodeWorkbenchResponse("/api/v0/code/divergence/findings", "POST", noParams, {
        kind: "nope",
        repo_id: "repository:r1",
      })?.error?.message,
    ).toContain("kind must be one of");
    expect(
      demoCodeWorkbenchResponse("/api/v0/code/divergence/investigate", "POST", noParams, {
        kind: "exact",
        repo_id: "repository:r1",
      })?.error?.message,
    ).toBe("fingerprint is required");
    expect(
      demoCodeWorkbenchResponse("/api/v0/code/flow/cfg-summary", "POST", noParams, {})?.error
        ?.message,
    ).toBe("repo_id is required");
    expect(
      demoCodeWorkbenchResponse("/api/v0/semantic/code-hints", "GET", noParams, null)?.error
        ?.message,
    ).toContain("semantic evidence reads require");
    expect(
      demoCodeWorkbenchResponse(
        "/api/v0/semantic/code-hints",
        "GET",
        new URLSearchParams("repo=repository:r1&limit=0"),
        null,
      )?.error?.message,
    ).toBe("limit must be an integer between 1 and 200");
    expect(
      demoCodeWorkbenchResponse(
        "/api/v0/semantic/code-hints",
        "GET",
        new URLSearchParams("repo=repository:r1&cursor=-1"),
        null,
      )?.error?.message,
    ).toBe("cursor must be a non-negative integer offset");
  });

  it("paginates divergence findings, flow rows, and hint cursors", () => {
    const findings = demoCodeWorkbenchResponse(
      "/api/v0/code/divergence/findings",
      "POST",
      noParams,
      { limit: 25, offset: 0, repo_id: "repository:checkout-service" },
    );
    const findData = findings?.data as { findings: unknown[]; next_offset: number | null };
    expect(findData.findings).toHaveLength(25);
    expect(findData.next_offset).toBe(25);

    const flow = demoCodeWorkbenchResponse("/api/v0/code/flow/taint-path", "POST", noParams, {
      limit: 25,
      offset: 25,
      repo_id: "repository:checkout-service",
    });
    const flowData = flow?.data as { paths: unknown[] };
    expect(flowData.paths).toHaveLength(5);

    const hints = demoCodeWorkbenchResponse(
      "/api/v0/semantic/code-hints",
      "GET",
      new URLSearchParams("repo=repository:checkout-service&limit=25"),
      null,
    );
    const hintData = hints?.data as {
      code_hints: Record<string, unknown>[];
      next_cursor?: string;
    };
    expect(hintData.code_hints).toHaveLength(25);
    expect(hintData.code_hints[0]?.["payload"]).toBeUndefined();
    expect((hintData.code_hints[0]?.["subject"] as Record<string, unknown>)?.["entity_id"]).toBe(
      "content-entity:demo:hint-1",
    );
    expect(hintData.next_cursor).toBe("25");

    const unsupported = demoCodeWorkbenchResponse(
      "/api/v0/code/flow/cfg-summary",
      "POST",
      noParams,
      { language: "rust", repo_id: "repository:checkout-service" },
    );
    const unsupportedData = unsupported?.data as { coverage: { state: string } };
    expect(unsupportedData.coverage.state).toBe("unsupported");
  });

  it("rejects unknown JSON fields, enforces positive limits, and returns 404 on missing compare endpoints", () => {
    const unknown = demoCodeWorkbenchResponse("/api/v0/code/routes/callers", "POST", noParams, {
      extra_key: 1,
      path: "/api/a",
      repo_id: "repository:r1",
    });
    expect(unknown?.error?.message).toBe('invalid JSON: json: unknown field "extra_key"');

    const positiveLimitBodies: readonly {
      readonly body: Record<string, unknown>;
      readonly path: string;
    }[] = [
      {
        body: { end: "b", repo_id: "repository:r1", start: "a" },
        path: "/api/v0/code/call-chain/compare",
      },
      { body: { repo_id: "repository:r1" }, path: "/api/v0/code/divergence/findings" },
      { body: { repo_id: "repository:r1" }, path: "/api/v0/code/divergence/report" },
    ];
    for (const { body, path } of positiveLimitBodies) {
      for (const limit of [0, -1]) {
        const res = demoCodeWorkbenchResponse(path, "POST", noParams, {
          ...body,
          limit,
        });
        expect(res?.error?.message).toBe("limit must be >= 1");
      }
    }

    const compareMissing = demoCodeWorkbenchResponse(
      "/api/v0/code/call-chain/compare",
      "POST",
      noParams,
      { repo_id: "repository:r1", start: "alpha" },
    );
    expect(compareMissing?.error).toEqual({
      code: "not_found",
      message: 'call chain endpoint not found: "alpha" to "" in repository "repository:r1"',
    });
  });

  it("investigates a known fingerprint and reports unknown ones as not found", () => {
    const found = demoCodeWorkbenchResponse(
      "/api/v0/code/divergence/investigate",
      "POST",
      noParams,
      { fingerprint: "fp-demo-1", kind: "exact", repo_id: "repository:checkout-service" },
    );
    expect(found?.error).toBeUndefined();
    const missing = demoCodeWorkbenchResponse(
      "/api/v0/code/divergence/investigate",
      "POST",
      noParams,
      { fingerprint: "fp-missing", kind: "exact", repo_id: "repository:checkout-service" },
    );
    expect(missing?.error).toEqual({ code: "not_found", message: "divergence finding not found" });
  });
});
