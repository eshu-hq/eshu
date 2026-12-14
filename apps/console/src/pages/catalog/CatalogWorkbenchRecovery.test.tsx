// pages/catalog/CatalogWorkbenchRecovery.test.tsx
// Regression proofs for #12801:
//  - 2-hop cursor history stack (page 1 -> 2 -> 3 -> Previous -> 2 -> Previous -> 1)
//    on Correlations, Bulk CODEOWNERS, AND Single-repo CODEOWNERS 3-part rule cursor.
//  - resetDataOnReload clears stale rows under error alert on failed refetch.
//  - Cursor-preserving Retry preserves the active cursor on error recovery.
//  - Cross-tab URL filter cleanup clears tab-scoped query params on tab switch.

import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import type { EshuEnvelope } from "../../api/envelope";
import { demoModel } from "../../console/demoModel";
import { CatalogPage } from "../CatalogPage";

function ok<T>(data: T): EshuEnvelope<T> {
  return {
    data,
    error: null,
    truth: {
      basis: "test",
      capability: "test",
      freshness: { state: "fresh" },
      level: "exact",
      profile: "production",
    },
  };
}

function makeClient(handler: (path: string) => Promise<EshuEnvelope<unknown>>): EshuApiClient {
  return {
    baseUrl: "/eshu-api/",
    get: vi.fn((path: string) => handler(path)),
    post: vi.fn(),
    request: vi.fn(),
  } as unknown as EshuApiClient;
}

function LocationProbe(): React.JSX.Element {
  const loc = useLocation();
  return <output data-testid="location-search">{loc.search}</output>;
}

