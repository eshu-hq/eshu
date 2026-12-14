import type { Route } from "playwright";
import { describe, expect, it } from "vitest";

import { E2E_REPOSITORIES, handleRepositoriesRoute } from "./mockApiRepositories.ts";

interface Fulfilled {
  readonly status: number;
  readonly body: { data: Record<string, unknown> | null; error: { message: string } | null };
}

function fakeRoute(): { route: Route; fulfilled: Fulfilled[] } {
  const fulfilled: Fulfilled[] = [];
  const route = {
    fulfill: async (init: { status: number; body: string }) => {
      fulfilled.push({ status: init.status, body: JSON.parse(init.body) as Fulfilled["body"] });
    },
  } as unknown as Route;
  return { route, fulfilled };
}

async function serve(path: string, query = "", method = "GET") {
  const { route, fulfilled } = fakeRoute();
  const handled = await handleRepositoriesRoute(route, path, method, new URLSearchParams(query));
  return { handled, response: fulfilled[0] };
}

describe("mockApiRepositories wire fidelity", () => {
  it("pages the boot catalog by limit/offset with an explicit last-page signal", async () => {
    const first = await serve("/api/v0/repositories", "limit=4&offset=0");
    expect(first.handled).toBe(true);
    expect(first.response?.status).toBe(200);
    expect(first.response?.body.data).toMatchObject({
      count: 4,
      total: E2E_REPOSITORIES.length,
      truncated: true,
      next_offset: 4,
    });
    const last = await serve("/api/v0/repositories", "limit=4&offset=4");
    expect(last.response?.body.data?.truncated).toBe(false);
    expect(last.response?.body.data).not.toHaveProperty("next_offset");
  });

  it("serves the language inventory as an offset page, not a bare array", async () => {
    const res = await serve("/api/v0/repositories/language-inventory", "limit=25&offset=0");
    expect(res.response?.status).toBe(200);
    expect(Array.isArray(res.response?.body.data?.languages)).toBe(true);
    expect(res.response?.body.data?.next_offset).toBe(25);
  });

  it("returns the Go validation error envelope for bad paging input", async () => {
    const res = await serve(
      "/api/v0/repository/manifest-dependencies",
      "repository_id=r&after_fact_id=f",
    );
    expect(res.response?.status).toBe(400);
    expect(res.response?.body.data).toBeNull();
    expect(res.response?.body.error?.message).toBeTruthy();
  });

  it("leaves non-GET methods and other routes to the rest of the mock", async () => {
    expect((await serve("/api/v0/repositories", "", "POST")).handled).toBe(false);
    expect((await serve("/api/v0/services")).handled).toBe(false);
    expect((await serve("/api/v0/repositories/repository%3Anot-in-fixture/tree")).handled).toBe(
      false,
    );
  });

  it("uses only synthetic fixture hosts", () => {
    for (const repo of E2E_REPOSITORIES) {
      expect(String(repo.remote_url)).toMatch(/^https:\/\/git\.example\.test\//);
    }
  });
});
