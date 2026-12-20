import { render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AdminPage } from "./AdminPage";
import { ProfilePage } from "./ProfilePage";
import { WorkspacePage } from "./WorkspacePage";
import type { BrowserSessionAuth, EshuApiClient } from "../api/client";

function makeAuth(overrides: Partial<BrowserSessionAuth> = {}): BrowserSessionAuth {
  return {
    mode: "browser_session",
    all_scopes: false,
    permission_catalog_enforced: true,
    ...overrides,
  };
}

describe("Wave 6 Identity, Governance & Workspace Studios", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("renders AdminPage studio header (h2) and honest capability-aware Bento posture", () => {
    const { rerender } = render(
      <AdminPage client={undefined} auth={makeAuth({ allowed_permission_features: [] })} />,
    );

    expect(screen.getByText("GOVERNANCE · ADMIN")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "Admin" })).toBeInTheDocument();
    let posture = screen.getByRole("region", { name: "Admin governance posture" });
    expect(within(posture).getByText("Authorized sections")).toBeInTheDocument();
    expect(within(posture).getByText("0")).toBeInTheDocument();
    expect(within(posture).getByText("no admin grants")).toBeInTheDocument();
    expect(within(posture).getByText("Disconnected")).toBeInTheDocument();
    expect(within(posture).getByText("Metadata only")).toBeInTheDocument();

    const client = { getJson: vi.fn(async () => ({})) } as unknown as EshuApiClient;

    // Single family covering two panels (identityAccess + invitations) must count 1 family, not 2.
    rerender(
      <AdminPage
        client={client}
        baseUrl="/eshu-api/"
        auth={makeAuth({ allowed_permission_features: ["identity_admin"] })}
      />,
    );
    posture = screen.getByRole("region", { name: "Admin governance posture" });
    expect(within(posture).getByText("1 family")).toBeInTheDocument();
    expect(within(posture).getByText("Connected")).toBeInTheDocument();

    // Demo mode must never claim live RBAC enforcement.
    rerender(
      <AdminPage
        client={client}
        baseUrl="/demo-api/"
        auth={makeAuth({ permission_catalog_enforced: false })}
      />,
    );
    posture = screen.getByRole("region", { name: "Admin governance posture" });
    expect(within(posture).getByText("Visible sections")).toBeInTheDocument();
    expect(within(posture).getByText("Demo fixtures")).toBeInTheDocument();
    expect(within(posture).getByText("local preview data")).toBeInTheDocument();
    expect(posture.querySelectorAll(".studio-bento-dot.tone-neutral")).toHaveLength(4);

    // Full scope live session.
    rerender(
      <AdminPage client={client} baseUrl="/eshu-api/" auth={makeAuth({ all_scopes: true })} />,
    );
    posture = screen.getByRole("region", { name: "Admin governance posture" });
    expect(within(posture).getByText("5")).toBeInTheDocument();
    expect(within(posture).getByText("Full scope")).toBeInTheDocument();
    expect(within(posture).getByText("Connected")).toBeInTheDocument();
  });

  it("renders ProfilePage studio header (h2) and honest disconnected em-dashes without fake zeros", () => {
    render(<ProfilePage />);

    expect(screen.getByText("ACCOUNT · PROFILE")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "Profile" })).toBeInTheDocument();
    expect(screen.getByText("Unavailable")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Profile security posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(posture.querySelectorAll(".studio-bento-dot.tone-neutral")).toHaveLength(4);
  });

  it("renders ProfilePage loaded posture excluding expired/revoked sessions and tokens", async () => {
    const getJson = vi.fn(async (path: string) => {
      if (path.includes("/profile")) {
        return {
          external_provider_config_id: "",
          mfa: { has_active_mfa: true, factor_kind: "totp" },
          active_tenant_id: "tenant_a",
          active_workspace_id: "workspace_a",
          role_ids: ["owner", "admin"],
          memberships: [{ tenant_id: "tenant_a", workspace_id: "workspace_a" }],
          permission_catalog_enforced: true,
        };
      }
      if (path.includes("/sessions")) {
        return {
          sessions: [
            {
              issued_at: "2026-12-19T10:00:00Z",
              last_seen_at: "2026-12-19T11:00:00Z",
              idle_expires_at: "2099-01-01T00:00:00Z",
              absolute_expires_at: "2099-01-02T00:00:00Z",
              current: true,
            },
            {
              issued_at: "2026-12-18T10:00:00Z",
              last_seen_at: "2026-12-18T11:00:00Z",
              idle_expires_at: "2099-01-01T00:00:00Z",
              absolute_expires_at: "2099-01-02T00:00:00Z",
              revoked_at: "2026-12-18T12:00:00Z",
            },
            {
              issued_at: "2020-01-01T00:00:00Z",
              last_seen_at: "2020-01-01T01:00:00Z",
              idle_expires_at: "2020-01-02T00:00:00Z",
              absolute_expires_at: "2099-01-03T00:00:00Z",
              current: false,
            },
            {
              issued_at: "2020-02-01T00:00:00Z",
              last_seen_at: "2020-02-01T01:00:00Z",
              idle_expires_at: "2099-02-02T00:00:00Z",
              absolute_expires_at: "2020-02-03T00:00:00Z",
              current: false,
            },
          ],
        };
      }
      if (path.includes("/api-tokens")) {
        return {
          tokens: [
            {
              token_id: "tok_1",
              display_label: "active-cli",
              issued_at: "2026-12-19T00:00:00Z",
              expires_at: "2099-01-01T00:00:00Z",
            },
            {
              token_id: "tok_2",
              display_label: "expired-cli",
              issued_at: "2019-01-01T00:00:00Z",
              expires_at: "2020-01-01T00:00:00Z",
            },
            {
              token_id: "tok_3",
              display_label: "revoked-cli",
              issued_at: "2026-12-18T00:00:00Z",
              revoked_at: "2026-12-18T00:00:00Z",
            },
          ],
        };
      }
      return {};
    });
    const client = { getJson } as unknown as EshuApiClient;

    render(<ProfilePage client={client} />);

    expect(await screen.findByText("MFA on")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Profile security posture" });
    expect(within(posture).getByText("Local account")).toBeInTheDocument();
    expect(within(posture).getByText("MFA enrolled")).toBeInTheDocument();
    expect(within(posture).getByText("1 membership")).toBeInTheDocument();
    expect(within(posture).getByText("1 live")).toBeInTheDocument();
    expect(within(posture).getByText("1 usable")).toBeInTheDocument();
    const sessionsTable = screen.getByRole("table", { name: "Browser sessions" });
    expect(within(sessionsTable).getAllByText("expired")).toHaveLength(2);
    expect(within(sessionsTable).queryByText("active")).not.toBeInTheDocument();
  });

  it("renders WorkspacePage studio header (h1), truth badges, and Bento posture for repositories", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        Response.json({
          deployment_overview: { delivery_paths: [], direct_story: [] },
          limitations: [],
          story: "Repository edge-gateway contains indexed files.",
          story_sections: [{ summary: "12 indexed files", title: "codebase" }],
          subject: { id: "repository:r_9", name: "edge-gateway", type: "repository" },
        }),
      ),
    );

    render(
      <MemoryRouter initialEntries={["/workspace/repositories/repository:r_9"]}>
        <Routes>
          <Route element={<WorkspacePage />} path="/workspace/:entityKind/:entityId" />
        </Routes>
      </MemoryRouter>,
    );

    expect(
      await screen.findByRole("heading", { level: 1, name: "edge-gateway" }),
    ).toBeInTheDocument();
    const truthBadges = screen.getByRole("group", { name: "Truth and freshness" });
    expect(within(truthBadges).getByText("exact")).toBeInTheDocument();
    expect(within(truthBadges).getByText("fresh")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Workspace posture" });
    expect(within(posture).getByText("Files")).toBeInTheDocument();
    expect(within(posture).getByText("12")).toBeInTheDocument();
    expect(posture.querySelectorAll(".studio-bento-dot.tone-neutral")).toHaveLength(4);
  });

  it("renders Service Atlas h1 before h2 so workspace heading order stays valid", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const path = new URL(new Request(input).url).pathname;
        if (path.endsWith("/api/v0/services/checkout-api/story")) {
          return Response.json({
            service_identity: { repo_name: "checkout-api", service_name: "checkout-api" },
            api_surface: { endpoint_count: 4, endpoints: [], method_count: 5, source_paths: [] },
            deployment_lanes: [],
            downstream_consumers: { content_consumers: [] },
            upstream_dependencies: [],
          });
        }
        return Response.json({
          deployment_overview: {
            delivery_paths: [],
            direct_story: [],
            workload_count: 1,
            workloads: ["checkout-api"],
          },
          limitations: [],
          story: "Service checkout-api.",
          story_sections: [],
          subject: { id: "service:checkout-api", name: "checkout-api", type: "service" },
        });
      }),
    );

    render(
      <MemoryRouter initialEntries={["/workspace/services/checkout-api"]}>
        <Routes>
          <Route element={<WorkspacePage />} path="/workspace/:entityKind/:entityId" />
        </Routes>
      </MemoryRouter>,
    );

    const h1 = await screen.findByRole("heading", { level: 1, name: "checkout-api" });
    const h2 = screen.getByRole("heading", { level: 2, name: "Service Atlas" });
    expect(Boolean(h1.compareDocumentPosition(h2) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true);
  });
});