describe("Catalog workbench recovery, 2-hop cursor stacks, and URL cleanup", () => {
  it("supports 2-hop cursor stack, stale-row clearing on error, and cursor-preserving Retry on Correlations", async () => {
    let failPage2Once = true;
    const requestedCursors: (string | null)[] = [];
    const client = makeClient(async (path) => {
      const url = new URL(path, "http://localhost");
      const cursor = url.searchParams.get("after_correlation_id");
      requestedCursors.push(cursor);
      if (cursor === "c-1" && failPage2Once) {
        failPage2Once = false;
        throw new Error("correlations page 2 failed");
      }
      if (!cursor) {
        return ok({
          correlations: [
            {
              correlation_id: "c-1",
              display_name: "Corr Page 1",
              entity_ref: "component:default/p1",
              outcome: "exact",
              provider: "backstage",
              repository_id: "repository:r1",
            },
          ],
          count: 1,
          limit: 1,
          next_cursor: { after_correlation_id: "c-1" },
          truncated: true,
        });
      }
      if (cursor === "c-1") {
        return ok({
          correlations: [
            {
              correlation_id: "c-2",
              display_name: "Corr Page 2",
              entity_ref: "component:default/p2",
              outcome: "derived",
              provider: "backstage",
              repository_id: "repository:r1",
            },
          ],
          count: 1,
          limit: 1,
          next_cursor: { after_correlation_id: "c-2" },
          truncated: true,
        });
      }
      return ok({
        correlations: [
          {
            correlation_id: "c-3",
            display_name: "Corr Page 3",
            entity_ref: "component:default/p3",
            outcome: "exact",
            provider: "backstage",
            repository_id: "repository:r1",
          },
        ],
        count: 1,
        limit: 1,
        truncated: false,
      });
    });

    render(
      <MemoryRouter
        initialEntries={["/catalog?tab=correlations&repository_id=repository:r1&limit=1"]}
      >
        <CatalogPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("button", { name: /Corr Page 1/i })).toBeInTheDocument();

    // Advance to page 2 -> fails once -> stale Page 1 row must disappear under alert
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("correlations page 2 failed");
    expect(screen.queryByRole("button", { name: /Corr Page 1/i })).not.toBeInTheDocument();

    // Retry preserves cursor c-1 and loads Page 2
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("button", { name: /Corr Page 2/i })).toBeInTheDocument();

    // Advance to page 3, then walk back 2 hops: page 3 -> page 2 -> page 1
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("button", { name: /Corr Page 3/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByRole("button", { name: /Corr Page 2/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByRole("button", { name: /Corr Page 1/i })).toBeInTheDocument();
    expect(requestedCursors).toEqual([null, "c-1", "c-1", "c-2", "c-1", null]);
  });

  it("supports 2-hop cursor stacks, stale-row clearing, and cursor-preserving Retry on Bulk CODEOWNERS and single-repo 3-part rule cursor", async () => {
    let failBulkPage2Once = true;
    let failRulesPage2Once = true;
    const bulkCursors: (string | null)[] = [];
    const ruleCursors: (string | null)[] = [];

    const client = makeClient(async (path) => {
      const url = new URL(path, "http://localhost");
      const singleRepo = url.searchParams.get("repository_id");
      if (singleRepo) {
        const afterOrder = url.searchParams.get("after_order_index");
        const afterPattern = url.searchParams.get("after_pattern");
        const afterRef = url.searchParams.get("after_ref");
        ruleCursors.push(
          afterOrder ? `${afterOrder}|${afterPattern ?? ""}|${afterRef ?? ""}` : null,
        );
        if (afterOrder === "0" && failRulesPage2Once) {
          failRulesPage2Once = false;
          throw new Error("rules page 2 failed");
        }
        if (!afterOrder) {
          return ok({
            count: 1,
            default_owners: ["@sample/a"],
            effective_owner: { owner_ref: "@sample/a", source: "codeowners" },
            limit: 1,
            next_cursor: { after_order_index: 0, after_pattern: "*", after_ref: "@sample/a" },
            ownership: [
              { order_index: 0, owner_ref: "@sample/a", pattern: "*", source_path: "CODEOWNERS" },
            ],
            repository_id: singleRepo,
            truncated: true,
          });
        }
        if (afterOrder === "0") {
          return ok({
            count: 1,
            default_owners: ["@sample/a"],
            effective_owner: { owner_ref: "@sample/a", source: "codeowners" },
            limit: 1,
            next_cursor: { after_order_index: 1, after_pattern: "/a/**", after_ref: "@sample/b" },
            ownership: [
              {
                order_index: 1,
                owner_ref: "@sample/b",
                pattern: "/a/**",
                source_path: "CODEOWNERS",
              },
            ],
            repository_id: singleRepo,
            truncated: true,
          });
        }
        return ok({
          count: 1,
          default_owners: ["@sample/a"],
          effective_owner: { owner_ref: "@sample/a", source: "codeowners" },
          limit: 1,
          ownership: [
            { order_index: 2, owner_ref: "@sample/c", pattern: "/b/**", source_path: "CODEOWNERS" },
          ],
          repository_id: singleRepo,
          truncated: false,
        });
      }

      const cursor = url.searchParams.get("after_repository_id");
      bulkCursors.push(cursor);
      if (cursor === "repository:r1" && failBulkPage2Once) {
        failBulkPage2Once = false;
        throw new Error("bulk page 2 failed");
      }
      if (!cursor) {
        return ok({
          count: 1,
          limit: 1,
          next_cursor: { after_repository_id: "repository:r1" },
          repositories: [
            {
              default_owners: ["@sample/a"],
              has_codeowners: true,
              path_override_owners: [],
              repository_id: "repository:r1",
              repository_name: "repo-one",
              rule_count: 3,
            },
          ],
          truncated: true,
        });
      }
      if (cursor === "repository:r1") {
        return ok({
          count: 1,
          limit: 1,
          next_cursor: { after_repository_id: "repository:r2" },
          repositories: [
            {
              default_owners: ["@sample/b"],
              has_codeowners: true,
              path_override_owners: [],
              repository_id: "repository:r2",
              repository_name: "repo-two",
              rule_count: 1,
            },
          ],
          truncated: true,
        });
      }
      return ok({
        count: 1,
        limit: 1,
        repositories: [
          {
            default_owners: ["@sample/c"],
            has_codeowners: true,
            path_override_owners: [],
            repository_id: "repository:r3",
            repository_name: "repo-three",
            rule_count: 1,
          },
        ],
        truncated: false,
      });
    });

    render(
      <MemoryRouter initialEntries={["/catalog?tab=codeowners&limit=1"]}>
        <CatalogPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("button", { name: /repo-one/i })).toBeInTheDocument();
    const inspector = screen.getByTestId("catalog-codeowners-inspector");
    expect(await within(inspector).findByText("*")).toBeInTheDocument();

    // Exercise 2-hop cursor stack + error recovery inside single-repo rules inspector
    fireEvent.click(within(inspector).getByRole("button", { name: "Next rules page" }));
    expect(await within(inspector).findByRole("alert")).toHaveTextContent("rules page 2 failed");
    expect(within(inspector).queryByText("*")).not.toBeInTheDocument();
    expect(within(inspector).getByRole("button", { name: "Previous rules page" })).toBeEnabled();

    fireEvent.click(within(inspector).getByRole("button", { name: "Retry" }));
    expect(await within(inspector).findByText("/a/**")).toBeInTheDocument();

    fireEvent.click(within(inspector).getByRole("button", { name: "Next rules page" }));
    expect(await within(inspector).findByText("/b/**")).toBeInTheDocument();

    fireEvent.click(within(inspector).getByRole("button", { name: "Previous rules page" }));
    expect(await within(inspector).findByText("/a/**")).toBeInTheDocument();

    fireEvent.click(within(inspector).getByRole("button", { name: "Previous rules page" }));
    expect(await within(inspector).findByText("*")).toBeInTheDocument();
    expect(ruleCursors).toEqual([
      null,
      "0|*|@sample/a",
      "0|*|@sample/a",
      "1|/a/**|@sample/b",
      "0|*|@sample/a",
      null,
    ]);

    // Now exercise 2-hop cursor stack + error recovery on Bulk CODEOWNERS table
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("bulk page 2 failed");
    expect(screen.queryByRole("button", { name: /repo-one/i })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("button", { name: /repo-two/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("button", { name: /repo-three/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByRole("button", { name: /repo-two/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByRole("button", { name: /repo-one/i })).toBeInTheDocument();
    expect(bulkCursors).toEqual([
      null,
      "repository:r1",
      "repository:r1",
      "repository:r2",
      "repository:r1",
      null,
    ]);
  });

  it("clears tab-scoped query params when switching tabs", () => {
    render(
      <MemoryRouter
        initialEntries={[
          "/catalog?tab=correlations&repository_id=repository:checkout-service&outcome=exact&limit=10",
        ]}
      >
        <CatalogPage model={demoModel} />
        <LocationProbe />
      </MemoryRouter>,
    );

    expect(screen.getByTestId("location-search")).toHaveTextContent(
      "?tab=correlations&repository_id=repository:checkout-service&outcome=exact&limit=10",
    );

    fireEvent.click(screen.getByRole("tab", { name: "CODEOWNERS" }));
    expect(screen.getByTestId("location-search")).toHaveTextContent("?tab=codeowners");

    fireEvent.click(screen.getByRole("tab", { name: "Catalog" }));
    expect(screen.getByTestId("location-search")).toHaveTextContent("");
  });

  it("paginates Tab 1 catalog via GET /api/v0/catalog limit/offset, clears stale rows on error, and preserves offset on Retry", async () => {
    let failOffset2Once = true;
    const requestedOffsets: (string | null)[] = [];
    const client = makeClient(async (path) => {
      const url = new URL(path, "http://localhost");
      const offset = url.searchParams.get("offset");
      requestedOffsets.push(offset);
      if (offset === "2" && failOffset2Once) {
        failOffset2Once = false;
        throw new Error("catalog page 2 failed");
      }
      if (offset === "0") {
        return ok({
          count: 2,
          limit: 2,
          next_offset: 2,
          offset: 0,
          services: [
            { id: "w:1", kind: "service", name: "svc-page-1a", repo_name: "r1" },
            { id: "w:2", kind: "service", name: "svc-page-1b", repo_name: "r2" },
          ],
          truncated: true,
          workloads: [
            { id: "w:1", kind: "service", name: "svc-page-1a", repo_name: "r1" },
            { id: "w:2", kind: "service", name: "svc-page-1b", repo_name: "r2" },
          ],
          workloads_truncated: true,
        });
      }
      return ok({
        count: 1,
        limit: 2,
        offset: 2,
        services: [{ id: "w:3", kind: "service", name: "svc-page-2a", repo_name: "r3" }],
        truncated: false,
        workloads: [{ id: "w:3", kind: "service", name: "svc-page-2a", repo_name: "r3" }],
        workloads_truncated: false,
      });
    });

    render(
      <MemoryRouter initialEntries={["/catalog?limit=2&offset=0"]}>
        <CatalogPage client={client} model={demoModel} />
        <LocationProbe />
      </MemoryRouter>,
    );

    expect(await screen.findByText("svc-page-1a")).toBeInTheDocument();
    expect(screen.getByText("2+ entries")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("catalog page 2 failed");
    expect(screen.queryByText("svc-page-1a")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("svc-page-2a")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("svc-page-1a")).toBeInTheDocument();
    expect(requestedOffsets).toEqual(["0", "2", "2", "0"]);

    // Selecting "All loaded" clears limit/offset and returns cleanly to the snapshot view
    fireEvent.change(screen.getByLabelText("Catalog page size"), { target: { value: "" } });
    expect(screen.getByTestId("location-search")).toHaveTextContent("");
    expect(screen.getByText("checkout-service")).toBeInTheDocument();
    expect(screen.queryByText("svc-page-1a")).not.toBeInTheDocument();
  });

  it("blocks deep-linked CODEOWNERS queries with >100 repository_ids instead of truncating silently", () => {
    const get = vi.fn();
    const client = {
      baseUrl: "/eshu-api/",
      get,
      post: vi.fn(),
      request: vi.fn(),
    } as unknown as EshuApiClient;
    const ids101 = Array.from({ length: 101 }, (_, i) => `repository:r-${i}`).join(",");

    render(
      <MemoryRouter initialEntries={[`/catalog?tab=codeowners&repository_ids=${ids101}`]}>
        <CatalogPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    expect(
      screen.getByText("repository_ids must contain at most 100 repositories"),
    ).toBeInTheDocument();
    expect(get).not.toHaveBeenCalled();
  });
});
