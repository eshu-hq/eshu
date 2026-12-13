import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import { CICDRunCorrelationsPage } from "./CICDRunCorrelationsPage";
import type { EshuApiClient } from "../api/client";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";

describe("CICDRunCorrelationsPage", () => {
  it("loads deep-linked run correlations with truth, rollups, badges, inspector, and evidence gaps", async () => {
    const calls: string[] = [];
    const client = {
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

    render(
      <MemoryRouter
        initialEntries={["/ci-cd/run-correlations?repository_id=repo-api&environment=prod"]}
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
        "/api/v0/ci-cd/run-correlations?repository_id=repo-api&environment=prod&limit=25",
      ]);
    });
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

    // Open correlation detail inspector
    fireEvent.click(screen.getByRole("button", { name: "12345" }));
    const inspector = screen.getByTestId("cicd-correlation-inspector");
    expect(within(inspector).getByText("correlation-1")).toBeInTheDocument();
    expect(within(inspector).getByText("fact-run")).toBeInTheDocument();
    expect(within(inspector).getByText("fact-artifact")).toBeInTheDocument();
  });

  it("submits filters into a deep-linkable bounded run-correlation URL and retries unchanged submit", async () => {
    const calls: string[] = [];
    const client = {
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

    const beforeRetryCount = calls.length;
    fireEvent.click(screen.getByRole("button", { name: "Review runs" }));
    await waitFor(() => {
      expect(calls.length).toBeGreaterThan(beforeRetryCount);
    });
  });

  it("pages correlations and inventory independently and filters on bucket click", async () => {
    const calls: string[] = [];
    const client = {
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
                  scope: { repository_id: "repo-api" },
                  truncated: !isOffset1,
                }
              : inventoryPayload(),
            error: null,
            truth: truthEnvelope("ci_cd.run_correlations.aggregate"),
          };
        }
        const isPage2 = path.includes("after_correlation_id=correlation-1");
        return {
          data: isPage2
            ? {
                ...listPayload(),
                correlations: [
                  {
                    ...listPayload().correlations[0],
                    correlation_id: "correlation-2",
                    environment_evidence: "declared",
                    run_id: "12346",
                  },
                ],
                next_cursor: undefined,
                truncated: false,
              }
            : {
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

    await screen.findByRole("button", { name: "12345" });

    // Page correlations forward without refetching count
    const countCallsBefore = calls.filter((c) => c.includes("/count")).length;
    const listNav = screen.getByRole("navigation", { name: "Run correlations pages" });
    fireEvent.click(within(listNav).getByRole("button", { name: "Next" }));

    await screen.findByRole("button", { name: "12346" });
    expect(screen.getByText("declared")).toBeInTheDocument();
    expect(calls.filter((c) => c.includes("/count")).length).toBe(countCallsBefore);

    // Change inventory group_by to environment -> only inventory refetches
    fireEvent.change(screen.getByLabelText("Group inventory by"), {
      target: { value: "environment" },
    });
    await screen.findByRole("button", { name: /prod 30 rows/i });
    expect(calls.filter((c) => c.includes("/count")).length).toBe(countCallsBefore);

    // Page inventory forward using offset
    const invNav = screen.getByRole("navigation", { name: "Inventory pages" });
    fireEvent.click(within(invNav).getByRole("button", { name: "Next" }));
    await screen.findByRole("button", { name: /stage 12 rows/i });
    expect(
      calls.some((c) => c.includes("/inventory?group_by=environment") && c.includes("offset=1")),
    ).toBe(true);
  });

  it("loads Workflow runs and Deployments lazy tabs and pivots back to Correlations", async () => {
    const calls: string[] = [];
    const client = {
      get: async (path: string) => {
        calls.push(path);
        if (path.startsWith("/api/v0/ci-cd/runs")) {
          return {
            data: {
              count: 1,
              limit: 25,
              runs: [
                {
                  actor: "release-bot",
                  branch: "main",
                  commit_sha: "abc123def456",
                  environment: "prod",
                  event: "push",
                  fact_id: "fact:run:1234",
                  observed_at: "2026-04-02T14:21:00Z",
                  provider: "github_actions",
                  repository_id: "repo-api",
                  result: "success",
                  run_attempt: "1",
                  run_id: "1234",
                  run_number: "418",
                  scope_id: "scope:1",
                  started_at: "2026-04-02T14:15:00Z",
                  status: "completed",
                  triggering_actor: "ada",
                  url: "https://github.example.test/sample/repo-api/actions/runs/1234",
                  workflow_name: "Build and Deploy",
                  workflow_path: ".github/workflows/deploy.yml",
                },
              ],
              truncated: false,
            },
            error: null,
            truth: truthEnvelope("ci_cd.runs.list"),
          };
        }
        if (path.startsWith("/api/v0/ci-cd/deployments")) {
          return {
            data: {
              count: 1,
              deployments: [
                {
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
                  repository_id: "repo-api",
                  scope_id: "scope:1",
                  status: "success",
                  status_id: "st-1",
                  task: "deploy",
                  transient_environment: false,
                },
              ],
              limit: 25,
              truncated: false,
            },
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

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations?repository_id=repo-api"]}>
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

    await screen.findByRole("button", { name: "12345" });

    // Switch to Workflow runs tab
    fireEvent.click(screen.getByRole("tab", { name: "Workflow runs" }));
    await screen.findByRole("button", { name: "Build and Deploy" });
    expect(screen.getByTestId("ci-cd-location")).toHaveTextContent("tab=runs");

    // Inspect workflow run & verify safe external URL
    fireEvent.click(screen.getByRole("button", { name: "Build and Deploy" }));
    const runInspector = screen.getByTestId("cicd-run-inspector");
    expect(within(runInspector).getByRole("link", { name: "Provider run" })).toHaveAttribute(
      "href",
      "https://github.example.test/sample/repo-api/actions/runs/1234",
    );

    // Switch to Deployments tab & inspect (unsafe javascript: log_url omitted!)
    fireEvent.click(screen.getByRole("tab", { name: "Deployments" }));
    await screen.findByRole("button", { name: "dep-9001" });
    expect(screen.getAllByText("production").length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole("button", { name: "dep-9001" }));
    const depInspector = screen.getByTestId("cicd-deployment-inspector");
    expect(within(depInspector).getByRole("link", { name: "Environment URL" })).toHaveAttribute(
      "href",
      "https://api.example.test/",
    );
    expect(within(depInspector).queryByRole("link", { name: "Deployment logs" })).toBeNull();

    // Pivot from Deployment back to Correlations
    fireEvent.click(within(depInspector).getByRole("button", { name: "Correlate deployment" }));
    await waitFor(() => {
      expect(screen.getByTestId("ci-cd-location")).toHaveTextContent(
        "/ci-cd/run-correlations?repository_id=repo-api&commit_sha=abc123def456&environment=prod",
      );
    });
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

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations"]}>
        <CICDRunCorrelationsPage
          client={client}
          model={{ ...modelFromSnapshot(emptySnapshot("demo")), source: "demo" }}
        />
      </MemoryRouter>,
    );

    await screen.findAllByText("42");
    expect(screen.getByLabelText("Repository id")).toHaveValue("repository:checkout-service");
    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    await waitFor(() => {
      expect(screen.getByLabelText("Repository id")).toHaveValue("");
    });

    // Switch to Runs and back to Correlations: demo defaults must stay cleared
    fireEvent.click(screen.getByRole("tab", { name: "Workflow runs" }));
    await screen.findByRole("button", { name: "Filter runs" });
    fireEvent.click(screen.getByRole("tab", { name: "Correlations" }));
    await waitFor(() => {
      expect(screen.getByLabelText("Repository id")).toHaveValue("");
    });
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
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="ci-cd-location">{location.pathname + location.search}</output>;
}

function truthEnvelope(capability: string) {
  return {
    basis: "semantic_facts",
    capability,
    freshness: { state: "fresh" },
    level: "derived",
    profile: "local_authoritative",
  };
}

function countPayload(): Record<string, unknown> {
  return {
    by_environment: { prod: 30, stage: 12 },
    by_outcome: { derived: 10, exact: 32 },
    by_provider: { github_actions: 42 },
    scope: { environment: "prod", repository_id: "repo-api" },
    total_correlations: 42,
  };
}

function inventoryPayload(): Record<string, unknown> {
  return {
    buckets: [
      { count: 32, dimension: "outcome", value: "exact" },
      { count: 10, dimension: "outcome", value: "derived" },
    ],
    count: 2,
    group_by: "outcome",
    limit: 25,
    next_offset: null,
    offset: 0,
    scope: { environment: "prod", repository_id: "repo-api" },
    truncated: false,
  };
}

function listPayload() {
  return {
    collector_readiness: {
      collector_kind: "ci_cd_run",
      counts: { results_returned: 1, results_truncated: false },
      readiness_state: "ready_with_results",
    },
    correlations: [
      {
        artifact_digest: "sha256:abc",
        canonical_target: "checkout-api",
        canonical_writes: 1,
        commit_sha: "abc123",
        correlation_id: "correlation-1",
        correlation_kind: "workflow_artifact",
        environment: "prod",
        environment_evidence: "deploy_event",
        evidence_fact_ids: ["fact-run", "fact-artifact"],
        image_ref: "registry.example.test/team/api:prod",
        outcome: "exact",
        provider: "github_actions",
        provenance_only: false,
        reason: "workflow artifact digest matched image identity",
        repository_id: "repo-api",
        run_id: "12345",
      },
    ],
    count: 1,
    evidence_summary: {
      live_run_correlations: { count: 1, state: "present", truncated: false },
      missing_evidence: ["ci_run_to_image_artifact_evidence_missing"],
      run_artifact_evidence: {
        ambiguous_count: 0,
        artifact_digest_count: 1,
        count: 1,
        image_ref_count: 1,
        state: "present",
      },
      static_workflow_artifacts: {
        candidate_pool_status: "unknown_at_limit",
        count: 2,
        evidence_class: "workflow_image_ref",
        image_ref_count: 1,
        paths: [".github/workflows/deploy.yml"],
        state: "present",
        truncated: false,
      },
    },
    limit: 25,
    truncated: false,
  };
}
