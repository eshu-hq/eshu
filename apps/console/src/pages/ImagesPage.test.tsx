import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import { ImagesPage } from "./ImagesPage";
import type { EshuApiClient } from "../api/client";

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="images-location">{location.pathname + location.search}</output>;
}

describe("ImagesPage", () => {
  it("shows the loading state until the first page resolves", () => {
    const client = { get: () => new Promise(() => {}) } as unknown as EshuApiClient;
    render(
      <MemoryRouter initialEntries={["/images"]}>
        <ImagesPage client={client} />
      </MemoryRouter>,
    );
    expect(screen.getByText("Loading container images…")).toBeInTheDocument();
  });

  it("renders image rows without a deploying-workloads column and exposes 3 workbench tabs", async () => {
    const client = {
      get: async () => ({
        data: {
          images: [
            {
              id: "oci-image://reg/team/api@sha256:aaa",
              digest: "sha256:aaadeadbeef0123456789",
              repository_id: "oci-registry://reg/team/api",
              registry: "reg",
              repository: "team/api",
              name: "api",
              tag: "1.2.3",
              media_type: "application/vnd.oci.image.manifest.v1+json",
              size_bytes: 28475610,
              source_system: "oci_registry",
            },
          ],
          count: 1,
          limit: 50,
          offset: 0,
          truncated: false,
        },
        error: null,
        truth: {
          profile: "production",
          level: "exact",
          basis: "authoritative_graph",
          capability: "platform_impact.container_image_list",
          freshness: { state: "fresh" },
        },
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/images"]}>
        <ImagesPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Images loaded")).toBeInTheDocument();
    expect(screen.getByText("Tagged")).toBeInTheDocument();
    expect(await screen.findByText("team/api")).toBeInTheDocument();
    expect(screen.getByText("1.2.3")).toBeInTheDocument();
    expect(screen.getByText("28.48 MB")).toBeInTheDocument();
    expect(screen.getAllByRole("tab")).toHaveLength(3);
    // No fabricated deployment surface on the OCI inventory tab.
    expect(screen.queryByText(/deploying workloads/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/workloads/i)).not.toBeInTheDocument();
  });

  it("renders an explicit unavailable state with Retry when the endpoint fails", async () => {
    let calls = 0;
    const client = {
      get: async () => {
        calls += 1;
        if (calls === 1) throw new Error("HTTP 503");
        return {
          data: { images: [], count: 0, limit: 50, offset: 0, truncated: false },
          error: null,
          truth: null,
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/images"]}>
        <ImagesPage client={client} />
      </MemoryRouter>,
    );
    await waitFor(() =>
      expect(screen.getByText(/Container image inventory unavailable/)).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No container images from this source.")).toBeInTheDocument();
  });

  it("submits server filters into URL state and supports roving keyboard tab navigation", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/identities/count")) {
          return {
            data: { total_identities: 0, by_outcome: {}, by_identity_strength: {}, scope: {} },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/identities/inventory")) {
          return {
            data: {
              buckets: [],
              count: 0,
              limit: 12,
              offset: 0,
              group_by: "outcome",
              truncated: false,
              next_offset: null,
              scope: {},
            },
            error: null,
            truth: null,
          };
        }
        return {
          data: { images: [], count: 0, limit: 50, offset: 0, truncated: false },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/images"]}>
        <Routes>
          <Route
            element={
              <>
                <ImagesPage client={client} />
                <LocationProbe />
              </>
            }
            path="/images"
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("No container images from this source.")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Image tag"), { target: { value: "1.4.2" } });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    expect(await screen.findByTestId("images-location")).toHaveTextContent(
      /^\/images\?tag=1\.4\.2$/,
    );

    const invTab = screen.getByRole("tab", { name: "OCI Inventory", selected: true });
    fireEvent.keyDown(invTab, { key: "ArrowRight" });
    const idTab = await screen.findByRole("tab", { name: "Reducer Identities", selected: true });
    fireEvent.keyDown(idTab, { key: "End" });
    const histTab = await screen.findByRole("tab", { name: "Tag History", selected: true });
    fireEvent.keyDown(histTab, { key: "Home" });
    expect(
      await screen.findByRole("tab", { name: "OCI Inventory", selected: true }),
    ).toBeInTheDocument();
  });

  it("renders Studio header, Bento posture strip, accessible table region, and searchable OCI repository picker", async () => {
    const client = {
      get: async () => ({
        data: {
          images: [
            {
              id: "oci-image://ghcr.io/acme/orders@sha256:111",
              digest: "sha256:111deadbeef0123456789",
              repository_id: "oci-registry://ghcr.io/acme/orders",
              registry: "ghcr.io",
              repository: "acme/orders",
              name: "orders",
              tag: "2.0.0",
              media_type: "application/vnd.oci.image.manifest.v1+json",
              size_bytes: 1024000,
              source_system: "oci_registry",
            },
          ],
          count: 1,
          limit: 50,
          offset: 0,
          truncated: false,
        },
        error: null,
        truth: null,
      }),
    } as unknown as EshuApiClient;

    const { container } = render(
      <MemoryRouter initialEntries={["/images"]}>
        <Routes>
          <Route
            element={
              <>
                <ImagesPage client={client} />
                <LocationProbe />
              </>
            }
            path="/images"
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("Supply Chain · Container Images")).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Container image inventory posture" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Container images table" })).toHaveAttribute(
      "tabindex",
      "0",
    );
    expect(container.textContent).not.toContain("GET /api/v0/images");

    const repoInput = screen.getByRole("combobox", { name: "OCI repository ID" });
    fireEvent.focus(repoInput);
    fireEvent.mouseDown(await screen.findByRole("option", { name: /acme\/orders/i }));
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));

    expect(await screen.findByTestId("images-location")).toHaveTextContent(
      /repository_id=oci-registry%3A%2F%2Fghcr\.io%2Facme%2Forders/,
    );
  });
});
