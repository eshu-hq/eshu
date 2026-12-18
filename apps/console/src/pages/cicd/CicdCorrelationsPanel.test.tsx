// pages/cicd/CicdCorrelationsPanel.test.tsx
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { countPayload, inventoryPayload, truthEnvelope } from "./cicdTestSupport";
import type { EshuApiClient } from "../../api/client";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import { CICDRunCorrelationsPage } from "../CICDRunCorrelationsPage";

function statTileValue(label: string): string | null {
  for (const tile of document.querySelectorAll(".studio-bento-tile")) {
    if (tile.querySelector(".studio-bento-kicker")?.textContent?.trim() === label) {
      return tile.querySelector(".studio-bento-value")?.textContent ?? null;
    }
  }
  return null;
}

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <span data-testid="cicd-location">{location.pathname + location.search}</span>;
}

function BackButton(): React.JSX.Element {
  const navigate = useNavigate();
  return (
    <button onClick={() => void navigate(-1)} type="button">
      Browser back
    </button>
  );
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

  it("resolves human repository picker selections, preserves raw IDs, and discards stale query on back navigation", async () => {
    const requestedPaths: string[] = [];
    const get = vi.fn(async (path: string) => {
      requestedPaths.push(path);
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
    });
    const client = { get } as unknown as EshuApiClient;

    const { unmount } = render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations"]}>
        <CICDRunCorrelationsPage
          client={client}
          model={modelFromSnapshot(emptySnapshot("live"))}
          repositories={[
            {
              groupKey: "core",
              groupKind: "service",
              groupReason: "fixture",
              groupSource: "repo_slug_namespace",
              groupTruth: "derived",
              id: "repository:r_pay",
              isDependency: false,
              name: "payments-api",
              remoteUrl: "",
              repoSlug: "acme/payments-api",
            },
          ]}
        />
        <LocationProbe />
      </MemoryRouter>,
    );

    expect(screen.getByText("Delivery · CI/CD Correlations")).toBeInTheDocument();
    const repoPicker = await screen.findByRole("combobox", { name: "Repository id" });
    fireEvent.focus(repoPicker);
    fireEvent.mouseDown(await screen.findByRole("option", { name: /payments-api/i }));
    fireEvent.click(screen.getByRole("button", { name: "Review runs" }));

    await waitFor(() =>
      expect(screen.getByTestId("cicd-location")).toHaveTextContent(
        "repository_id=repository%3Ar_pay",
      ),
    );
    expect(requestedPaths.some((p) => p.includes("repository_id=repository%3Ar_pay"))).toBe(true);
    unmount();

    // Verify browser back navigation discards uncommitted picker text and keeps synced URL repo.
    const navPaths: string[] = [];
    const navClient = {
      get: vi.fn(async (path: string) => {
        navPaths.push(path);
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
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter
        initialEntries={[
          "/ci-cd/run-correlations?repository_id=repository%3Ar_prev",
          "/ci-cd/run-correlations?repository_id=repository%3Ar_curr",
        ]}
        initialIndex={1}
      >
        <CICDRunCorrelationsPage
          client={navClient}
          model={modelFromSnapshot(emptySnapshot("live"))}
        />
        <LocationProbe />
        <BackButton />
      </MemoryRouter>,
    );

    const navPicker = await screen.findByRole("combobox", { name: "Repository id" });
    fireEvent.focus(navPicker);
    fireEvent.change(navPicker, { target: { value: "stale-uncommitted-repo" } });
    fireEvent.click(screen.getByRole("button", { name: "Browser back" }));

    await waitFor(() =>
      expect(screen.getByTestId("cicd-location")).toHaveTextContent(
        "repository_id=repository%3Ar_prev",
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "Review runs" }));
    await waitFor(() =>
      expect(navPaths.some((p) => p.includes("repository_id=repository%3Ar_prev"))).toBe(true),
    );
    expect(screen.getByTestId("cicd-location").textContent).not.toContain("stale-uncommitted-repo");
    expect(navPaths.some((p) => p.includes("stale-uncommitted-repo"))).toBe(false);
  });
});
