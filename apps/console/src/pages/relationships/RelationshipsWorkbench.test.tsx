// pages/relationships/RelationshipsWorkbench.test.tsx
// Regression proofs for #12817:
//  - Inactive tab issues ZERO network requests until activated.
//  - 2-hop keyset cursor stack (page 1 -> 2 -> 3 -> Previous -> 2 -> Previous -> 1)
//    on Sampled Edges with stale-row clearing on error and cursor-preserving Retry.
//  - Offset pagination + stale-row clearing + Retry on Relationship Catalog.
//  - Honest truncation disclosure and page-local endpoint filters on Sampled Edges.
//  - Router-free standalone rendering and keyboard tab navigation (Arrow/Home/End).
//  - URL query sync (?tab=, ?layer=, ?verb=, ?source_tool=) and Tab 1 -> Tab 2 handoff.

import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import type { EshuEnvelope } from "../../api/envelope";
import { demoModel } from "../../console/demoModel";
import { emptyConsoleModel } from "../../console/liveModel";
import type { ConsoleModel } from "../../console/types";
import { RelationshipsPage } from "../RelationshipsPage";

function liveModel(): ConsoleModel {
  const base = emptyConsoleModel();
  return { ...base, runtime: { ...base.runtime, repositories: 42 } };
}

function ok<T>(data: T): EshuEnvelope<T> {
  return {
    data,
    error: null,
    truth: {
      basis: "authoritative_graph",
      capability: "platform_impact.relationships_catalog",
      freshness: { state: "fresh" },
      level: "exact",
      profile: "production",
    },
  };
}

function LocationProbe(): React.JSX.Element {
  const loc = useLocation();
  return <output data-testid="location-search">{loc.search}</output>;
}

