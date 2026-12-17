import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { ServiceStoryGraphTab } from "./ServiceStoryGraphTab";
import { ServiceStoryLanesTab } from "./ServiceStoryLanesTab";
import { EshuApiHttpError, type EshuApiClient } from "../../api/client";

function ambiguousStoryClient(): EshuApiClient {
  return {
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
}

describe("ServiceStory tabs ambiguity disambiguation", () => {
  it("renders clickable candidates in ServiceStoryGraphTab on 409 ambiguous response", async () => {
    const onSelectCandidate = vi.fn();
    render(
      <MemoryRouter>
        <ServiceStoryGraphTab
          client={ambiguousStoryClient()}
          onRetry={vi.fn()}
          onSelectCandidate={onSelectCandidate}
          reloadNonce={0}
          serviceName="orders"
        />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("studio-ambiguous-picker")).toBeInTheDocument();
    fireEvent.click(screen.getByText("orders-primary"));
    expect(onSelectCandidate).toHaveBeenCalledWith(
      expect.objectContaining({ serviceId: "workload:repository:r_1:orders" }),
    );
  });

  it("renders clickable candidates in ServiceStoryLanesTab on 409 ambiguous response", async () => {
    const onSelectCandidate = vi.fn();
    render(
      <MemoryRouter>
        <ServiceStoryLanesTab
          client={ambiguousStoryClient()}
          onRetry={vi.fn()}
          onSelectCandidate={onSelectCandidate}
          reloadNonce={0}
          searchParams={new URLSearchParams()}
          serviceName="orders"
          setSearchParams={vi.fn()}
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
