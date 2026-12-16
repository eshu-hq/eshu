// pages/cicd/CicdCorrelationsPanel.test.tsx
import { render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { countPayload, inventoryPayload, truthEnvelope } from "./cicdTestSupport";
import type { EshuApiClient } from "../../api/client";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import { CICDRunCorrelationsPage } from "../CICDRunCorrelationsPage";

function statTileValue(label: string): string | null {
  for (const tile of document.querySelectorAll(".stat-tile")) {
    if (tile.querySelector(".stat-tile-head")?.textContent?.trim() === label) {
      return tile.querySelector(".stat-tile-body strong")?.textContent ?? null;
    }
  }
  return null;
}

describe("CicdCorrelationsPanel KPI tiles", () => {
  it("uses em-dash placeholders when count or list stats are absent and formats >=1000 KPI totals with fmt()", async () => {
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

    await waitFor(() => {
      expect(statTileValue("Correlations")).toBe("12.5k");
    });
    expect(statTileValue("Rows")).toBe("—");
    expect(statTileValue("Exact")).toBe("—");
    unmount();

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
