import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { vi } from "vitest";

import { ServiceReportPage } from "./ServiceReportPage";
import { EshuApiHttpError, type EshuApiClient } from "../api/client";
import type { EshuEnvelope } from "../api/envelope";
import type { ServiceInvestigationResponse } from "../api/serviceInvestigation";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";

function liveModel() {
  return modelFromSnapshot(emptySnapshot("live"));
}

function modelWithService(name: string) {
  return modelFromSnapshot({
    ...emptySnapshot("live"),
    services: [
      {
        id: `svc:${name}`,
        name,
        kind: "service",
        repo: `${name}-repo`,
        environments: [],
        truth: "exact",
        freshness: "fresh",
      },
    ],
  });
}

function reportEnvelope(
  data: ServiceInvestigationResponse | null,
  truthState: "fresh" | "stale" = "fresh",
): EshuEnvelope<ServiceInvestigationResponse> {
  return {
    data,
    error: null,
    truth:
      data === null
        ? null
        : {
            capability: "service.investigation.read",
            freshness: { state: truthState },
            level: "derived",
            profile: "local_authoritative",
          },
  };
}

function fullReport(): ServiceInvestigationResponse {
  return {
    coverage_summary: {
      state: "partial",
      reason: "only deploy evidence indexed",
      repository_count: 3,
      repositories_with_evidence_count: 1,
      truncated: true,
    },
    evidence_families_found: ["deployment", "source"],
    investigation_findings: [
      { family: "deployment", evidence_path: "deploy/ecs.tf", summary: "ECS service declared" },
    ],
    recommended_next_calls: [
      {
        tool: "get_service_story",
        arguments: { workload_id: "payments" },
        reason: "open the dependency graph",
      },
      {
        tool: "trace_deployment_chain",
        arguments: { service_id: "svc-1" },
        reason: "trace the deploy chain",
      },
    ],
    repositories_with_evidence: [
      { repo_name: "payments-repo", roles: ["service"], evidence_families: ["deployment"] },
    ],
    service_story_path: "/api/v0/services/payments/story",
    service_context_path: "/api/v0/services/payments/context",
  };
}

function manyFindingsReport(count: number): ServiceInvestigationResponse {
  return {
    ...fullReport(),
    investigation_findings: Array.from({ length: count }, (_, index) => ({
      evidence_path: `deploy/part-${index}.tf`,
      family: "deployment",
      summary: `finding number ${index}`,
    })),
  };
}

function clientReturning(env: EshuEnvelope<ServiceInvestigationResponse>): {
  client: EshuApiClient;
  paths: string[];
} {
  const paths: string[] = [];
  const client = {
    get: vi.fn(async (path: string) => {
      paths.push(path);
      return env;
    }),
  } as unknown as EshuApiClient;
  return { client, paths };
}

function contextEnvelope() {
  return {
    data: {
      environments: ["prod"],
      infrastructure: [{ kind: "terraform", name: "demo-infra", provider: "demo" }],
      name: "payments",
    },
    error: null,
    truth: null,
  };
}

function renderAt(path: string, client: EshuApiClient, model = liveModel()) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route
          path="/service-report"
          element={<ServiceReportPage client={client} model={model} onOpenService={vi.fn()} />}
        />
        <Route
          path="/service-report/:serviceName"
          element={<ServiceReportPage client={client} model={model} onOpenService={vi.fn()} />}
        />
      </Routes>
    </MemoryRouter>,
  );
}

