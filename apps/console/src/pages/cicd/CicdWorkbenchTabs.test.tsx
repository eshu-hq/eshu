import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";

import {
  countPayload,
  inventoryPayload,
  listPayload,
  LocationProbe,
  truthEnvelope,
} from "./cicdTestSupport";
import type { EshuApiClient } from "../../api/client";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import { CICDRunCorrelationsPage } from "../CICDRunCorrelationsPage";

function runRow(overrides: Record<string, unknown> = {}) {
  return {
    actor: "release-bot",
    branch: "main",
    commit_sha: "abc123def456",
    environment: "prod",
    event: "push",
    fact_id: "fact:run:1234",
    observed_at: "2026-04-02T14:21:00Z",
    provider: "github_actions",
    repository_id: "repository:checkout-service",
    result: "success",
    run_attempt: "1",
    run_id: "1234",
    run_number: "418",
    scope_id: "scope:1",
    started_at: "2026-04-02T14:15:00Z",
    status: "completed",
    triggering_actor: "ada",
    url: "https://github.example.test/sample/checkout-service/actions/runs/1234",
    workflow_name: "Build and Deploy",
    workflow_path: ".github/workflows/deploy.yml",
    ...overrides,
  };
}

function deploymentRow(overrides: Record<string, unknown> = {}) {
  return {
    branch: "main",
    commit_sha: "abc123def456",
    deployment_id: "dep-9001",
    environment: "prod",
    environment_url: "https://api.example.test",
    fact_id: "fact:dep:9001",
    log_url: "javascript:alert(1)",
    observed_at: "2026-04-02T14:22:00Z",
    original_environment: "production",
    production_environment: true,
    provider: "github_actions",
    provider_created_at: "2026-04-02T14:21:10Z",
    repository_id: "repository:checkout-service",
    scope_id: "scope:1",
    status: "success",
    status_id: "st-1",
    task: "deploy",
    transient_environment: false,
    ...overrides,
  };
}

function renderWorkbench(
  client: EshuApiClient,
  initialUrl: string,
  source: "live" | "demo" = "live",
) {
  const model =
    source === "demo"
      ? { ...modelFromSnapshot(emptySnapshot("demo")), source: "demo" as const }
      : modelFromSnapshot(emptySnapshot("live"));
  return render(
    <MemoryRouter initialEntries={[initialUrl]}>
      <Routes>
        <Route
          element={
            <>
              <CICDRunCorrelationsPage client={client} model={model} />
              <LocationProbe />
            </>
          }
          path="/ci-cd/run-correlations"
        />
      </Routes>
    </MemoryRouter>,
  );
}

