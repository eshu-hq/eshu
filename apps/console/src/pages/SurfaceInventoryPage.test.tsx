import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { vi } from "vitest";

import { SurfaceInventoryPage } from "./SurfaceInventoryPage";
import type { EshuApiClient } from "../api/client";

// SurfaceInventoryPage renders the surface inventory readiness catalog. It must:
// - show a loading state until the first page resolves
// - render surface rows (name, category, readiness lane, owner, proof, docs)
// - show each readiness lane honestly: at least one implemented, one gated, and
//   one foundation_only surface each render with their correct lane label
// - render an explicit unavailable state when the endpoint fails
// - never fabricate surfaces
describe("SurfaceInventoryPage", () => {
  it("shows the loading state until the inventory resolves", () => {
    const client = { get: () => new Promise(() => {}) } as unknown as EshuApiClient;
    render(<SurfaceInventoryPage client={client} />);
    expect(screen.getByText("Loading surface inventory…")).toBeInTheDocument();
  });

  it("renders surfaces with their honest readiness lanes", async () => {
    const client = {
      get: async () => ({
        data: {
          version: "v1",
          total: 3,
          limit: 500,
          offset: 0,
          truncated: false,
          surfaces: [
            {
              category: "api_route",
              name: "GET /api/v0/capabilities",
              readiness: "implemented",
              owner: "internal/query",
              proof: "go test ./internal/query",
              docs: ["docs/public/reference/http-api.md"],
              notes: "reconciled catalog endpoint",
              collector_contract: undefined,
            },
            {
              category: "collector",
              name: "azure_cloud",
              readiness: "gated",
              owner: "internal/collector/azure",
              proof: "fixture replay",
              docs: [],
              notes: "live transport behind flag",
              collector_contract: {
                fact_kinds: ["azure_cloud_resource", "azure_cloud_relationship"],
                projection_surfaces: ["cloud_asset_resolution"],
                read_surfaces: ["GET /api/v0/cloud/inventory"],
                proof_gates: ["go test ./internal/collector/cloud/azure"],
                fixture_refs: ["go/internal/collector/cloud/azure/testdata"],
                truth_profile: "provider_gated",
              },
            },
            {
              category: "reducer_domain",
              name: "incidents_support",
              readiness: "foundation_only",
              owner: "cmd/reducer",
              proof: "",
              docs: [],
              notes: "loader seam, unwired",
            },
          ],
        },
        error: null,
        truth: {
          profile: "production",
          level: "exact",
          capability: "surface_inventory.list",
          freshness: { state: "fresh" },
        },
      }),
    } as unknown as EshuApiClient;

    render(<SurfaceInventoryPage client={client} />);

    expect(await screen.findByText("GET /api/v0/capabilities")).toBeInTheDocument();
    expect(screen.getByText("azure_cloud")).toBeInTheDocument();
    expect(screen.getByText("incidents_support")).toBeInTheDocument();
    // Each readiness lane renders as a Badge with its honest label. "implemented"
    // also appears in the page intro and StatTile, so assert on the badge element
    // (a span carrying the badge class) to prove the lane is shown truthfully.
    const isBadge =
      (content: string) =>
      (text: string, node: Element | null): boolean =>
        text === content &&
        node !== null &&
        node.tagName === "SPAN" &&
        node.className.includes("badge");
    expect(screen.getByText(isBadge("implemented"))).toBeInTheDocument();
    expect(screen.getByText(isBadge("gated"))).toBeInTheDocument();
    expect(screen.getByText(isBadge("foundation only"))).toBeInTheDocument();
    expect(screen.getByText("docs/public/reference/http-api.md")).toBeInTheDocument();
    expect(screen.getByText("live transport behind flag")).toBeInTheDocument();
  });

  it("renders an explicit unavailable state when the endpoint fails", async () => {
    const client = {
      get: async () => {
        throw new Error("HTTP 503");
      },
    } as unknown as EshuApiClient;
    render(<SurfaceInventoryPage client={client} />);
    await waitFor(() =>
      expect(
        screen.getByText("Surface inventory unavailable from this source."),
      ).toBeInTheDocument(),
    );
  });

  it("filters surfaces by readiness lane and category, and supports manual refresh", async () => {
    const get = vi.fn(async () => ({
      data: {
        version: "v1",
        total: 2,
        limit: 500,
        offset: 0,
        truncated: false,
        surfaces: [
          {
            category: "api_route",
            name: "GET /api/v0/capabilities",
            readiness: "implemented",
            owner: "internal/query",
            proof: "go test",
            docs: [],
            notes: "",
          },
          {
            category: "collector",
            name: "azure_cloud",
            readiness: "gated",
            owner: "internal/collector/azure",
            proof: "",
            docs: [],
            notes: "",
          },
        ],
      },
      error: null,
      truth: null,
    }));
    render(<SurfaceInventoryPage client={{ get } as unknown as EshuApiClient} />);

    expect(await screen.findByText("GET /api/v0/capabilities")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Gated / Foundation (1)" }));
    expect(screen.getByText("azure_cloud")).toBeInTheDocument();
    expect(screen.queryByText("GET /api/v0/capabilities")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "All (2)" }));
    fireEvent.change(screen.getByLabelText("Filter by category"), {
      target: { value: "api_route" },
    });
    expect(screen.getByText("GET /api/v0/capabilities")).toBeInTheDocument();
    expect(screen.queryByText("azure_cloud")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
  });

  it("wraps the surface inventory table in a keyboard-focusable horizontal scroll region", async () => {
    expect(readFileSync(resolve(__dirname, "SurfaceInventoryPage.tsx"), "utf8")).toMatch(
      /import\s+["']\.\/liveInventory\.css["'];/,
    );
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "liveInventory.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      const get = vi.fn(async () => ({
        data: {
          truncated: false,
          surfaces: [
            {
              category: "api_route",
              name: "GET /api/v0/capabilities",
              readiness: "implemented",
              owner: "internal/query",
              proof: "go test",
              docs: [],
              notes: "",
            },
          ],
        },
        error: null,
        truth: null,
      }));
      render(<SurfaceInventoryPage client={{ get } as unknown as EshuApiClient} />);
      const region = await screen.findByRole("region", { name: "Surface inventory table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
