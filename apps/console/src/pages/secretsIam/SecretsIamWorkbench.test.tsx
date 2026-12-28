import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { EshuApiClient } from "../../api/client";
import { demoSecretsIamResponse } from "../../api/demoSecretsIamFixtures";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import { inspectionRequest } from "../../test/inspectionRequest";
import { SecretsIamPage } from "../SecretsIamPage";

function createWiredClient(options?: { failSecondChainPageOnce?: boolean }): {
  readonly client: EshuApiClient;
  readonly urls: string[];
} {
  const urls: string[] = [];
  let failedOnce = false;
  const client = new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = inspectionRequest(input, init);
      const url = new URL(req.url);
      urls.push(`${url.pathname}${url.search}`);
      if (
        options?.failSecondChainPageOnce &&
        !failedOnce &&
        url.pathname === "/api/v0/secrets-iam/identity-trust-chains" &&
        url.searchParams.has("after_chain_id")
      ) {
        failedOnce = true;
        return Response.json(
          { error: "Service Unavailable", detail: "temporary read-model saturation" },
          { status: 503 },
        );
      }
      const res = demoSecretsIamResponse(url.pathname, url.searchParams);
      if (res === null) {
        return Response.json({ error: "Not Found", detail: "not found" }, { status: 404 });
      }
      if (!res.ok) {
        return Response.json({ error: "Bad Request", detail: res.detail }, { status: 400 });
      }
      return Response.json({
        data: res.data,
        error: null,
        truth: {
          basis: "semantic_facts",
          capability: res.capability,
          freshness: { state: "fresh" },
          level: "exact",
          profile: "local_authoritative",
        },
      });
    },
  });
  return { client, urls };
}

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="secrets-iam-location">{location.pathname + location.search}</output>;
}

