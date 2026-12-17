import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { ExplorerGraphTab } from "./ExplorerGraphTab";
import { EshuApiHttpError, type EshuApiClient } from "../../api/client";
import { emptyConsoleModel } from "../../console/liveModel";

describe("ExplorerGraphTab ambiguity disambiguation", () => {
  it("renders clickable candidates on 409 ambiguous trace and disambiguates when selected", async () => {
    const traceCalls: string[] = [];
    const onSearch = vi.fn();
    const client = {
      get: async () => ({
        data: { instances: [], name: "orders" },
        error: null,
        truth: null,
      }),
      post: async (path: string, body: unknown) => {
        if (path.includes("trace-deployment-chain")) {
          const serviceName = (body as { readonly service_name?: string }).service_name ?? "";
          traceCalls.push(serviceName);
          if (serviceName === "orders") {
            throw new EshuApiHttpError(409, {
              code: "ambiguous",
              details: {
                candidates: [
                  {
                    environment: "prod",
                    kind: "service",
                    legacy_id: false,
                    repo_id: "repository:r_1",
                    repo_name: "orders-primary",
                    service_id: "workload:repository:r_1:orders",
                    service_name: "orders",
                  },
                  {
                    environment: "legacy",
                    kind: "workload",
                    legacy_id: true,
                    repo_id: "",
                    repo_name: "",
                    service_id: "workload:orders",
                    service_name: "orders",
                  },
                ],
                selector: "orders",
              },
              message: 'ambiguous: service selector "orders" matched multiple services',
            });
          }
          return {
            data: { deployment_facts: [], service_name: serviceName, subject: { name: "orders" } },
            error: null,
            truth: null,
          };
        }
        return { data: {}, error: null, truth: null };
      },
      postJson: async () => ({
        entities: [
          { id: "workload:orders", labels: ["Workload"], name: "orders", type: "Workload" },
        ],
      }),
    } as unknown as EshuApiClient;

    function Harness(): React.JSX.Element {
      const [seed, setSeed] = useState("orders");
      return (
        <ExplorerGraphTab
          client={client}
          layout="layered"
          live
          model={emptyConsoleModel()}
          onSearch={(next) => {
            onSearch(next);
            setSeed(next);
          }}
          seed={seed}
        />
      );
    }

    render(
      <MemoryRouter>
        <Harness />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("studio-ambiguous-picker")).toBeInTheDocument();
    fireEvent.click(screen.getByText("workload:orders"));

    await waitFor(() => {
      expect(traceCalls).toContain("workload:orders");
    });
    expect(onSearch).toHaveBeenCalledWith("workload:orders");
  });
});
