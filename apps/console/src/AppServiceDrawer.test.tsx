import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { App } from "./App";

describe("App service drawer", () => {
  afterEach(() => {
    window.localStorage.clear();
    vi.unstubAllGlobals();
  });

  it("opens the code-split drawer from a catalog row and loads deployment evidence for that workload", async () => {
    window.localStorage.setItem(
      "eshu.console.environment",
      JSON.stringify({
        mode: "private",
        apiBaseUrl: "/eshu-api/",
        recentApiBaseUrls: ["/eshu-api/"],
      }),
    );
    const storyRequests: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = new URL(new Request(input).url);
        if (url.pathname === "/eshu-api/api/v0/auth/browser-session") {
          return Response.json({ auth: { mode: "browser_session", all_scopes: true } });
        }
        if (url.pathname === "/eshu-api/api/v0/catalog") {
          return Response.json({
            data: {
              services: [
                { id: "workload:ledger", name: "ledger", kind: "cronjob", repo_name: "ledger" },
              ],
            },
          });
        }
        if (url.pathname === "/eshu-api/api/v0/index-status") {
          return Response.json({ status: "ready", repository_count: 1, queue: {} });
        }
        if (url.pathname === "/eshu-api/api/v0/ecosystem/overview") {
          return Response.json({ data: { repo_count: 1 } });
        }
        if (url.pathname === "/eshu-api/api/v0/services/ledger/story") {
          storyRequests.push(url.search);
          return Response.json({
            data: {
              story: "Nightly ledger reconcile.",
              repository: { id: "repository:r_ledger", name: "ledger" },
            },
          });
        }
        if (url.pathname === "/eshu-api/api/v0/workloads/workload%3Aledger/context") {
          return Response.json({
            data: {
              id: "workload:ledger",
              instances: [
                {
                  environment: "prod",
                  platforms: [{ platform_name: "eks-prod-us-east-1", platform_kind: "eks" }],
                },
              ],
              infrastructure: [
                { type: "HelmChart", name: "ledger", file_path: "charts/ledger/Chart.yaml" },
              ],
            },
          });
        }
        return Response.json({ data: {} });
      }),
    );

    render(
      <MemoryRouter initialEntries={["/catalog"]}>
        <App />
      </MemoryRouter>,
    );

    expect(await screen.findByText("1 entries")).toBeInTheDocument();
    // The name and repository cells both carry the title; the first is the Name cell.
    const [nameCell] = screen.getAllByTitle("ledger");
    if (!nameCell) throw new Error("catalog row did not render a Name cell");
    fireEvent.click(nameCell);

    const dialog = await screen.findByRole("dialog", { name: "ledger spotlight" });
    expect(await within(dialog).findByText("eks-prod-us-east-1")).toBeInTheDocument();
    expect(within(dialog).getByText("charts/ledger/Chart.yaml")).toBeInTheDocument();
    expect(storyRequests).toEqual(["?service_id=workload%3Aledger"]);
  });
});