describe("SecretsIamPage workbench flows", () => {
  it("pivots from Overview summary bucket into pre-filtered Trust chains tab", async () => {
    const { client, urls } = createWiredClient();
    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod"]}>
        <Routes>
          <Route
            element={
              <>
                <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
                <LocationProbe />
              </>
            }
            path="/secrets-iam"
          />
        </Routes>
      </MemoryRouter>,
    );

    const overview = await screen.findByTestId("secrets-iam-overview-tab");
    expect(
      within(overview).getByText(
        "Materialized (:CloudResource)-[:GRANTS_ACCESS_TO]->(:ExternalPrincipal) counts",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/#5643/)).not.toBeInTheDocument();
    const trustChainsCard = within(overview).getByText("Trust chains by state").closest("div")!;
    fireEvent.click(within(trustChainsCard).getByRole("button", { name: /partial/i }));

    expect(
      await screen.findByRole("tab", { name: "Trust chains", selected: true }),
    ).toBeInTheDocument();
    expect(await screen.findByText("chain:002")).toBeInTheDocument();
    expect(screen.queryByText("chain:001")).not.toBeInTheDocument();
    expect(screen.getByTestId("secrets-iam-location").textContent).toContain("tab=chains");
    expect(screen.getByTestId("secrets-iam-location").textContent).toContain("state=partial");
    expect(
      urls.some((u) => u.includes("/identity-trust-chains") && u.includes("state=partial")),
    ).toBe(true);
  });

  it("supports keyset Next, single Retry page on 503 failure, and Previous recovery", async () => {
    const { client } = createWiredClient({ failSecondChainPageOnce: true });
    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod&tab=chains&limit=2"]}>
        <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("chain:001")).toBeInTheDocument();
    expect(screen.getByText("chain:002")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/temporary read-model saturation/)).toBeInTheDocument();

    const retryButtons = screen.getAllByRole("button", { name: "Retry page" });
    expect(retryButtons).toHaveLength(1);
    fireEvent.click(retryButtons[0]!);

    expect(await screen.findByText("chain:003")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("chain:001")).toBeInTheDocument();
  });

  it("inspects Trust chain details, pivots to Access paths and Posture gaps, and closes inspector on filter change", async () => {
    const { client } = createWiredClient();
    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod&tab=chains"]}>
        <Routes>
          <Route
            element={
              <>
                <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
                <LocationProbe />
              </>
            }
            path="/secrets-iam"
          />
        </Routes>
      </MemoryRouter>,
    );

    const row = (await screen.findByText("chain:002")).closest("tr")!;
    fireEvent.click(within(row).getByRole("button", { name: "Inspect" }));

    const inspector = await screen.findByTestId("secrets-iam-chain-inspector");
    expect(within(inspector).getByText(/vault:role\/payments-prod/)).toBeInTheDocument();
    expect(within(inspector).getByText(/fact:k8s:sa:payments/)).toBeInTheDocument();

    // Filter change clears the open inspector cleanly
    fireEvent.change(screen.getByLabelText("Chain ID"), { target: { value: "chain:001" } });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await waitFor(() =>
      expect(screen.queryByTestId("secrets-iam-chain-inspector")).not.toBeInTheDocument(),
    );

    // Inspect chain:001 and pivot to Access paths
    const row1 = (await screen.findByText("chain:001")).closest("tr")!;
    fireEvent.click(within(row1).getByRole("button", { name: "Inspect" }));
    const inspector1 = await screen.findByTestId("secrets-iam-chain-inspector");
    fireEvent.click(within(inspector1).getByRole("button", { name: "View access paths" }));

    expect(
      await screen.findByRole("tab", { name: "Secret access paths", selected: true }),
    ).toBeInTheDocument();
    expect(await screen.findByText("path:001")).toBeInTheDocument();
    expect(screen.queryByText("path:003")).not.toBeInTheDocument();

    // Inspect path:001 and pivot back to Trust chains
    const pathRow = screen.getByText("path:001").closest("tr")!;
    fireEvent.click(within(pathRow).getByRole("button", { name: "Inspect" }));
    const pathInspector = await screen.findByTestId("secrets-iam-path-inspector");
    fireEvent.click(within(pathInspector).getByRole("button", { name: "View trust chain" }));
    expect(
      await screen.findByRole("tab", { name: "Trust chains", selected: true }),
    ).toBeInTheDocument();
    expect(await screen.findByText("chain:001")).toBeInTheDocument();

    // Clear filter, inspect chain:002, and pivot to Posture gaps (clears state filter)
    fireEvent.click(screen.getByRole("button", { name: "Clear" }));
    const row2 = (await screen.findByText("chain:002")).closest("tr")!;
    fireEvent.click(within(row2).getByRole("button", { name: "Inspect" }));
    fireEvent.click(
      within(await screen.findByTestId("secrets-iam-chain-inspector")).getByRole("button", {
        name: "View posture gaps",
      }),
    );

    expect(
      await screen.findByRole("tab", { name: "Posture gaps", selected: true }),
    ).toBeInTheDocument();
    const gapRow = (await screen.findByText("missing evidence")).closest("tr")!;
    expect(within(gapRow).getByText("k8s:prod/payments:payments-sa")).toBeInTheDocument();
    expect(screen.queryByText("k8s:prod/ledger:ledger-sa")).not.toBeInTheDocument();

    // Inspect gap:001 and pivot back to Trust chains
    fireEvent.click(within(gapRow).getByRole("button", { name: "Inspect" }));
    const gapInspector = await screen.findByTestId("secrets-iam-gap-inspector");
    expect(within(gapInspector).getByText("gap:001")).toBeInTheDocument();
    fireEvent.click(within(gapInspector).getByRole("button", { name: "View trust chains" }));
    expect(
      await screen.findByRole("tab", { name: "Trust chains", selected: true }),
    ).toBeInTheDocument();
    expect(await screen.findByText("chain:002")).toBeInTheDocument();
  });

  it("loads Privilege posture tab and opens observation inspector", async () => {
    const { client } = createWiredClient();
    const spy = vi.spyOn(client, "get");
    render(
      <MemoryRouter initialEntries={["/secrets-iam?scope_id=scope-prod&tab=privileges"]}>
        <SecretsIamPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    const obsRow = (await screen.findByText("wildcard action")).closest("tr")!;
    fireEvent.click(within(obsRow).getByRole("button", { name: "Inspect" }));
    const inspector = await screen.findByTestId("secrets-iam-privilege-inspector");
    expect(within(inspector).getByText("obs:001")).toBeInTheDocument();
    expect(within(inspector).getByText(/wildcard kms:Decrypt/i)).toBeInTheDocument();
    expect(spy).toHaveBeenCalled();
  });
});
