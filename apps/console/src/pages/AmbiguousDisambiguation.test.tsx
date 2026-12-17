import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { ExplorerPage } from "./ExplorerPage";
import { ServiceEvidenceGraphPage } from "./ServiceEvidenceGraphPage";
import { EshuApiHttpError, type EshuApiClient } from "../api/client";
import { emptyConsoleModel } from "../console/liveModel";

describe("Service and Explorer 409 ambiguous disambiguation", () => {
  it("disambiguates a 409 service-story error in one click without showing raw service_id instructions", async () => {
    const requestedPaths: string[] = [];
    const client = {
      get: async (path: string) => {
        requestedPaths.push(path);
        if (!path.includes("service_id=")) {
          throw new EshuApiHttpError(409, {
            code: "ambiguous",
            details: {
              candidates: [
                {
                  environment: "prod",
                  kind: "service",
                  repo_id: "repository:r_alpha",
                  repo_name: "orders-alpha",
                  service_id: "workload:repository:r_alpha:orders",
                  service_name: "orders",
                },
                {
                  environment: "staging",
                  kind: "service",
                  repo_id: "repository:r_beta",
                  repo_name: "orders-beta",
                  service_id: "workload:repository:r_beta:orders",
                  service_name: "orders",
                },
              ],
              selector: "orders",
              status: "ambiguous",
              truncated: false,
            },
            message: 'service selector "orders" matched multiple services; pass the service_id',
          });
        }
        return {
          data: { service: { name: "orders" } },
          error: null,
          truth: {
            capability: "platform_impact.context_overview",
            freshness: { state: "fresh" },
            level: "exact",
            profile: "production",
          },
        };
      },
      post: async () => ({
        data: {
          edges: [],
          limits: { max_edges: 120, max_nodes: 60 },
          nodes: [
            {
              category: "service",
              id: "workload:repository:r_beta:orders",
              label: "orders",
              role: "workload",
              type: "service",
            },
          ],
          supported: true,
          title: "orders (orders-beta)",
        },
        error: null,
        truth: {
          capability: "platform_impact.context_overview",
          freshness: { state: "fresh" },
          level: "exact",
          profile: "production",
        },
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/service-story/orders"]}>
        <Routes>
          <Route
            path="/service-story/:serviceName"
            element={<ServiceEvidenceGraphPage client={client} model={emptyConsoleModel()} />}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("studio-ambiguous-picker")).toBeInTheDocument();
    expect(screen.queryByText(/pass the service_id/i)).not.toBeInTheDocument();

    fireEvent.click(screen.getByText("orders-beta"));

    await waitFor(() => {
      expect(
        requestedPaths.some((p) =>
          p.includes("service_id=workload%3Arepository%3Ar_beta%3Aorders"),
        ),
      ).toBe(true);
    });
  });

  it("renders clickable workload candidates in Explorer when deployment trace returns HTTP 409", async () => {
    const traceCalls: string[] = [];
    const client = {
      get: async () => ({
        data: { name: "orders", instances: [] },
        error: null,
        truth: null,
      }),
      post: async (path: string, body: unknown) => {
        if (path.includes("trace-deployment-chain")) {
          const serviceName = (body as { readonly service_name?: string }).service_name ?? "";
          traceCalls.push(serviceName);
          if (serviceName === "orders") {
            throw new EshuApiHttpError(409, {
              code: "http_409",
              message:
                'deployment trace workload selector is ambiguous: "orders" matched at least two workload ids',
            });
          }
          return {
            data: {
              service_name: serviceName,
              instances: [],
            },
            error: null,
            truth: null,
          };
        }
        return { data: { evidence: { relationships: [] } }, error: null, truth: null };
      },
      postJson: async (_path: string, body: unknown) => {
        const limit = (body as { readonly limit?: number }).limit ?? 1;
        if (limit === 1) {
          return {
            entities: [
              {
                id: "workload:orders",
                labels: ["Workload"],
                name: "orders",
                type: "Workload",
              },
            ],
          };
        }
        return {
          entities: [
            {
              id: "workload:repository:r_1:orders",
              labels: ["Workload"],
              name: "orders",
              repo_id: "repository:r_1",
              repo_name: "orders-primary",
              type: "Workload",
            },
            {
              id: "workload:repository:r_2:orders",
              labels: ["Workload"],
              name: "orders",
              repo_id: "repository:r_2",
              repo_name: "orders-legacy",
              type: "Workload",
            },
          ],
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/explorer?q=orders"]}>
        <ExplorerPage client={client} model={emptyConsoleModel()} />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("studio-ambiguous-picker")).toBeInTheDocument();
    expect(screen.getByText("orders-primary")).toBeInTheDocument();
    expect(screen.getByText("orders-legacy")).toBeInTheDocument();

    fireEvent.click(screen.getByText("orders-legacy"));
    await waitFor(() => {
      expect(traceCalls).toContain("workload:repository:r_2:orders");
    });
  });

  it("ignores mismatched ?service_id= URL parameters that do not end with the active service name", async () => {
    const requestedPaths: string[] = [];
    const client = {
      get: async (path: string) => {
        requestedPaths.push(path);
        return {
          data: { service: { name: "bar" } },
          error: null,
          truth: null,
        };
      },
      post: async () => ({
        data: {
          edges: [],
          limits: { max_edges: 120, max_nodes: 60 },
          nodes: [],
          supported: true,
          title: "bar",
        },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/service-story/bar?service_id=workload:repository:r_x:foo"]}>
        <Routes>
          <Route
            path="/service-story/:serviceName"
            element={<ServiceEvidenceGraphPage client={client} model={emptyConsoleModel()} />}
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(requestedPaths).toContain("/api/v0/services/bar/story");
    });
    expect(requestedPaths.some((p) => p.includes("service_id="))).toBe(false);
  });

  it("disambiguates a legacy workload:<name> candidate in Explorer without looping back to 409", async () => {
    const traceCalls: string[] = [];
    const client = {
      get: async () => ({
        data: { name: "orders", instances: [] },
        error: null,
        truth: null,
      }),
      post: async (path: string, body: unknown) => {
        if (path.includes("trace-deployment-chain")) {
          const serviceName = (body as { readonly service_name?: string }).service_name ?? "";
          traceCalls.push(serviceName);
          if (serviceName === "orders") {
            throw new EshuApiHttpError(409, {
              code: "http_409",
              message:
                'deployment trace workload selector is ambiguous: "orders" matched at least two workload ids',
            });
          }
          return {
            data: { service_name: serviceName, instances: [] },
            error: null,
            truth: null,
          };
        }
        return { data: { evidence: { relationships: [] } }, error: null, truth: null };
      },
      postJson: async (_path: string, body: unknown) => {
        const limit = (body as { readonly limit?: number }).limit ?? 1;
        if (limit === 1) {
          return {
            entities: [
              { id: "repository:r_ambig", labels: ["Workload"], name: "orders", type: "Workload" },
            ],
          };
        }
        return {
          entities: [
            {
              id: "workload:orders",
              labels: ["Workload"],
              name: "orders",
              repo_id: "",
              repo_name: "legacy-scope",
              type: "Workload",
            },
            {
              id: "workload:repository:r_2:orders",
              labels: ["Workload"],
              name: "orders",
              repo_id: "repository:r_2",
              repo_name: "orders-scoped",
              type: "Workload",
            },
          ],
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/explorer?q=orders"]}>
        <ExplorerPage client={client} model={emptyConsoleModel()} />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("studio-ambiguous-picker")).toBeInTheDocument();
    fireEvent.click(screen.getByText("legacy-scope"));
    await waitFor(() => {
      expect(traceCalls).toContain("workload:orders");
    });
  });
});