describe("ServiceReportPage", () => {
  it("renders the heading and a service input", () => {
    const { client } = clientReturning(reportEnvelope(fullReport()));
    renderAt("/service-report", client);
    expect(screen.getByText("Services · Service Report")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "Service intelligence report" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Service name" })).toBeInTheDocument();
  });

  it("renders the three workbench tabs", () => {
    const { client } = clientReturning(reportEnvelope(fullReport()));
    renderAt("/service-report/payments", client);
    expect(
      screen.getByRole("tab", { name: "Investigation Packet & Citations" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("tab", { name: "Runtime Context & Infrastructure" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Evidence Gaps & Raw Sections" })).toBeInTheDocument();
  });

  it("auto-loads a default catalog service on open when none is selected", async () => {
    const { client, paths } = clientReturning(reportEnvelope(fullReport()));
    render(
      <MemoryRouter initialEntries={["/service-report"]}>
        <Routes>
          <Route
            path="/service-report"
            element={
              <ServiceReportPage
                client={client}
                model={modelWithService("acme-app")}
                onOpenService={vi.fn()}
              />
            }
          />
          <Route
            path="/service-report/:serviceName"
            element={
              <ServiceReportPage
                client={client}
                model={modelWithService("acme-app")}
                onOpenService={vi.fn()}
              />
            }
          />
        </Routes>
      </MemoryRouter>,
    );
    await waitFor(() => expect(paths).toEqual(["/api/v0/investigations/services/acme-app"]));
    expect(await screen.findByText("payments-repo")).toBeInTheDocument();
  });

  it("issues zero context requests while the packet tab is active", async () => {
    const { client, paths } = clientReturning(reportEnvelope(fullReport()));
    renderAt("/service-report/payments", client);
    await screen.findByText("ECS service declared");
    expect(paths).toEqual(["/api/v0/investigations/services/payments"]);
  });

  it("fetches bounded context only after selecting the context tab", async () => {
    const paths: string[] = [];
    const client = {
      get: vi.fn(async (path: string) => {
        paths.push(path);
        if (path.includes("/context")) {
          return contextEnvelope();
        }
        return reportEnvelope(fullReport());
      }),
    } as unknown as EshuApiClient;
    renderAt("/service-report/payments", client);
    await screen.findByText("ECS service declared");
    fireEvent.click(screen.getByRole("tab", { name: "Runtime Context & Infrastructure" }));
    await waitFor(() =>
      expect(paths).toContain(
        "/api/v0/services/payments/context?downstream_read_limit=25&evidence_detail=handles",
      ),
    );
    expect(await screen.findByText("demo-infra")).toBeInTheDocument();
  });

  it("derives evidence gaps on the gaps tab with raw citations", async () => {
    const { client } = clientReturning(reportEnvelope(fullReport()));
    renderAt("/service-report/payments", client);
    await screen.findByText("ECS service declared");
    fireEvent.click(screen.getByRole("tab", { name: "Evidence Gaps & Raw Sections" }));
    expect(await screen.findByTestId("srp-gaps")).toBeInTheDocument();
    expect(screen.getByText("Packet truncated at server bounds")).toBeInTheDocument();
    expect(screen.getByText("/api/v0/services/payments/context")).toBeInTheDocument();
  });

  it("deep-loads a report and renders coverage, findings, and scope", async () => {
    const { client, paths } = clientReturning(reportEnvelope(fullReport()));
    renderAt("/service-report/payments", client);

    await waitFor(() => expect(paths).toEqual(["/api/v0/investigations/services/payments"]));
    expect(await screen.findByRole("region", { name: "Coverage" })).toHaveTextContent(/partial/i);
    expect(screen.getByText("only deploy evidence indexed")).toBeInTheDocument();
    expect(screen.getByText("ECS service declared")).toBeInTheDocument();
    expect(screen.getByText("payments-repo")).toBeInTheDocument();
    expect(screen.getByText(/truncated/i)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /evidence graph/i })).toHaveAttribute(
      "href",
      "/service-story/payments",
    );
  });

  it("paginates long finding lists client-side without new requests", async () => {
    const { client, paths } = clientReturning(reportEnvelope(manyFindingsReport(12)));
    renderAt("/service-report/payments", client);
    await screen.findByText("finding number 0");
    expect(screen.getByText("1–10 of 12")).toBeInTheDocument();
    expect(screen.queryByText("finding number 11")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("finding number 11")).toBeInTheDocument();
    expect(screen.getByText("11–12 of 12")).toBeInTheDocument();
    expect(paths).toEqual(["/api/v0/investigations/services/payments"]);
  });

  it("makes a routable suggested investigation clickable and leaves an unroutable one inert", async () => {
    const { client } = clientReturning(reportEnvelope(fullReport()));
    renderAt("/service-report/payments", client);

    const investigations = await screen.findByTestId("suggested-investigations");
    expect(
      within(investigations).getByRole("link", { name: /open the dependency graph/i }),
    ).toHaveAttribute("href", "/service-story/payments");
    expect(within(investigations).getByText("trace the deploy chain")).toBeInTheDocument();
    expect(
      within(investigations).queryByRole("link", { name: /trace the deploy chain/i }),
    ).toBeNull();
  });

  it("clears a stale report when navigating back to the bare route", async () => {
    const { client } = clientReturning(reportEnvelope(fullReport()));
    function Nav(): React.JSX.Element {
      const navigate = useNavigate();
      return (
        <button
          onClick={() => {
            void navigate("/service-report");
          }}
          type="button"
        >
          to bare
        </button>
      );
    }
    render(
      <MemoryRouter initialEntries={["/service-report/payments"]}>
        <Routes>
          <Route
            path="/service-report"
            element={
              <>
                <Nav />
                <ServiceReportPage client={client} model={liveModel()} onOpenService={vi.fn()} />
              </>
            }
          />
          <Route
            path="/service-report/:serviceName"
            element={
              <>
                <Nav />
                <ServiceReportPage client={client} model={liveModel()} onOpenService={vi.fn()} />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByText("ECS service declared")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "to bare" }));
    await waitFor(() => expect(screen.queryByText("ECS service declared")).not.toBeInTheDocument());
  });

  it("recovers through Retry after a failure", async () => {
    let mode: "fail" | "ok" = "fail";
    const client = {
      get: vi.fn(async () => {
        if (mode === "fail") {
          return {
            data: null,
            error: { code: "unavailable", message: "investigation capability disabled" },
            truth: null,
          };
        }
        return reportEnvelope(fullReport());
      }),
    } as unknown as EshuApiClient;
    renderAt("/service-report/payments", client);
    expect(
      await screen.findByText("unavailable: investigation capability disabled"),
    ).toBeInTheDocument();

    mode = "ok";
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("ECS service declared")).toBeInTheDocument();
    expect(screen.queryByText("investigation capability disabled")).not.toBeInTheDocument();
  });

  it("clears stale rows when navigating to a service whose fetch fails", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/ghost")) {
          return {
            data: null,
            error: { code: "not_found", message: "service not found" },
            truth: null,
          };
        }
        return reportEnvelope(fullReport());
      }),
    } as unknown as EshuApiClient;
    function Nav(): React.JSX.Element {
      const navigate = useNavigate();
      return (
        <button
          onClick={() => {
            void navigate("/service-report/ghost");
          }}
          type="button"
        >
          to ghost
        </button>
      );
    }
    render(
      <MemoryRouter initialEntries={["/service-report/payments"]}>
        <Routes>
          <Route
            path="/service-report"
            element={
              <>
                <Nav />
                <ServiceReportPage client={client} model={liveModel()} onOpenService={vi.fn()} />
              </>
            }
          />
          <Route
            path="/service-report/:serviceName"
            element={
              <>
                <Nav />
                <ServiceReportPage client={client} model={liveModel()} onOpenService={vi.fn()} />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByText("ECS service declared")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "to ghost" }));
    expect(await screen.findByText("not_found: service not found")).toBeInTheDocument();
    expect(screen.queryByText("ECS service declared")).not.toBeInTheDocument();
  });

  it("shows an empty state when the report has no evidence", async () => {
    const empty: ServiceInvestigationResponse = { coverage_summary: { state: "unknown" } };
    const { client } = clientReturning(reportEnvelope(empty));
    renderAt("/service-report/payments", client);
    expect(await screen.findByText(/No investigation evidence/i)).toBeInTheDocument();
  });

  it("keeps a stale freshness state visible", async () => {
    const { client } = clientReturning(reportEnvelope(fullReport(), "stale"));
    renderAt("/service-report/payments", client);
    expect(await screen.findByText("stale")).toBeInTheDocument();
  });

  it("shows an API failure without rendering stale report content", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: null,
        error: { code: "unavailable", message: "investigation capability disabled" },
        truth: null,
      })),
    } as unknown as EshuApiClient;

    renderAt("/service-report/payments", client);
    expect(
      await screen.findByText("unavailable: investigation capability disabled"),
    ).toBeInTheDocument();
    expect(screen.queryByText("ECS service declared")).not.toBeInTheDocument();
  });

  it("renders the error state when the client throws a non-2xx error", async () => {
    const client = {
      get: vi.fn(async () => {
        throw new EshuApiHttpError(404, { code: "not_found", message: "service not found" });
      }),
    } as unknown as EshuApiClient;

    renderAt("/service-report/ghost", client);
    expect(await screen.findByText("not_found: service not found")).toBeInTheDocument();
    expect(screen.queryByText("ECS service declared")).not.toBeInTheDocument();
  });

  it("surfaces Context tab 404/thrown errors with Retry recovery, clears stale rows, and renders Go result_limits caps", async () => {
    let contextCall = 0;
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/context")) {
          contextCall += 1;
          if (contextCall === 1) {
            return {
              data: {
                deployment_overview: { environments: ["prod"] },
                infrastructure: [{ kind: "terraform", name: "stale-infra-row", provider: "demo" }],
                name: "payments",
              },
              error: null,
              truth: null,
            };
          }
          if (contextCall === 2) {
            throw new EshuApiHttpError(404, { code: "not_found", message: "context missing" });
          }
          return {
            data: {
              deployment_overview: { environments: ["prod"] },
              infrastructure: [{ kind: "terraform", name: "recovered-infra", provider: "demo" }],
              limitations: ["infrastructure_rows_truncated", "provisioning chains omitted"],
              name: "payments",
              partial_reasons: ["infrastructure_rows_truncated", "provisioning chains omitted"],
              result_limits: {
                downstream_read_limit: 25,
                infrastructure_count: 87,
                limit: 50,
                truncated: true,
              },
            },
            error: null,
            truth: null,
          };
        }
        return reportEnvelope(fullReport());
      }),
    } as unknown as EshuApiClient;

    renderAt("/service-report/payments?tab=context", client);
    expect(await screen.findByText("stale-infra-row")).toBeInTheDocument();

    // Switch to another service whose context 404s; stale rows must clear.
    fireEvent.change(screen.getByLabelText("Service name"), { target: { value: "orders-api" } });
    fireEvent.click(screen.getByRole("button", { name: "Open report" }));
    fireEvent.click(screen.getByRole("tab", { name: "Runtime Context & Infrastructure" }));
    expect(await screen.findByTestId("srp-context-error")).toHaveTextContent(
      "not_found: context missing",
    );
    expect(screen.queryByText("stale-infra-row")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("recovered-infra")).toBeInTheDocument();
    expect(screen.getByTestId("srp-context-degraded")).toHaveTextContent(
      "infrastructure_rows_truncated",
    );
    expect(screen.getByTestId("srp-infrastructure")).toHaveTextContent(/87 total/);
    // Cloud resources had no cloud-specific degradation reason.
    expect(screen.getByTestId("srp-cloud-resources")).toHaveTextContent(
      "No cloud resources returned.",
    );
  });

  it("renders Context tab cleanly when Go resolves a workload:<name> handle to its canonical name", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/context")) {
          return {
            data: {
              deployment_overview: { environments: ["prod"] },
              infrastructure: [{ kind: "terraform", name: "canonical-infra", provider: "demo" }],
              name: "payments",
            },
            error: null,
            truth: null,
          };
        }
        return reportEnvelope(fullReport());
      }),
    } as unknown as EshuApiClient;

    renderAt("/service-report/workload:payments?tab=context", client);
    expect(await screen.findByText("canonical-infra")).toBeInTheDocument();
    expect(screen.queryByText("No context loaded for this service yet.")).not.toBeInTheDocument();
  });

  it("shows section-specific degradation notices and avoids false cloud 0+ caps on uncorrelated_cloud_resources_truncated", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/context")) {
          return {
            data: {
              cloud_resources: [],
              infrastructure: [],
              name: "payments",
              partial_reasons: ["infrastructure_read_degraded", "aws_enrichment_degraded"],
              uncorrelated_cloud_resources_truncated: true,
            },
            error: null,
            truth: null,
          };
        }
        return reportEnvelope(fullReport());
      }),
    } as unknown as EshuApiClient;

    renderAt("/service-report/payments?tab=context", client);
    expect(await screen.findByTestId("srp-infrastructure")).toHaveTextContent(
      "Infrastructure read was degraded; see limitations above.",
    );
    expect(screen.getByTestId("srp-cloud-resources")).toHaveTextContent(
      "Cloud resource read was degraded; see limitations above.",
    );
    expect(screen.queryByText("0+")).not.toBeInTheDocument();
    expect(screen.queryByText(/capped at 0/i)).not.toBeInTheDocument();
  });

  it("enables Open report when the user types a service name even if the catalog is empty", () => {
    const { client } = clientReturning(reportEnvelope(fullReport()));
    const emptyCatalog = { ...liveModel(), services: [] };
    renderAt("/service-report", client, emptyCatalog);

    const submitBtn = screen.getByRole("button", { name: "Open report" });
    expect(submitBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Service name"), { target: { value: "orders-api" } });
    expect(submitBtn).toBeEnabled();
  });

  it("reads matching ?service_id= on duplicate-name services, ignores mismatched IDs, and attaches service_id on chip click", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/context")) {
        return { data: { name: "runner" }, error: null, truth: null };
      }
      return reportEnvelope(fullReport());
    });
    const client = { get } as unknown as EshuApiClient;
    const dupModel = {
      ...liveModel(),
      services: [
        {
          id: "workload:repository:r_1:runner",
          name: "runner",
          kind: "service",
          lang: "Go",
          repo: "repo-1",
          status: "healthy",
          environments: [],
          truth: "exact" as const,
          freshness: "fresh" as const,
        },
        {
          id: "workload:repository:r_2:runner",
          name: "runner",
          kind: "service",
          lang: "Go",
          repo: "repo-2",
          status: "healthy",
          environments: [],
          truth: "exact" as const,
          freshness: "fresh" as const,
        },
      ],
    };

    const first = renderAt(
      "/service-report/runner?service_id=workload%3Arepository%3Ar_2%3Arunner",
      client,
      dupModel,
    );
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        "/api/v0/investigations/services/runner?service_id=workload%3Arepository%3Ar_2%3Arunner",
        expect.anything(),
      ),
    );
    expect(screen.getByRole("link", { name: "Open evidence graph" })).toHaveAttribute(
      "href",
      "/service-story/runner?service_id=workload%3Arepository%3Ar_2%3Arunner",
    );
    fireEvent.click(screen.getAllByRole("button", { name: "runner" })[0]!);
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        "/api/v0/investigations/services/runner?service_id=workload%3Arepository%3Ar_1%3Arunner",
        expect.anything(),
      ),
    );
    expect(screen.getByRole("link", { name: "Open evidence graph" })).toHaveAttribute(
      "href",
      "/service-story/runner?service_id=workload%3Arepository%3Ar_1%3Arunner",
    );
    first.unmount();

    get.mockClear();
    renderAt(
      "/service-report/runner?service_id=workload%3Arepository%3Ar_9%3Aother",
      client,
      dupModel,
    );
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith("/api/v0/investigations/services/runner", expect.anything()),
    );
    expect(screen.getByRole("link", { name: "Open evidence graph" })).toHaveAttribute(
      "href",
      "/service-story/runner",
    );

    // Combobox keeps both same-name workloads distinct; selecting one pins its exact service_id,
    // while typing the ambiguous name + submitting does not pin an arbitrary workload.
    const picker = screen.getByRole("combobox", { name: "Service name" });
    fireEvent.focus(picker);
    const options = screen.getAllByRole("option");
    expect(options).toHaveLength(2);
    const secondOpt = options.find(
      (el) => el.getAttribute("data-option-value") === "workload:repository:r_2:runner",
    );
    expect(secondOpt).toBeDefined();
    if (secondOpt) fireEvent.mouseDown(secondOpt);
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        "/api/v0/investigations/services/runner?service_id=workload%3Arepository%3Ar_2%3Arunner",
        expect.anything(),
      ),
    );

    get.mockClear();
    fireEvent.focus(picker);
    fireEvent.change(picker, { target: { value: "runner" } });
    fireEvent.click(screen.getByRole("button", { name: "Open report" }));
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith("/api/v0/investigations/services/runner", expect.anything()),
    );
  });
});
