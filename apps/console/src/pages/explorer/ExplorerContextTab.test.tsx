import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { fixtureClient, renderExplorerAt } from "./explorerWorkbenchTestSupport";
import type { EshuApiClient } from "../../api/client";

function contextPath(entityId: string, extra = ""): string {
  return `/explorer?tab=context&entity_id=${encodeURIComponent(entityId)}${extra}`;
}

describe("Explorer Context & Relations tab (#12816)", () => {
  it("discloses Go's 50-row server cap with the exact pre-cut total and pages client-side", async () => {
    const { calls, client } = fixtureClient();
    renderExplorerAt(contextPath("workload:checkout-service"), client);

    expect(await screen.findByTestId("explorer-context-limits")).toHaveTextContent(
      "Server cap: Go returned the first 50 of 64 relationships (cap 50 rows; 64 is the exact pre-cut total).",
    );
    expect(screen.queryByText(/Upstream bound/)).not.toBeInTheDocument();
    const pager = screen.getByLabelText("Context relationships pagination");
    expect(pager).toHaveTextContent("Showing 1–25 of 50");
    expect(screen.getByTestId("explorer-context-list").querySelectorAll("tbody tr")).toHaveLength(
      25,
    );

    fireEvent.click(within(pager).getByRole("button", { name: "Next" }));
    expect(
      await screen.findByText("Showing 26–50 of 50", { selector: "span" }),
    ).toBeInTheDocument();
    expect(
      within(screen.getByLabelText("Context relationships pagination")).getByRole("button", {
        name: "Next",
      }),
    ).toBeDisabled();
    // Client-side paging never re-reads: the Go route takes no paging params.
    expect(calls.filter((call) => call.method === "GET")).toHaveLength(1);
  });

  it("marks an upstream-bounded read as a lower bound without claiming a server cap", async () => {
    const { client } = fixtureClient();
    renderExplorerAt(contextPath("content-entity:demo-handle-request-01"), client);

    const limits = await screen.findByTestId("explorer-context-limits");
    expect(limits).toHaveTextContent("3 relationships returned (server cap 50 rows).");
    expect(limits).toHaveTextContent(
      "Upstream bound: an upstream read stopped at its own limit (k8s_resource_candidate_scan_truncated_at_5000), so 3 is a lower bound.",
    );
    expect(screen.queryByText(/Server cap: Go returned/)).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "internal/http/handler_01.go:12-40" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ademo-svc-01/source?path=internal%2Fhttp%2Fhandler_01.go&lineStart=12&lineEnd=40",
    );
  });

  it("never calls a server-capped total exact when an upstream read was also bounded", async () => {
    const relationships = Array.from({ length: 50 }, (_, index) => ({
      type: "DEPENDS_ON",
      target_id: `cloud-resource:demo-dependency-${index}`,
      target_name: `demo-dependency-${index}`,
    }));
    const client = {
      get: vi.fn(async () => ({
        data: {
          id: "workload:demo-capped",
          labels: ["Workload"],
          name: "demo-capped",
          relationships,
          relationships_complete: false,
          relationships_truncation_reason: "k8s_resource_candidate_scan_truncated_at_5000",
          result_limits: { limit: 50, relationship_count: 80, truncated: true },
          partial_reasons: [],
        },
        error: null,
        truth: null,
      })),
    } as unknown as EshuApiClient;
    renderExplorerAt(contextPath("workload:demo-capped"), client);

    const limits = await screen.findByTestId("explorer-context-limits");
    expect(limits).toHaveTextContent(
      "Server cap: Go returned the first 50 of at least 80 relationships (cap 50 rows).",
    );
    expect(limits).toHaveTextContent(
      "Upstream bound: an upstream read stopped at its own limit (k8s_resource_candidate_scan_truncated_at_5000), so 80 is a lower bound.",
    );
    expect(limits).not.toHaveTextContent(/exact/);
  });

  it("renders Go's 404 as a not-found state rather than an error", async () => {
    const { client } = fixtureClient();
    renderExplorerAt(contextPath("content-entity:missing"), client);

    expect(await screen.findByTestId("explorer-context-not-found")).toHaveTextContent(
      "No entity with id content-entity:missing is indexed or visible to you.",
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("clears rows on a failed read and Retry re-reads the same entity and page", async () => {
    const { calls, client } = fixtureClient({
      failOnce: (call) =>
        call.method === "GET" ? new Error("Eshu API request failed with HTTP 503") : null,
    });
    renderExplorerAt(contextPath("workload:checkout-service", "&offset=25"), client);

    expect(await screen.findByRole("alert")).toHaveTextContent("HTTP 503");
    expect(screen.queryByTestId("explorer-context-list")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(
      await screen.findByText("Showing 26–50 of 50", { selector: "span" }),
    ).toBeInTheDocument();
    expect(calls.filter((call) => call.method === "GET")).toHaveLength(2);
  });

  it("drills into a related entity's context from a relationship row", async () => {
    const { calls, client } = fixtureClient();
    renderExplorerAt(contextPath("content-entity:demo-handle-request-02"), client);

    fireEvent.click(await screen.findByRole("button", { name: "serveHTTP" }));
    expect(await screen.findByTestId("explorer-context-not-found")).toBeInTheDocument();
    expect(calls.at(-1)).toEqual({
      method: "GET",
      path: "/api/v0/entities/content-entity%3Ademo-serve-http-02/context",
    });
    expect(screen.getByLabelText("Context entity id")).toHaveValue(
      "content-entity:demo-serve-http-02",
    );
  });

  it("asks for an entity instead of reading when no entity_id is set", async () => {
    const { calls, client } = fixtureClient();
    renderExplorerAt("/explorer?tab=context", client);

    expect(
      await screen.findByText(
        "Pick an entity in Entity Matches, or paste an entity id, to read its relationships.",
      ),
    ).toBeInTheDocument();
    expect(calls).toEqual([]);
  });

  it("wraps Explorer matches and context tables in keyboard-focusable horizontal scroll regions", async () => {
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "explorerWorkbench.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      const { client } = fixtureClient();
      const first = renderExplorerAt(contextPath("workload:checkout-service"), client);
      const ctxRegion = await screen.findByRole("region", { name: "Entity relationships table" });
      expect(ctxRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(ctxRegion).overflowX).toBe("auto");
      first.unmount();

      renderExplorerAt("/explorer?tab=matches&q=handleRequest", client);
      const matchesRegion = await screen.findByRole("region", {
        name: "Graph entity matches table",
      });
      expect(matchesRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(matchesRegion).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
