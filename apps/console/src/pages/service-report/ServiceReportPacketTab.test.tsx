import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { ServiceReportPacketTab } from "./ServiceReportPacketTab";
import { EshuApiHttpError, type EshuApiClient } from "../../api/client";

describe("ServiceReportPacketTab ambiguity disambiguation", () => {
  it("renders clickable service candidates on 409 ambiguous response and invokes onSelectCandidate", async () => {
    const onSelectCandidate = vi.fn();
    const client = {
      get: async () => {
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
                environment: "staging",
                kind: "service",
                legacy_id: false,
                repo_id: "repository:r_2",
                repo_name: "orders-legacy",
                service_id: "workload:repository:r_2:orders",
                service_name: "orders",
              },
            ],
            selector: "orders",
          },
          message: 'ambiguous: service selector "orders" matched multiple services',
        });
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter>
        <ServiceReportPacketTab
          active
          client={client}
          onSelectCandidate={onSelectCandidate}
          serviceName="orders"
        />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("studio-ambiguous-picker")).toBeInTheDocument();
    fireEvent.click(screen.getByText("orders-legacy"));
    expect(onSelectCandidate).toHaveBeenCalledWith(
      expect.objectContaining({ serviceId: "workload:repository:r_2:orders" }),
    );
  });
});