describe("Relationships workbench (#12817)", () => {
  it("issues ZERO /relationships/edges calls on Tab 1 mount and ZERO /relationships/catalog calls on Tab 2 mount", async () => {
    const post = vi.fn(async (path: string) => {
      if (path === "/api/v0/relationships/catalog") {
        return ok({
          count: 1,
          layer_count: 1,
          limit: 100,
          offset: 0,
          total_edges: 120,
          truncated: false,
          verb_count: 1,
          verbs: [
            {
              count: 120,
              detail: "File imports a module",
              evidence: "Module imports",
              layer: "code",
              verb: "IMPORTS",
            },
          ],
        });
      }
      return ok({
        count: 1,
        detail: "File imports a module",
        edges: [
          {
            evidence: "import statement",
            source_id: "file:a.ts",
            source_name: "a.ts",
            target_id: "mod@ts",
            target_name: "mod",
          },
        ],
        evidence: "Module imports",
        has_more: false,
        layer: "code",
        limit: 50,
        pagination: {
          current_page: 1,
          has_more: false,
          limit: 50,
          mode: "cursor",
          returned: 1,
          total_count: 1,
          total_count_accuracy: "exact",
          total_pages: 1,
        },
        truncated: false,
        verb: "IMPORTS",
      });
    });
    const client = { post } as unknown as EshuApiClient;

    // Tab 1 default mount: only /catalog is called
    const first = render(
      <MemoryRouter initialEntries={["/relationships"]}>
        <RelationshipsPage client={client} model={liveModel()} />
      </MemoryRouter>,
    );
    expect(await screen.findByText("IMPORTS")).toBeInTheDocument();
    expect(post.mock.calls.map(([p]) => p)).toEqual(["/api/v0/relationships/catalog"]);
    first.unmount();

    // Tab 2 direct deep-link: only /edges is called
    post.mockClear();
    render(
      <MemoryRouter initialEntries={["/relationships?tab=edges&verb=IMPORTS"]}>
        <RelationshipsPage client={client} model={liveModel()} />
      </MemoryRouter>,
    );
    expect(await screen.findByText("a.ts")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Explore →" })).toHaveAttribute(
      "href",
      "/explorer?q=file%3Aa.ts",
    );
    expect(post.mock.calls.map(([p]) => p)).toEqual(["/api/v0/relationships/edges"]);
  });

  it("supports 2-hop cursor pagination, stale-row clearing on error, and cursor-preserving Retry on Sampled Edges", async () => {
    let failPage2Once = true;
    const requestedCursors: (string | undefined)[] = [];
    const post = vi.fn(async (_path: string, body: Record<string, unknown>) => {
      const cursor = typeof body.cursor === "string" ? body.cursor : undefined;
      requestedCursors.push(cursor);
      if (cursor === "cur-1" && failPage2Once) {
        failPage2Once = false;
        throw new Error("edges page 2 failed");
      }
      if (!cursor) {
        return ok({
          count: 1,
          detail: "File imports a module",
          edges: [
            {
              evidence: "import",
              source_id: "file:p1.ts",
              source_name: "edge-page-1.ts",
              target_id: "pkg:p1",
              target_name: "target-p1",
            },
          ],
          evidence: "Module imports",
          has_more: true,
          layer: "code",
          limit: 1,
          next_cursor: "cur-1",
          truncated: true,
          verb: "IMPORTS",
        });
      }
      if (cursor === "cur-1") {
        return ok({
          count: 1,
          detail: "File imports a module",
          edges: [
            {
              evidence: "import",
              source_id: "file:p2.ts",
              source_name: "edge-page-2.ts",
              target_id: "pkg:p2",
              target_name: "target-p2",
            },
          ],
          evidence: "Module imports",
          has_more: true,
          layer: "code",
          limit: 1,
          next_cursor: "cur-2",
          truncated: true,
          verb: "IMPORTS",
        });
      }
      return ok({
        count: 1,
        detail: "File imports a module",
        edges: [
          {
            evidence: "import",
            source_id: "file:p3.ts",
            source_name: "edge-page-3.ts",
            target_id: "pkg:p3",
            target_name: "target-p3",
          },
        ],
        evidence: "Module imports",
        has_more: false,
        layer: "code",
        limit: 1,
        truncated: false,
        verb: "IMPORTS",
      });
    });
    const client = { post } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/relationships?tab=edges&verb=IMPORTS&limit=1"]}>
        <RelationshipsPage client={client} model={liveModel()} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("edge-page-1.ts")).toBeInTheDocument();
    expect(screen.getByTestId("relationships-edges-disclosure")).toHaveTextContent(
      /more edges exist past page 1/i,
    );

    // Advance to page 2 -> fails once -> stale Page 1 row must disappear under alert
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("edges page 2 failed");
    expect(screen.queryByText("edge-page-1.ts")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeEnabled();

    // Retry preserves cursor "cur-1" and recovers Page 2
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("edge-page-2.ts")).toBeInTheDocument();

    // Advance to page 3, then walk back 2 hops: 3 -> 2 -> 1
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("edge-page-3.ts")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("edge-page-2.ts")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("edge-page-1.ts")).toBeInTheDocument();
    expect(requestedCursors).toEqual([undefined, "cur-1", "cur-1", "cur-2", "cur-1", undefined]);
  });

  it("supports offset pagination, stale-row clearing, and offset-preserving Retry on Relationship Catalog", async () => {
    let failOffset2Once = true;
    const requestedOffsets: (number | undefined)[] = [];
    const post = vi.fn(async (_path: string, body: Record<string, unknown>) => {
      const offset = typeof body.offset === "number" ? body.offset : undefined;
      requestedOffsets.push(offset);
      if (offset === 2 && failOffset2Once) {
        failOffset2Once = false;
        throw new Error("catalog offset 2 failed");
      }
      if (offset === 0) {
        return ok({
          count: 2,
          layer_count: 2,
          limit: 2,
          next_offset: 2,
          offset: 0,
          total_edges: 300,
          truncated: true,
          verb_count: 3,
          verbs: [
            { count: 100, detail: "Calls", evidence: "Call graph", layer: "code", verb: "CALLS" },
            {
              count: 150,
              detail: "Imports",
              evidence: "Module imports",
              layer: "code",
              verb: "IMPORTS",
            },
          ],
        });
      }
      return ok({
        count: 1,
        layer_count: 2,
        limit: 2,
        offset: 2,
        total_edges: 300,
        truncated: false,
        verb_count: 3,
        verbs: [
          {
            count: 50,
            detail: "Runs on platform",
            evidence: "Runtime placement",
            layer: "runtime",
            verb: "RUNS_ON",
          },
        ],
      });
    });
    const client = { post } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/relationships?limit=2&offset=0"]}>
        <RelationshipsPage client={client} model={liveModel()} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("CALLS")).toBeInTheDocument();
    const pager = screen.getByLabelText("Catalog pagination");
    fireEvent.click(within(pager).getByRole("button", { name: "Next" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Relationships unavailable: catalog offset 2 failed",
    );
    expect(screen.queryByText("CALLS")).not.toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Relationships catalog posture" });
    for (const label of ["Relationships", "Typed verbs", "Layers"]) {
      const tile = within(posture).getByText(label).closest(".studio-bento-tile");
      expect(tile).toHaveTextContent("—");
      expect(tile).toHaveTextContent("failed to load");
    }

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("RUNS_ON")).toBeInTheDocument();

    fireEvent.click(within(pager).getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("CALLS")).toBeInTheDocument();
    expect(requestedOffsets).toEqual([0, 2, 2, 0]);
  });

  it("renders standalone without a Router and supports keyboard tab navigation", async () => {
    render(<RelationshipsPage model={demoModel} />);

    // RouterSafeLink falls back to a plain <a> href="/explorer"
    expect(screen.getByText("Graph · Relationships")).toBeInTheDocument();
    const browseLink = screen.getByRole("link", { name: "Browse graph →" });
    expect(browseLink).toHaveAttribute("href", "/explorer");

    const catalogTab = screen.getByRole("tab", { name: "Relationship Catalog" });
    const edgesTab = screen.getByRole("tab", { name: "Sampled Edges" });
    expect(catalogTab).toHaveAttribute("aria-selected", "true");
    expect(edgesTab).toHaveAttribute("aria-selected", "false");

    // ArrowRight moves to Sampled Edges tab
    fireEvent.keyDown(catalogTab, { key: "ArrowRight" });
    expect(edgesTab).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByTestId("relationships-edges-tab")).toBeInTheDocument();
    expect(screen.getByText("Live Eshu API connection unavailable.")).toBeInTheDocument();

    // Home returns to Relationship Catalog tab
    fireEvent.keyDown(edgesTab, { key: "Home" });
    expect(catalogTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("relationships-catalog-tab")).toBeInTheDocument();
  });

  it("syncs URL query params across layer, verb, and handoff to Sampled Edges", async () => {
    const post = vi.fn(async (path: string) => {
      if (path === "/api/v0/relationships/catalog") {
        return ok({
          count: 2,
          layer_count: 2,
          limit: 100,
          offset: 0,
          total_edges: 300,
          truncated: false,
          verb_count: 2,
          verbs: [
            {
              count: 20,
              detail: "File imports module",
              evidence: "Module imports",
              layer: "code",
              verb: "IMPORTS",
            },
            {
              count: 280,
              detail: "Depends on",
              evidence: "Runtime dependency",
              layer: "runtime",
              source_tools: { terraform: 215 },
              verb: "DEPENDS_ON",
            },
          ],
        });
      }
      return ok({
        count: 1,
        detail: "Depends on",
        edges: [
          {
            evidence: "tf module",
            source_id: "repository:stack-01",
            source_name: "stack-01",
            source_tool: "terraform",
            target_id: "repository:payments-api",
            target_name: "payments-api",
          },
        ],
        evidence: "Runtime dependency",
        has_more: false,
        layer: "runtime",
        limit: 50,
        source_tool: "terraform",
        truncated: false,
        verb: "DEPENDS_ON",
      });
    });
    const client = { post } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/relationships"]}>
        <RelationshipsPage client={client} model={liveModel()} />
        <LocationProbe />
      </MemoryRouter>,
    );

    await screen.findByText("DEPENDS_ON");
    const layerBar = document.querySelector(".rel-layer-filter") as HTMLElement;
    fireEvent.click(within(layerBar).getByRole("button", { name: /runtime/i }));
    expect(screen.getByTestId("location-search")).toHaveTextContent("?layer=runtime");

    fireEvent.click(screen.getByText("DEPENDS_ON"));
    expect(await screen.findByText("stack-01")).toBeInTheDocument();
    expect(screen.getByTestId("location-search")).toHaveTextContent(
      "?layer=runtime&verb=DEPENDS_ON",
    );

    fireEvent.click(screen.getByRole("button", { name: "Open in Sampled Edges →" }));
    expect(await screen.findByTestId("relationships-edges-tab")).toBeInTheDocument();
    expect(screen.getByTestId("location-search")).toHaveTextContent(
      "?tab=edges&layer=runtime&verb=DEPENDS_ON",
    );

    // Page-local source/target endpoint filtering
    expect(await screen.findByText("stack-01")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Filter source endpoint"), {
      target: { value: "nonexistent" },
    });
    expect(
      screen.getByText("No edges on this page match the source/target endpoint filters."),
    ).toBeInTheDocument();
  });

  it("renders clickable source and target links into repository source or Graph Explorer and wraps edges in a scroll region", async () => {
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "relationshipsWorkbench.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      const post = vi.fn(async () =>
        ok({
          count: 1,
          detail: "Function calls another function",
          edges: [
            {
              evidence: "call",
              source_file_path: "cmd/app/main.go",
              source_id: "fn:a",
              source_label: "main",
              source_name: "main",
              source_repo_id: "repository:demo-app",
              target_id: "fn:b",
              target_name: "helper",
            },
          ],
          evidence: "Call graph",
          has_more: false,
          layer: "code",
          limit: 50,
          truncated: false,
          verb: "CALLS",
        }),
      );
      const client = { post } as unknown as EshuApiClient;

      render(
        <MemoryRouter initialEntries={["/relationships?tab=edges&verb=CALLS"]}>
          <RelationshipsPage client={client} model={liveModel()} />
        </MemoryRouter>,
      );

      const srcLink = await screen.findByRole("link", { name: /main/i });
      expect(srcLink).toHaveAttribute(
        "href",
        "/repositories/repository%3Ademo-app/source?path=cmd%2Fapp%2Fmain.go",
      );
      const tgtLink = screen.getByRole("link", { name: /helper/i });
      expect(tgtLink).toHaveAttribute("href", "/explorer?q=fn%3Ab");
      const region = screen.getByRole("region", { name: "Relationship edges table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
