import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { vi } from "vitest";

import { ServiceEvidenceGraphPage } from "./ServiceEvidenceGraphPage";
import {
  clientFor,
  deriveEnvelope,
  liveModel,
  modelWithService,
  renderServiceEvidenceGraphAt,
  supportedPacket,
} from "./ServiceEvidenceGraphPage.testSupport";
import { LocationProbe } from "./serviceStory/serviceStoryWorkbenchTestSupport";
import type { EshuApiClient } from "../api/client";

describe("ServiceEvidenceGraphPage", () => {
  it("renders the heading and a service input", () => {
    const { client } = clientFor(deriveEnvelope(supportedPacket()));
    renderServiceEvidenceGraphAt("/service-story", client);
    expect(screen.getByText("Services · Service Story")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Service evidence graph" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Service name" })).toBeInTheDocument();
  });

  it("auto-loads a default catalog service on open when none is selected", async () => {
    const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
    render(
      <MemoryRouter initialEntries={["/service-story"]}>
        <Routes>
          <Route
            path="/service-story"
            element={
              <ServiceEvidenceGraphPage
                client={client}
                model={modelWithService("acme-app")}
                onOpenService={vi.fn()}
              />
            }
          />
          <Route
            path="/service-story/:serviceName"
            element={
              <ServiceEvidenceGraphPage
                client={client}
                model={modelWithService("acme-app")}
                onOpenService={vi.fn()}
              />
            }
          />
        </Routes>
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(paths).toEqual(["/api/v0/services/acme-app/story", "/api/v0/visualizations/derive"]);
    });
    expect(await screen.findByText("billing")).toBeInTheDocument();
  });

  it("deep-loads a service story packet and renders nodes with truth labels", async () => {
    const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
    renderServiceEvidenceGraphAt("/service-story/payments", client);

    await waitFor(() => {
      expect(paths).toEqual(["/api/v0/services/payments/story", "/api/v0/visualizations/derive"]);
    });
    expect(await screen.findByText("billing")).toBeInTheDocument();
    expect(screen.getAllByText("payments").length).toBeGreaterThan(0);
    // Truth label is rendered as text, not color alone.
    expect(screen.getByText("visualization.derive")).toBeInTheDocument();
    expect(screen.getAllByText("exact").length).toBeGreaterThan(0);
    expect(screen.getByText("fresh")).toBeInTheDocument();
    // Bounded counts are visible so a partial subgraph is never read as complete.
    expect(screen.getByText(/of up to 60 nodes/)).toBeInTheDocument();
  });

  it("submits the form into a deep-linkable service story route", async () => {
    const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
    renderServiceEvidenceGraphAt("/service-story", client);

    fireEvent.change(screen.getByLabelText("Service name"), { target: { value: "payments" } });
    fireEvent.click(screen.getByRole("button", { name: "Show evidence graph" }));

    await waitFor(() => {
      expect(paths).toEqual(["/api/v0/services/payments/story", "/api/v0/visualizations/derive"]);
    });
  });

  it("shows a story error without rendering a stale graph", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: null,
        error: { code: "not_found", message: "service not found" },
        truth: null,
      })),
      post: vi.fn(),
    } as unknown as EshuApiClient;

    renderServiceEvidenceGraphAt("/service-story/ghost", client);
    expect(await screen.findByText("not_found: service not found")).toBeInTheDocument();
    expect(screen.queryByText("billing")).not.toBeInTheDocument();
  });

  it("clears a stale graph when navigating back to the bare route", async () => {
    const { client } = clientFor(deriveEnvelope(supportedPacket()));
    function Nav(): React.JSX.Element {
      const navigate = useNavigate();
      return (
        <button
          onClick={() => {
            void navigate("/service-story");
          }}
          type="button"
        >
          to bare
        </button>
      );
    }
    render(
      <MemoryRouter initialEntries={["/service-story/payments"]}>
        <Routes>
          <Route
            path="/service-story"
            element={
              <>
                <Nav />
                <ServiceEvidenceGraphPage
                  client={client}
                  model={liveModel()}
                  onOpenService={vi.fn()}
                />
              </>
            }
          />
          <Route
            path="/service-story/:serviceName"
            element={
              <>
                <Nav />
                <ServiceEvidenceGraphPage
                  client={client}
                  model={liveModel()}
                  onOpenService={vi.fn()}
                />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByText("billing")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "to bare" }));
    await waitFor(() => expect(screen.queryByText("billing")).not.toBeInTheDocument());
  });

  it("selects a node and opens the inline evidence panel", async () => {
    const { client } = clientFor(deriveEnvelope(supportedPacket()));
    renderServiceEvidenceGraphAt("/service-story/payments", client);

    const billing = await screen.findByText("billing");
    fireEvent.click(billing);

    const panel = await screen.findByRole("region", { name: /Evidence for billing/i });
    expect(within(panel).getByText("billing")).toBeInTheDocument();
    expect(within(panel).getByText(/upstream/)).toBeInTheDocument();
  });

  it("selects an evidence-lane pill and opens the inline evidence panel", async () => {
    const { client } = clientFor(deriveEnvelope(supportedPacket()));
    renderServiceEvidenceGraphAt("/service-story/payments", client);

    await screen.findByText("billing");
    fireEvent.click(screen.getByRole("button", { name: /DEPENDS_ON/ }));

    const panel = await screen.findByRole("region", { name: /Evidence for DEPENDS_ON/i });
    expect(within(panel).getByText("DEPENDS_ON")).toBeInTheDocument();
  });

  it("renders human relationship narratives with raw visualization ids as secondary diagnostics", async () => {
    const packet = supportedPacket({
      nodes: [
        {
          id: "viznode:service",
          type: "service",
          label: "api-demo-shop",
          category: "service",
          role: "workload",
        },
        {
          id: "viznode:argocd",
          type: "repository",
          label: "iac-eks-gitops",
          category: "deployment",
          role: "deployment_configuration",
        },
        {
          id: "viznode:multi-role",
          type: "repository",
          label: "terraform-stack-demo",
          category: "deployment",
          role: "deployment_configuration",
        },
      ],
      edges: [
        {
          id: "vizedge:provisions",
          source: "viznode:argocd",
          target: "viznode:service",
          relationship: "PROVISIONING_SOURCE_CHAIN",
          truth_label: "exact",
        },
        {
          id: "vizedge:consumed-by",
          source: "viznode:service",
          target: "viznode:multi-role",
          relationship: "CONSUMED_BY",
        },
      ],
    });
    const { client } = clientFor(deriveEnvelope(packet));
    renderServiceEvidenceGraphAt("/service-story/api-demo-shop", client);

    expect(
      await screen.findByText(
        "iac-eks-gitops (deployment configuration repository) provisions api-demo-shop (workload service)",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "api-demo-shop (workload service) is consumed by terraform-stack-demo (downstream repository)",
      ),
    ).toBeInTheDocument();
    const diagnostics = screen.getAllByLabelText("Relationship diagnostic IDs");
    expect(diagnostics[0]).toHaveTextContent("viznode:argocd → viznode:service");
  });

  describe("workbench shell", () => {
    it("switches between the three tabs and mounts only the active tab", async () => {
      const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
      renderServiceEvidenceGraphAt("/service-story/payments", client);
      expect(await screen.findByTestId("service-story-graph-tab")).toBeInTheDocument();
      await screen.findByText("billing");
      expect(screen.getByRole("tab", { name: "Story & Evidence Graph" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
      expect(screen.queryByTestId("service-story-context-tab")).not.toBeInTheDocument();

      fireEvent.click(screen.getByRole("tab", { name: "Context & Instances" }));
      expect(await screen.findByTestId("service-story-context-tab")).toBeInTheDocument();
      expect(screen.queryByTestId("service-story-graph-tab")).not.toBeInTheDocument();
      await waitFor(() => expect(paths).toContain("/api/v0/services/payments/context"));

      fireEvent.click(screen.getByRole("tab", { name: "Derived Lanes" }));
      expect(await screen.findByTestId("service-story-lanes-tab")).toBeInTheDocument();
      expect(screen.getByRole("tab", { name: "Derived Lanes" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
      expect(screen.queryByTestId("service-story-context-tab")).not.toBeInTheDocument();
      await screen.findByTestId("service-story-lanes-list");
    });

    it("forwards a workload:<name> alias to the story route unchanged and URL-encoded", async () => {
      const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
      renderServiceEvidenceGraphAt("/service-story/workload:payments", client);

      await waitFor(() => {
        expect(paths).toEqual([
          "/api/v0/services/workload%3Apayments/story",
          "/api/v0/visualizations/derive",
        ]);
      });
      expect(screen.getByLabelText("Service name")).toHaveValue("workload:payments");
      expect(await screen.findByText("billing")).toBeInTheDocument();
    });

    it("redirects the bare route to the default service and keeps the query string", async () => {
      const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
      const page = (
        <>
          <LocationProbe />
          <ServiceEvidenceGraphPage
            client={client}
            model={modelWithService("acme-app")}
            onOpenService={vi.fn()}
          />
        </>
      );
      render(
        <MemoryRouter initialEntries={["/service-story?tab=context&section=dependents"]}>
          <Routes>
            <Route element={page} path="/service-story" />
            <Route element={page} path="/service-story/:serviceName" />
          </Routes>
        </MemoryRouter>,
      );

      expect(await screen.findByTestId("service-story-context-tab")).toBeInTheDocument();
      expect(screen.getByTestId("location")).toHaveTextContent(
        "/service-story/acme-app?tab=context&section=dependents",
      );
      await waitFor(() => expect(paths).toEqual(["/api/v0/services/acme-app/context"]));
    });

    it("renders, switches tabs, and reloads without a Router", async () => {
      const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
      render(
        <ServiceEvidenceGraphPage
          client={client}
          model={modelWithService("acme-app")}
          onOpenService={vi.fn()}
        />,
      );

      expect(await screen.findByText("billing")).toBeInTheDocument();
      expect(paths).toEqual(["/api/v0/services/acme-app/story", "/api/v0/visualizations/derive"]);

      fireEvent.click(screen.getByRole("tab", { name: "Context & Instances" }));
      expect(await screen.findByTestId("service-story-context-tab")).toBeInTheDocument();
      await waitFor(() => expect(paths).toContain("/api/v0/services/acme-app/context"));

      // Same-name resubmit re-runs the active tab's load.
      const before = paths.length;
      fireEvent.click(screen.getByRole("button", { name: "Show evidence graph" }));
      await waitFor(() => expect(paths.length).toBeGreaterThan(before));
    });

    it("honors matching ?service_id= on duplicate-name services, ignores mismatched IDs, and propagates service_id on chip clicks", async () => {
      const { client, paths } = clientFor(deriveEnvelope(supportedPacket()));
      const base = modelWithService("runner");
      const dupModel = {
        ...base,
        services: [
          { ...base.services[0]!, id: "workload:repository:r_1:runner", name: "runner" },
          { ...base.services[0]!, id: "workload:repository:r_2:runner", name: "runner" },
        ],
      };

      const renderDup = (entry: string) =>
        render(
          <MemoryRouter initialEntries={[entry]}>
            <Routes>
              <Route
                element={
                  <>
                    <LocationProbe />
                    <ServiceEvidenceGraphPage
                      client={client}
                      model={dupModel}
                      onOpenService={vi.fn()}
                    />
                  </>
                }
                path="/service-story/:serviceName"
              />
            </Routes>
          </MemoryRouter>,
        );

      const first = renderDup(
        "/service-story/runner?service_id=workload%3Arepository%3Ar_2%3Arunner",
      );
      await waitFor(() =>
        expect(paths).toContain(
          "/api/v0/services/runner/story?service_id=workload%3Arepository%3Ar_2%3Arunner",
        ),
      );

      fireEvent.click(screen.getAllByRole("button", { name: "runner" })[0]!);
      await waitFor(() =>
        expect(screen.getByTestId("location")).toHaveTextContent(
          "/service-story/runner?service_id=workload%3Arepository%3Ar_1%3Arunner",
        ),
      );
      await waitFor(() =>
        expect(paths).toContain(
          "/api/v0/services/runner/story?service_id=workload%3Arepository%3Ar_1%3Arunner",
        ),
      );
      first.unmount();

      paths.length = 0;
      renderDup("/service-story/runner?service_id=workload%3Arepository%3Ar_9%3Aother");
      await waitFor(() => expect(paths).toContain("/api/v0/services/runner/story"));
      expect(paths.some((p) => p.includes("r_9"))).toBe(false);

      // Duplicate-name services appear as distinct combobox options; selecting one pins its ID,
      // while submitting the ambiguous bare name omits service_id.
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
        expect(screen.getByTestId("location")).toHaveTextContent(
          "/service-story/runner?service_id=workload%3Arepository%3Ar_2%3Arunner",
        ),
      );
    });
  });
});