describe("CI/CD Workbench tabs, paging, pivots, and demo reset", () => {
  it("switches inventory group_by, pages inventory by offset, and supports Runs -> Correlate pivot with environment", async () => {
    const calls: string[] = [];
    const client = {
      get: async (path: string) => {
        calls.push(path);
        if (path.startsWith("/api/v0/ci-cd/runs")) {
          return {
            data: { count: 1, limit: 25, runs: [runRow()], truncated: false },
            error: null,
            truth: truthEnvelope("ci_cd.runs.list"),
          };
        }
        if (path.startsWith("/api/v0/ci-cd/deployments")) {
          return {
            data: { count: 1, deployments: [deploymentRow()], limit: 25, truncated: false },
            error: null,
            truth: truthEnvelope("ci_cd.deployments.list"),
          };
        }
        if (path.includes("/count")) {
          return {
            data: countPayload(),
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        if (path.includes("/inventory")) {
          const isEnv = path.includes("group_by=environment");
          const isOffset1 = path.includes("offset=1");
          return {
            data: isEnv
              ? {
                  buckets: [
                    isOffset1
                      ? { count: 12, dimension: "environment", value: "stage" }
                      : { count: 30, dimension: "environment", value: "prod" },
                  ],
                  count: 1,
                  group_by: "environment",
                  limit: 25,
                  next_offset: isOffset1 ? null : 1,
                  offset: isOffset1 ? 1 : 0,
                  scope: { repository_id: "repository:checkout-service" },
                  truncated: !isOffset1,
                }
              : inventoryPayload(),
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

    renderWorkbench(client, "/ci-cd/run-correlations?repository_id=repository:checkout-service");
    await screen.findByRole("button", { name: "12345" });

    // Inventory group_by + offset paging does not refetch count.
    const countCallsBefore = calls.filter((c) => c.includes("/count")).length;
    fireEvent.change(screen.getByLabelText("Group inventory by"), {
      target: { value: "environment" },
    });
    const prodBucket = await screen.findByRole("button", { name: /prod 30 rows/i });
    expect(prodBucket.textContent).toBe("prod 30 rows");
    expect(calls.filter((c) => c.includes("/count")).length).toBe(countCallsBefore);

    const invNav = screen.getByRole("navigation", { name: "Inventory pages" });
    fireEvent.click(within(invNav).getByRole("button", { name: "Next" }));
    await screen.findByRole("button", { name: /stage 12 rows/i });
    expect(
      calls.some((c) => c.includes("/inventory?group_by=environment") && c.includes("offset=1")),
    ).toBe(true);

    // Switch to Workflow runs, inspect safe URL, and pivot to Correlations (preserving environment!).
    fireEvent.click(screen.getByRole("tab", { name: "Workflow runs" }));
    await screen.findByRole("button", { name: "Build and Deploy" });
    fireEvent.click(screen.getByRole("button", { name: "Build and Deploy" }));
    const runInspector = screen.getByTestId("cicd-run-inspector");
    expect(within(runInspector).getByRole("link", { name: "Provider run" })).toHaveAttribute(
      "href",
      "https://github.example.test/sample/checkout-service/actions/runs/1234",
    );
    fireEvent.click(within(runInspector).getByRole("button", { name: "Correlate run" }));
    await waitFor(() => {
      const loc = screen.getByTestId("ci-cd-location").textContent ?? "";
      expect(loc).toContain("repository_id=repository%3Acheckout-service");
      expect(loc).toContain("provider=github_actions");
      expect(loc).toContain("provider_run_id=1234");
      expect(loc).toContain("environment=prod");
      expect(loc).not.toContain("tab=");
    });

    // Switch to Deployments, verify unsafe javascript: log_url omitted, and pivot back.
    fireEvent.click(screen.getByRole("tab", { name: "Deployments" }));
    await screen.findByRole("button", { name: "dep-9001" });
    fireEvent.click(screen.getByRole("button", { name: "dep-9001" }));
    const depInspector = screen.getByTestId("cicd-deployment-inspector");
    expect(within(depInspector).getByRole("link", { name: "Environment URL" })).toHaveAttribute(
      "href",
      "https://api.example.test/",
    );
    expect(within(depInspector).queryByRole("link", { name: "Deployment logs" })).toBeNull();

    fireEvent.click(within(depInspector).getByRole("button", { name: "Correlate deployment" }));
    await waitFor(() => {
      const loc = screen.getByTestId("ci-cd-location").textContent ?? "";
      expect(loc).toContain("repository_id=repository%3Acheckout-service");
      expect(loc).toContain("commit_sha=abc123def456");
      expect(loc).toContain("environment=prod");
    });
  });

  it("handles empty limit as 25, retries unchanged submits, and recovers from failed Next on Runs and Deployments", async () => {
    const calls: string[] = [];
    let failRunsPage2 = true;
    let failDepsPage2 = true;
    const client = {
      get: async (path: string) => {
        calls.push(path);
        if (path.startsWith("/api/v0/ci-cd/runs")) {
          if (path.includes("cursor=runs-p2")) {
            if (failRunsPage2) throw new Error("runs page 2 timeout");
            return {
              data: {
                count: 1,
                limit: 25,
                runs: [runRow({ run_id: "1235", workflow_name: "Nightly Audit" })],
                truncated: false,
              },
              error: null,
              truth: truthEnvelope("ci_cd.runs.list"),
            };
          }
          return {
            data: {
              count: 1,
              limit: 25,
              next_cursor: "runs-p2",
              runs: [runRow()],
              truncated: true,
            },
            error: null,
            truth: truthEnvelope("ci_cd.runs.list"),
          };
        }
        if (path.startsWith("/api/v0/ci-cd/deployments")) {
          if (path.includes("cursor=deps-p2")) {
            if (failDepsPage2) throw new Error("deployments page 2 timeout");
            return {
              data: {
                count: 1,
                deployments: [deploymentRow({ deployment_id: "dep-9002" })],
                limit: 25,
                truncated: false,
              },
              error: null,
              truth: truthEnvelope("ci_cd.deployments.list"),
            };
          }
          return {
            data: {
              count: 1,
              deployments: [deploymentRow()],
              limit: 25,
              next_cursor: "deps-p2",
              truncated: true,
            },
            error: null,
            truth: truthEnvelope("ci_cd.deployments.list"),
          };
        }
        return {
          data: countPayload(),
          error: null,
          truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
        };
      },
    } as unknown as EshuApiClient;

    renderWorkbench(client, "/ci-cd/run-correlations?tab=runs");
    await screen.findByRole("button", { name: "Build and Deploy" });

    // Clearing Limit sends limit=25 (not limit=1) and refetches on unchanged submit.
    const beforeEmptyLimit = calls.length;
    fireEvent.change(screen.getByLabelText("Limit"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Filter runs" }));
    await waitFor(() => {
      expect(calls.slice(beforeEmptyLimit)).toContain("/api/v0/ci-cd/runs?limit=25");
    });

    // Page 2 fails -> Retry page recovers in place without losing cursor.
    const runsNav = screen.getByRole("navigation", { name: "Workflow runs pages" });
    fireEvent.click(within(runsNav).getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/runs page 2 timeout/i)).toBeInTheDocument();
    expect(within(runsNav).getByRole("button", { name: "Previous" })).toBeEnabled();

    failRunsPage2 = false;
    fireEvent.click(within(runsNav).getByRole("button", { name: "Retry page" }));
    await screen.findByRole("button", { name: "Nightly Audit" });

    // Switch to Deployments: verify empty limit -> 25 and failed Next -> Retry page.
    fireEvent.click(screen.getByRole("tab", { name: "Deployments" }));
    await screen.findByRole("button", { name: "dep-9001" });

    const beforeDepSubmit = calls.length;
    fireEvent.change(screen.getByLabelText("Limit"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Filter deployments" }));
    await waitFor(() => {
      expect(calls.slice(beforeDepSubmit)).toContain("/api/v0/ci-cd/deployments?limit=25");
    });

    const depsNav = screen.getByRole("navigation", { name: "Deployments pages" });
    fireEvent.click(within(depsNav).getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/deployments page 2 timeout/i)).toBeInTheDocument();

    failDepsPage2 = false;
    fireEvent.click(within(depsNav).getByRole("button", { name: "Retry page" }));
    await screen.findByRole("button", { name: "dep-9002" });
  });

  it("persists demo-mode Reset across tab switches", async () => {
    const client = {
      get: async (path: string) => {
        if (path.startsWith("/api/v0/ci-cd/runs")) {
          return {
            data: { count: 0, limit: 25, runs: [], truncated: false },
            error: null,
            truth: truthEnvelope("ci_cd.runs.list"),
          };
        }
        if (path.includes("/count")) {
          return {
            data: countPayload(),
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

    renderWorkbench(client, "/ci-cd/run-correlations", "demo");

    await screen.findAllByText("42");
    expect(screen.getByLabelText("Repository id")).toHaveValue("repository:checkout-service");
    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    await waitFor(() => {
      expect(screen.getByLabelText("Repository id")).toHaveValue("");
    });

    fireEvent.click(screen.getByRole("tab", { name: "Workflow runs" }));
    await screen.findByRole("button", { name: "Filter runs" });
    fireEvent.click(screen.getByRole("tab", { name: "Correlations" }));
    await waitFor(() => {
      expect(screen.getByLabelText("Repository id")).toHaveValue("");
    });
  });
});
