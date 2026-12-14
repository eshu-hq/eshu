import { describe, expect, it } from "vitest";

import { demoRepositoriesWire } from "./demoFixtures";
import { isRepositoryWorkbenchPath, repositoryWorkbenchResponse } from "./demoRepositoryWorkbench";
import { REPOSITORY_WORKBENCH_PATH } from "./demoRouter";

const REPOS = demoRepositoriesWire();

function okData(path: string, query: string): Record<string, unknown> {
  const result = repositoryWorkbenchResponse(path, new URLSearchParams(query), REPOS);
  if (result === null || result.status !== 200) {
    throw new Error(`expected 200 for ${path}?${query}, got ${JSON.stringify(result)}`);
  }
  return result.data as Record<string, unknown>;
}

describe("repository workbench double", () => {
  it("keeps the router guard and the responder guard in lockstep", () => {
    const paths = [
      "/api/v0/repositories",
      "/api/v0/repositories/language-inventory",
      "/api/v0/repositories/by-language",
      "/api/v0/repositories/by-language/count",
      "/api/v0/repository/manifest-dependencies",
      "/api/v0/repositories/repository%3Acheckout-service/tree",
      "/api/v0/repositories/repository%3Acheckout-service/deployed-infrastructure",
      "/api/v0/repositories/repository%3Acheckout-service/stats",
      "/api/v0/repositories/repository%3Acheckout-service/story",
      "/api/v0/repositories/repository%3Acheckout-service/freshness",
      "/api/v0/repositories/a/b/tree",
    ];
    for (const path of paths) {
      expect(REPOSITORY_WORKBENCH_PATH.test(path), path).toBe(isRepositoryWorkbenchPath(path));
    }
    expect(isRepositoryWorkbenchPath("/api/v0/repositories/x/stats")).toBe(false);
  });

  it("pages the repository list by limit/offset with total and Go bounds", () => {
    const first = okData("/api/v0/repositories", "limit=1&offset=0");
    expect(first).toMatchObject({ count: 1, total: REPOS.length, truncated: true, next_offset: 1 });
    const last = okData("/api/v0/repositories", "limit=1&offset=1");
    expect(last.truncated).toBe(false);
    expect(last).not.toHaveProperty("next_offset");
    const bad = repositoryWorkbenchResponse(
      "/api/v0/repositories",
      new URLSearchParams("limit=501"),
      REPOS,
    );
    expect(bad?.status).toBe(400);
  });

  it("pages the language inventory with an explicit last-page signal", () => {
    const first = okData("/api/v0/repositories/language-inventory", "limit=25&offset=0");
    expect((first.languages as unknown[]).length).toBe(25);
    expect(first.next_offset).toBe(25);
    const second = okData("/api/v0/repositories/language-inventory", "limit=25&offset=25");
    expect(second.truncated).toBe(false);
    expect(second).not.toHaveProperty("next_offset");
  });

  it("requires a language and expands families on by-language", () => {
    const missing = repositoryWorkbenchResponse(
      "/api/v0/repositories/by-language",
      new URLSearchParams(""),
      REPOS,
    );
    expect(missing).toMatchObject({ status: 400, message: "language is required" });
    const ts = okData("/api/v0/repositories/by-language", "language=typescript&limit=25");
    expect(ts.normalized_languages).toEqual(["typescript", "tsx"]);
    expect((ts.repositories as unknown[]).length).toBeGreaterThan(0);
  });

  it("walks manifest dependencies by keyset pair with no duplicates and rejects half cursors", () => {
    const id = "repository:checkout-service";
    const seen = new Set<string>();
    let query = `repository_id=${encodeURIComponent(id)}&limit=20`;
    for (let hop = 0; hop < 5; hop += 1) {
      const page = okData("/api/v0/repository/manifest-dependencies", query);
      for (const row of page.dependencies as { fact_id: string }[]) {
        expect(seen.has(row.fact_id)).toBe(false);
        seen.add(row.fact_id);
      }
      const cursor = page.next_cursor as
        | { after_observed_at: string; after_fact_id: string }
        | undefined;
      if (!cursor) {
        expect(page.truncated).toBe(false);
        break;
      }
      query = `repository_id=${encodeURIComponent(id)}&limit=20&after_observed_at=${encodeURIComponent(cursor.after_observed_at)}&after_fact_id=${encodeURIComponent(cursor.after_fact_id)}`;
    }
    expect(seen.size).toBe(48);
    const half = repositoryWorkbenchResponse(
      "/api/v0/repository/manifest-dependencies",
      new URLSearchParams("repository_id=r&after_fact_id=f1"),
      REPOS,
    );
    expect(half?.status).toBe(400);
  });

  it("pages deployed infrastructure by opaque cursor and rejects a foreign cursor", () => {
    const base = "/api/v0/repositories/repository%3Acheckout-service/deployed-infrastructure";
    const first = okData(base, "limit=25");
    expect((first.items as unknown[]).length).toBe(25);
    const cursor = String(first.next_cursor);
    const second = okData(base, `limit=25&cursor=${encodeURIComponent(cursor)}`);
    expect((second.items as unknown[]).length).toBe(8);
    expect(second).not.toHaveProperty("next_cursor");
    const foreign = repositoryWorkbenchResponse(
      "/api/v0/repositories/repository%3Apayments-api/deployed-infrastructure",
      new URLSearchParams(`cursor=${encodeURIComponent(cursor)}`),
      REPOS,
    );
    expect(foreign?.status).toBe(400);
  });

  it("pages a large tree directory by cursor and falls through for unknown repositories", () => {
    const base = "/api/v0/repositories/repository%3Acheckout-service/tree";
    const page = okData(base, "path=internal&limit=200");
    expect((page.entries as unknown[]).length).toBe(200);
    expect(page.truncated).toBe(true);
    expect(typeof page.next_cursor).toBe("string");
    expect(
      repositoryWorkbenchResponse(
        "/api/v0/repositories/repository%3Aunknown/tree",
        new URLSearchParams(""),
        REPOS,
      ),
    ).toBeNull();
  });

  it("uses only synthetic identifiers", () => {
    const infra = okData(
      "/api/v0/repositories/repository%3Acheckout-service/deployed-infrastructure",
      "limit=200",
    );
    const accounts = new Set(
      (infra.items as { account_id?: string }[]).map((item) => item.account_id ?? "000000000000"),
    );
    expect([...accounts]).toEqual(["000000000000"]);
  });
});
