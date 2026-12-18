import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { EshuApiClient } from "../../api/client";
import { demoImagesResponse } from "../../api/demoImagesFixtures";
import { inspectionRequest } from "../../test/inspectionRequest";
import { ImagesPage } from "../ImagesPage";

function createWiredClient(options?: { failSecondTagHistoryPageOnce?: boolean }): {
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
        options?.failSecondTagHistoryPageOnce &&
        !failedOnce &&
        url.pathname === "/api/v0/images/tag-history" &&
        url.searchParams.has("cursor")
      ) {
        failedOnce = true;
        return Response.json(
          { error: "Service Unavailable", detail: "tag history graph read saturated" },
          { status: 503 },
        );
      }
      const res = demoImagesResponse(url.pathname, url.searchParams);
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
          basis: url.pathname.startsWith("/api/v0/images")
            ? "authoritative_graph"
            : "semantic_facts",
          capability: res.capability,
          freshness: { state: "fresh" },
          level: "exact",
          profile: "production",
        },
      });
    },
  });
  return { client, urls };
}

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="images-location">{location.pathname + location.search}</output>;
}

describe("ImagesPage workbench flows", () => {
  it("inspects OCI row, pivots to Tag History with cursor retry recovery, then pivots to Reducer Identities", async () => {
    const { client } = createWiredClient({ failSecondTagHistoryPageOnce: true });
    render(
      <MemoryRouter initialEntries={["/images?limit=1"]}>
        <Routes>
          <Route
            element={
              <>
                <ImagesPage client={client} sourceLabel="demo" />
                <LocationProbe />
              </>
            }
            path="/images"
          />
        </Routes>
      </MemoryRouter>,
    );

    const row = (await screen.findByText("sample/checkout-service")).closest("tr")!;
    fireEvent.click(within(row).getByRole("button", { name: "Inspect" }));

    const invInspector = await screen.findByTestId("images-inventory-inspector");
    expect(
      within(invInspector).getByText("oci-registry://ghcr.io/sample/checkout-service"),
    ).toBeInTheDocument();

    // Pivot to Tag History
    fireEvent.click(within(invInspector).getByRole("button", { name: "View tag history" }));
    expect(
      await screen.findByRole("tab", { name: "Tag History", selected: true }),
    ).toBeInTheDocument();
    expect(await screen.findByText("2026-01-10T09:00:00Z")).toBeInTheDocument();

    // Cursor Next -> 503 -> single Retry page -> mutated observation -> Previous recovery
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/tag history graph read saturated/)).toBeInTheDocument();
    const retryButtons = screen.getAllByRole("button", { name: "Retry page" });
    expect(retryButtons).toHaveLength(1);
    fireEvent.click(retryButtons[0]!);

    expect(await screen.findByText("2026-01-14T16:30:00Z")).toBeInTheDocument();
    expect(screen.getByText("mutated")).toBeInTheDocument();

    // Pivot from resolved digest to Reducer Identities
    fireEvent.click(screen.getByRole("button", { name: "View identities" }));
    expect(
      await screen.findByRole("tab", { name: "Reducer Identities", selected: true }),
    ).toBeInTheDocument();
    const idRow = (await screen.findByText("ghcr.io/sample/checkout-service:1.4.2")).closest("tr")!;
    fireEvent.click(within(idRow).getByRole("button", { name: "Inspect" }));

    const idInspector = await screen.findByTestId("images-identity-inspector");
    expect(within(idInspector).getByText("imgid:001")).toBeInTheDocument();
    expect(within(idInspector).getByText(/oci_config_source_label/)).toBeInTheDocument();
    // Verifies leading "service:" prefix from reducer entity_keys is stripped for /service-report/:name
    expect(within(idInspector).getByRole("link", { name: "checkout-service" })).toHaveAttribute(
      "href",
      "/service-report/checkout-service",
    );

    // Filter change clears the open identity inspector cleanly
    fireEvent.change(screen.getByLabelText("Identity digest"), { target: { value: "" } });
    fireEvent.change(screen.getByLabelText("Identity outcome"), {
      target: { value: "tag_resolved" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await waitFor(() =>
      expect(screen.queryByTestId("images-identity-inspector")).not.toBeInTheDocument(),
    );

    // Re-open inspector on tag_resolved row and pivot back to OCI Inventory
    const ledgerRow = (
      await screen.findByText("registry.example.test/platform/ledger-service:latest")
    ).closest("tr")!;
    fireEvent.click(within(ledgerRow).getByRole("button", { name: "Inspect" }));
    const ledgerInspector = await screen.findByTestId("images-identity-inspector");
    fireEvent.click(within(ledgerInspector).getByRole("button", { name: "View in OCI inventory" }));
    expect(
      await screen.findByRole("tab", { name: "OCI Inventory", selected: true }),
    ).toBeInTheDocument();
  });

  it("loads identity aggregates, switches group_by to repository_id, and displays source bridge", async () => {
    const { client } = createWiredClient();
    render(
      <MemoryRouter initialEntries={["/images?tab=identities"]}>
        <Routes>
          <Route
            element={
              <>
                <ImagesPage client={client} sourceLabel="demo" />
                <LocationProbe />
              </>
            }
            path="/images"
          />
        </Routes>
      </MemoryRouter>,
    );

    const tab = await screen.findByTestId("images-identities-tab");
    expect(within(tab).getByText("Total identities")).toBeInTheDocument();
    expect(await within(tab).findByText("3")).toBeInTheDocument();

    // identity_strength buckets stay static (non-clickable) because Go /identities has no strength filter
    fireEvent.change(screen.getByLabelText("Group identities by"), {
      target: { value: "identity_strength" },
    });
    expect(await within(tab).findAllByText("digest pinned")).not.toHaveLength(0);
    expect(within(tab).queryByRole("button", { name: /digest pinned/i })).not.toBeInTheDocument();

    // Switch group_by to repository_id and click a repository bucket
    fireEvent.change(screen.getByLabelText("Group identities by"), {
      target: { value: "repository_id" },
    });
    const repoBtn = await screen.findByRole("button", {
      name: /oci-registry:\/\/ghcr\.io\/sample\/payments-api/i,
    });
    fireEvent.click(repoBtn);
    expect(await screen.findByText("ghcr.io/sample/payments-api:2.1.0")).toBeInTheDocument();

    // Filter by source_repository_id to verify source_bridge card
    fireEvent.change(screen.getByLabelText("Identity OCI repository ID"), {
      target: { value: "" },
    });
    fireEvent.change(screen.getByLabelText("Source repository ID"), {
      target: { value: "repository:checkout-service" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));

    const bridge = await screen.findByTestId("images-source-bridge");
    expect(within(bridge).getByText(/repository:checkout-service/)).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByText("ghcr.io/sample/checkout-service:1.4.2")).toBeInTheDocument(),
    );
  });

  it("renders grant-filtered and continuation-cursor-unavailable notice when Tag History is truncated without next_cursor", async () => {
    const client = new EshuApiClient({
      baseUrl: "http://mock.test",
      fetcher: async (): Promise<Response> =>
        Response.json({
          data: {
            tag_history: [
              {
                tag: "1.4.2",
                resolved_digest: "sha256:0000aaaa1111bbbb2222cccc3333dddd",
                mutated: false,
                first_observed_at: "2026-01-10T09:00:00Z",
                repository_id: "oci-registry://ghcr.io/sample/checkout-service",
                identity_strength: "digest_pinned",
              },
            ],
            count: 1,
            limit: 1,
            truncated: true,
            grant_filtered: true,
            image_ref: "ghcr.io/sample/checkout-service:1.4.2",
            repository_id: "oci-registry://ghcr.io/sample/checkout-service",
            tag: "1.4.2",
          },
          error: null,
          truth: {
            basis: "authoritative_graph",
            capability: "platform_impact.container_image_tag_history",
            freshness: { state: "fresh" },
            level: "exact",
            profile: "production",
            reason: "cursor sealing key is not configured on this deployment",
          },
        }),
    });

    render(
      <MemoryRouter
        initialEntries={[
          "/images?tab=tag-history&repository_id=oci-registry%3A%2F%2Fghcr.io%2Fsample%2Fcheckout-service&tag=1.4.2&limit=1",
        ]}
      >
        <ImagesPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Continuation cursor unavailable")).toBeInTheDocument();
    expect(screen.getByText("grant filtered")).toBeInTheDocument();
    expect(screen.queryByText(/GET \/api\/v0\/images\/tag-history/)).not.toBeInTheDocument();
    expect(screen.getByText(/cannot issue a sealed continuation cursor/i)).toBeInTheDocument();
    expect(screen.getByText(/cursor sealing key is not configured/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();
  });
});
