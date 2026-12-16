import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";

import {
  countPayload,
  inventoryPayload,
  listPayload,
  LocationProbe,
  truthEnvelope,
} from "./cicd/cicdTestSupport";
import { CICDRunCorrelationsPage } from "./CICDRunCorrelationsPage";
import type { EshuApiClient } from "../api/client";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";

function standardClient(calls: string[]): EshuApiClient {
  return {
    get: async (path: string) => {
      calls.push(path);
      if (path.includes("/count")) {
        return {
          data: countPayload(),
          error: null,
          truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
        };
      }
      if (path.includes("/inventory")) {
        return {
          data: inventoryPayload(),
          error: null,
          truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
        };
      }
      return {
        data: listPayload(),
        error: null,
        truth: truthEnvelope("ci_cd.run_correlations.list"),
      };
    },
  } as unknown as EshuApiClient;
}

describe("CICDRunCorrelationsPage", () => {
  it("loads deep-linked run correlations (including legacy run_id alias) with truth, badges, and inspector", async () => {
    const calls: string[] = [];
    const client = standardClient(calls);

    render(
      <MemoryRouter
        initialEntries={[
          "/ci-cd/run-correlations?repository_id=repo-api&environment=prod&run_id=12345",
        ]}
      >
        <CICDRunCorrelationsPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(
      await screen.findByRole("heading", { name: "CI/CD run correlations" }),
    ).toBeInTheDocument();
    await waitFor(() => {
      expect(calls).toEqual([
        "/api/v0/ci-cd/run-correlations/count?repository_id=repo-api&environment=prod",
        "/api/v0/ci-cd/run-correlations/inventory?group_by=outcome&repository_id=repo-api&environment=prod&limit=25",
        "/api/v0/ci-cd/run-correlations?repository_id=repo-api&environment=prod&provider_run_id=12345&limit=25",
      ]);
    });
    expect(screen.getByLabelText("Provider run id")).toHaveValue("12345");
    expect(screen.getAllByText("42").length).toBeGreaterThan(0);
    expect(screen.getByText("ci_cd.run_correlations.list")).toBeInTheDocument();
    expect(screen.getAllByText("exact").length).toBeGreaterThan(0);
    expect(screen.getByText("deploy event")).toBeInTheDocument();
    expect(screen.getByText("workflow artifact digest matched image identity")).toBeInTheDocument();
    expect(screen.getByText("workflow image ref")).toBeInTheDocument();
    expect(screen.getByText(".github/workflows/deploy.yml")).toBeInTheDocument();
    expect(screen.getByText(/5,000-file scan limit/i)).toBeInTheDocument();
    expect(screen.getByText("ci run to image artifact evidence missing")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Repository" })).toHaveAttribute(
      "href",
      "/repositories/repo-api/source",
    );
    expect(screen.getByRole("link", { name: "Impact" })).toHaveAttribute(
      "href",
      "/impact?kind=service&target=checkout-api",
    );

    fireEvent.click(screen.getByRole("button", { name: "12345" }));
    const inspector = screen.getByTestId("cicd-correlation-inspector");
    expect(within(inspector).getByText("correlation-1")).toBeInTheDocument();
    expect(within(inspector).getByText("fact-run")).toBeInTheDocument();
    expect(within(inspector).getByText("fact-artifact")).toBeInTheDocument();
  });

  it("submits filters into a deep-linkable URL and refetches all sections on unchanged submit", async () => {
    const calls: string[] = [];
    const client = standardClient(calls);

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations"]}>
        <Routes>
          <Route
            element={
              <>
                <CICDRunCorrelationsPage
                  client={client}
                  model={modelFromSnapshot(emptySnapshot("live"))}
                />
                <LocationProbe />
              </>
            }
            path="/ci-cd/run-correlations"
          />
        </Routes>
      </MemoryRouter>,
    );

    await screen.findByRole("heading", { name: "CI/CD run correlations" });
    fireEvent.change(await screen.findByLabelText("Repository id"), {
      target: { value: "repo-api" },
    });
    fireEvent.change(screen.getByLabelText("Environment"), { target: { value: "prod" } });
    fireEvent.click(screen.getByRole("button", { name: "Review runs" }));

    await waitFor(() => {
      expect(calls).toContain(
        "/api/v0/ci-cd/run-correlations?repository_id=repo-api&environment=prod&limit=25",
      );
    });
    expect(screen.getByTestId("ci-cd-location")).toHaveTextContent(
      "/ci-cd/run-correlations?repository_id=repo-api&environment=prod",
    );

    const before = calls.length;
    fireEvent.click(screen.getByRole("button", { name: "Review runs" }));
    await waitFor(() => {
      expect(calls.slice(before)).toEqual([
        "/api/v0/ci-cd/run-correlations/count?repository_id=repo-api&environment=prod",
        "/api/v0/ci-cd/run-correlations/inventory?group_by=outcome&repository_id=repo-api&environment=prod&limit=25",
        "/api/v0/ci-cd/run-correlations?repository_id=repo-api&environment=prod&limit=25",
      ]);
    });
  });

  it("surfaces TimeoutError alerts on inventory and list without swallowing errors", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/count")) {
          return {
            data: countPayload(),
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        if (path.includes("/inventory")) {
          throw new DOMException("inventory timed out", "TimeoutError");
        }
        throw new DOMException("list timed out", "TimeoutError");
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations?repository_id=repo-api"]}>
        <CICDRunCorrelationsPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    const invAlert = await screen.findByText(/inventory timed out/i);
    const listAlert = await screen.findByText(/list timed out/i);
    expect(invAlert).toHaveAttribute("role", "alert");
    expect(listAlert).toHaveAttribute("role", "alert");
  });

  it("recovers from a failed Next page via Retry page and Previous while clearing selection", async () => {
    let failPage2 = true;
    const client = {
      get: async (path: string) => {
        if (path.includes("/count")) {
          return {
            data: countPayload(),
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        if (path.includes("/inventory")) {
          return {
            data: inventoryPayload(),
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        if (path.includes("after_correlation_id=correlation-1")) {
          if (failPage2) {
            throw new Error("HTTP 503 page 2 unavailable");
          }
          return {
            data: {
              ...listPayload(),
              correlations: [
                {
                  ...listPayload().correlations[0],
                  correlation_id: "correlation-2",
                  environment_evidence: "declared",
                  run_id: "12346",
                },
              ],
              truncated: false,
            },
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.list"),
          };
        }
        return {
          data: {
            ...listPayload(),
            next_cursor: { after_correlation_id: "correlation-1" },
            truncated: true,
          },
          error: null,
          truth: truthEnvelope("ci_cd.run_correlations.list"),
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations?repository_id=repo-api"]}>
        <CICDRunCorrelationsPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    // Open inspector on page 1, then advance to page 2 which fails.
    fireEvent.click(await screen.findByRole("button", { name: "12345" }));
    expect(screen.getByTestId("cicd-correlation-inspector")).toBeInTheDocument();

    const listNav = screen.getByRole("navigation", { name: "Run correlations pages" });
    fireEvent.click(within(listNav).getByRole("button", { name: "Next" }));

    expect(await screen.findByText(/HTTP 503 page 2 unavailable/i)).toBeInTheDocument();
    expect(screen.queryByTestId("cicd-correlation-inspector")).toBeNull();
    // Pager stays visible with Previous and Retry page so the user is never stranded.
    expect(within(listNav).getByRole("button", { name: "Previous" })).toBeEnabled();
    const retryBtn = within(listNav).getByRole("button", { name: "Retry page" });

    failPage2 = false;
    fireEvent.click(retryBtn);
    await screen.findByRole("button", { name: "12346" });
    expect(screen.getByText("declared")).toBeInTheDocument();

    // Navigating back to page 1 does NOT reopen the old page-1 inspector.
    fireEvent.click(within(listNav).getByRole("button", { name: "Previous" }));
    await screen.findByRole("button", { name: "12345" });
    expect(screen.queryByTestId("cicd-correlation-inspector")).toBeNull();
  });

  it("renders collector readiness banner when collector is not configured", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/count")) {
          return {
            data: countPayload(),
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        if (path.includes("/inventory")) {
          return {
            data: inventoryPayload(),
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        return {
          data: {
            ...listPayload(),
            collector_readiness: {
              collector_kind: "ci_cd_run",
              counts: { results_returned: 0, results_truncated: false },
              readiness_state: "not_configured",
            },
            correlations: [],
            count: 0,
          },
          error: null,
          truth: truthEnvelope("ci_cd.run_correlations.list"),
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations?repository_id=repo-api"]}>
        <CICDRunCorrelationsPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(await screen.findByText(/Collector not configured:/i)).toBeInTheDocument();
  });

  it("uses em-dash placeholders when count or list stats are absent and formats >=1000 KPI totals with fmt()", async () => {
    const statTileValue = (label: string): string | null => {
      for (const tile of document.querySelectorAll(".stat-tile")) {
        if (tile.querySelector(".stat-tile-head")?.textContent?.trim() === label) {
          return tile.querySelector(".stat-tile-body strong")?.textContent ?? null;
        }
      }
      return null;
    };

    const client = {
      get: async (path: string) => {
        if (path.includes("/count")) {
          return {
            data: {
              ...countPayload(),
              by_outcome: { unresolved: 1200 },
              by_provider: { github_actions: 1200 },
              total_correlations: 12500,
            },
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        return {
          data: inventoryPayload(),
          error: null,
          truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
        };
      },
    } as unknown as EshuApiClient;

    const { unmount } = render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations"]}>
        <CICDRunCorrelationsPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    // Unscoped default route skips list -> Rows is absent; by_outcome has no exact -> Exact is absent.
    await waitFor(() => {
      expect(statTileValue("Correlations")).toBe("12.5k");
    });
    expect(statTileValue("Rows")).toBe("—");
    expect(statTileValue("Exact")).toBe("—");
    unmount();

    // When both total_correlations and by_outcome.exact are >=1000, both format via fmt()
    const largeExactClient = {
      get: async (path: string) => {
        if (path.includes("/count")) {
          return {
            data: {
              ...countPayload(),
              by_outcome: { exact: 11200, unresolved: 1300 },
              by_provider: { github_actions: 12500 },
              total_correlations: 12500,
            },
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        return {
          data: inventoryPayload(),
          error: null,
          truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
        };
      },
    } as unknown as EshuApiClient;

    const { unmount: unmountLarge } = render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations"]}>
        <CICDRunCorrelationsPage
          client={largeExactClient}
          model={modelFromSnapshot(emptySnapshot("live"))}
        />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(statTileValue("Correlations")).toBe("12.5k");
      expect(statTileValue("Exact")).toBe("11.2k");
    });
    unmountLarge();

    // When count fails, Correlations, Rows, Exact, and Providers all render em-dash placeholders
    const failingCountClient = {
      get: async () => {
        throw new Error("count unavailable");
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations"]}>
        <CICDRunCorrelationsPage
          client={failingCountClient}
          model={modelFromSnapshot(emptySnapshot("live"))}
        />
      </MemoryRouter>,
    );

    await screen.findAllByRole("alert");
    for (const label of ["Correlations", "Rows", "Exact", "Providers"]) {
      expect(statTileValue(label)).toBe("—");
    }
  });
});
