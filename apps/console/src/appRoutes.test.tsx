// appRoutes.test.tsx
// Regression coverage for the /admin route wiring (#4967 review follow-up):
// AdminPage needs baseUrl to render the read-only OIDC redirect URI / SAML
// SP entity id + ACS URL an operator copies into their IdP. Proves the value
// actually reaches ProviderConfigDrawer through AppRoutes -> AdminPage ->
// AdminIdentityAccessPanel -> AdminProvidersPanel, not just that the prop
// exists on AdminPage's signature.
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, it, expect, vi } from "vitest";

import type { BrowserSessionAuth, EshuApiClient } from "./api/client";
import { AppRoutes } from "./appRoutes";
import { demoModel } from "./console/demoModel";
import { readyRepositoryCatalog } from "./repositoryCatalogLifecycle";

function makeClient(): EshuApiClient {
  return {
    getJson: vi.fn(async (path: string) => {
      if (path.includes("provider-configs")) return { provider_configs: [], truncated: false };
      if (path.includes("idp-group-mappings")) return { group_mappings: [] };
      return {};
    }),
  } as unknown as EshuApiClient;
}

describe("AppRoutes /admin baseUrl wiring", () => {
  it("threads source.base into AdminPage so the Add-provider drawer renders the real redirect URI", async () => {
    const client = makeClient();
    render(
      <MemoryRouter initialEntries={["/admin"]}>
        <AppRoutes
          model={demoModel}
          client={client}
          source={{
            base: "https://custom-eshu.example.test",
            key: "",
            mode: "private",
            status: "connected",
            msg: "",
          }}
          repositories={[]}
          onOpenService={vi.fn()}
        />
      </MemoryRouter>,
    );

    // AdminIdentityAccessPanel is lazy-loaded, so wait for it to resolve.
    await waitFor(() => expect(screen.getByText("Identity & Access")).toBeInTheDocument());
    fireEvent.click(await screen.findByRole("button", { name: "Add provider" }));

    // ProviderConfigDrawer is itself lazy-loaded; wait for the redirect URI
    // field to render with the base URL AppRoutes was given, not a stale or
    // empty default.
    const redirectInput = (await screen.findByLabelText("OIDC redirect URI")) as HTMLInputElement;
    expect(redirectInput.value).toBe("https://custom-eshu.example.test/api/v0/auth/oidc/callback");
  });
});

describe("AppRoutes /admin capability gating (#4969)", () => {
  function makeAuth(overrides: Partial<BrowserSessionAuth> = {}): BrowserSessionAuth {
    return {
      mode: "browser_session",
      all_scopes: false,
      permission_catalog_enforced: true,
      ...overrides,
    };
  }

  function renderAdmin(auth: BrowserSessionAuth | null | undefined): void {
    const client = {
      getJson: vi.fn(async () => ({})),
    } as unknown as EshuApiClient;
    render(
      <MemoryRouter initialEntries={["/admin"]}>
        <AppRoutes
          model={demoModel}
          client={client}
          source={{ base: "", key: "", mode: "private", status: "connected", msg: "" }}
          repositories={[]}
          onOpenService={vi.fn()}
          auth={auth}
        />
      </MemoryRouter>,
    );
  }

  it("shows the 403 access screen for a non-admin session under an enforced catalog", () => {
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});
    renderAdmin(makeAuth({ allowed_permission_features: ["ask_search"] }));
    expect(
      screen.getByRole("heading", { name: "You don't have access to this area" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("heading", { level: 1, name: "Admin" })).not.toBeInTheDocument();
    warnSpy.mockRestore();
  });

  it("renders only the Tokens panel for a partial `tokens`-only grant", async () => {
    renderAdmin(makeAuth({ allowed_permission_features: ["tokens"] }));
    expect(screen.getByRole("heading", { level: 1, name: "Admin" })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("API tokens")).toBeInTheDocument());
    expect(screen.queryByText("Invitations")).not.toBeInTheDocument();
    expect(screen.queryByText("Audit")).not.toBeInTheDocument();
  });

  it("shows the full Admin area unchanged for an all_scopes session", async () => {
    renderAdmin(makeAuth({ all_scopes: true }));
    expect(screen.getByRole("heading", { level: 1, name: "Admin" })).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Users & Roles" })).toBeInTheDocument(),
    );
    expect(screen.getByRole("tab", { name: "API tokens" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Audit" })).toBeInTheDocument();
  });

  it("fails open (renders Admin) when the server does not report catalog enforcement", async () => {
    renderAdmin(makeAuth({ permission_catalog_enforced: false, allowed_permission_features: [] }));
    expect(screen.getByRole("heading", { level: 1, name: "Admin" })).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Users & Roles" })).toBeInTheDocument(),
    );
  });
});

describe("AppRoutes /dead-code performance boundary", () => {
  it("keeps the DeadCodePage workbench behind a route-level lazy loading state", async () => {
    render(
      <MemoryRouter initialEntries={["/dead-code"]}>
        <AppRoutes
          client={undefined}
          model={demoModel}
          source={{ base: "", key: "", mode: "private", status: "connected", msg: "" }}
          repositories={[]}
          onOpenService={vi.fn()}
        />
      </MemoryRouter>,
    );

    expect(
      screen.getByRole("heading", { level: 1, name: "Loading dead-code workbench" }),
    ).toBeInTheDocument();
    expect(await screen.findByRole("heading", { level: 2, name: "Dead code" })).toBeInTheDocument();
  });
});

describe("AppRoutes /impact performance boundary", () => {
  it("keeps the Impact implementation behind a route-level lazy loading state", async () => {
    render(
      <MemoryRouter initialEntries={["/impact"]}>
        <AppRoutes
          client={undefined}
          model={demoModel}
          source={{ base: "", key: "", mode: "private", status: "connected", msg: "" }}
          repositories={[]}
          onOpenService={vi.fn()}
        />
      </MemoryRouter>,
    );

    expect(screen.getByRole("heading", { level: 1, name: "Loading impact" })).toBeInTheDocument();
    expect(await screen.findByRole("heading", { level: 2, name: "Impact" })).toBeInTheDocument();
  });
});

describe("AppRoutes /repositories service drawer wiring (#12647)", () => {
  it("threads onOpenService into the Grid detail panel workload chips", async () => {
    const onOpenService = vi.fn();
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/repositories?")) {
          return {
            data: {
              repositories: [
                {
                  id: "repository:checkout",
                  name: "checkout",
                  repo_slug: "acme/checkout",
                  is_dependency: false,
                  group_key: "Acme",
                  group_source: "repo_slug_namespace",
                  group_truth: "derived",
                  group_kind: "source",
                  group_reason: "derived from repository slug namespace",
                },
              ],
            },
            error: null,
            truth: null,
          };
        }
        if (path.endsWith("/stats")) {
          return {
            data: { repository: { name: "checkout" }, file_count: 1 },
            error: null,
            truth: null,
          };
        }
        if (path.endsWith("/story")) {
          return {
            data: { deployment_overview: { workloads: ["checkout-api"] } },
            error: null,
            truth: null,
          };
        }
        return { data: {}, error: null, truth: null };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/repositories"]}>
        <AppRoutes
          model={demoModel}
          client={client}
          source={{ base: "", key: "", mode: "private", status: "connected", msg: "" }}
          repositories={[]}
          onOpenService={onOpenService}
        />
      </MemoryRouter>,
    );

    fireEvent.click(await screen.findByRole("button", { name: "Table" }));
    fireEvent.click(await screen.findByText("checkout"));
    fireEvent.click(await screen.findByRole("button", { name: "Open service checkout-api" }));

    expect(onOpenService).toHaveBeenCalledWith("checkout-api");
  });

  it("passes repositoryCatalog to DependenciesPage so Package Chains lists human repository names", async () => {
    const repositoryCatalog = readyRepositoryCatalog([
      {
        groupKey: "payments",
        groupKind: "product",
        groupReason: "fixture",
        groupSource: "repo_slug_namespace",
        groupTruth: "derived",
        id: "repository:r_checkout",
        isDependency: false,
        name: "checkout-service",
        remoteUrl: "",
        repoSlug: "payments/checkout-service",
      },
    ]);

    render(
      <MemoryRouter initialEntries={["/dependencies?tab=chains"]}>
        <AppRoutes
          client={undefined}
          model={demoModel}
          onOpenService={vi.fn()}
          repositories={repositoryCatalog.repositories}
          repositoryCatalog={repositoryCatalog}
          source={{ base: "", key: "", mode: "demo", status: "connected", msg: "" }}
        />
      </MemoryRouter>,
    );

    const picker = await screen.findByRole("combobox", { name: "Repository" });
    fireEvent.focus(picker);
    expect(screen.getByRole("option", { name: /checkout-service/i })).toBeInTheDocument();
  });

  it("passes repositoryCatalog to FindingsPage so Code Scanning lists human repository names", async () => {
    const repositoryCatalog = readyRepositoryCatalog([
      {
        groupKey: "payments",
        groupKind: "product",
        groupReason: "fixture",
        groupSource: "repo_slug_namespace",
        groupTruth: "derived",
        id: "repository:r_checkout",
        isDependency: false,
        name: "checkout-service",
        remoteUrl: "",
        repoSlug: "payments/checkout-service",
      },
    ]);

    render(
      <MemoryRouter initialEntries={["/findings?tab=code"]}>
        <AppRoutes
          client={makeClient()}
          model={demoModel}
          onOpenService={vi.fn()}
          repositories={repositoryCatalog.repositories}
          repositoryCatalog={repositoryCatalog}
          source={{ base: "", key: "", mode: "demo", status: "connected", msg: "" }}
        />
      </MemoryRouter>,
    );

    const picker = await screen.findByRole("combobox", { name: "Repository" });
    fireEvent.focus(picker);
    expect(screen.getByRole("option", { name: /checkout-service/i })).toBeInTheDocument();
  });

  it("threads repositories into SbomPage so the repository scope picker offers human repo names", async () => {
    const repositoryCatalog = readyRepositoryCatalog([
      {
        groupKey: "payments",
        groupKind: "product",
        groupReason: "fixture",
        groupSource: "repo_slug_namespace",
        groupTruth: "derived",
        id: "repository:r_checkout",
        isDependency: false,
        name: "checkout-service",
        remoteUrl: "",
        repoSlug: "payments/checkout-service",
      },
    ]);
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/attachments/count")) {
          return { data: { total_attachments: 0 }, error: null, truth: null };
        }
        return {
          data: { group_by: "subject_digest", truncated: false, buckets: [] },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/sbom"]}>
        <AppRoutes
          client={client}
          model={demoModel}
          onOpenService={vi.fn()}
          repositories={repositoryCatalog.repositories}
          repositoryCatalog={repositoryCatalog}
          source={{ base: "", key: "", mode: "private", status: "connected", msg: "" }}
        />
      </MemoryRouter>,
    );

    const picker = await screen.findByRole("combobox", { name: "Repository scope filter" });
    fireEvent.focus(picker);
    expect(screen.getByRole("option", { name: /checkout-service/i })).toBeInTheDocument();
  });

  it("threads repositories into CloudPage and IacPage filter pickers", async () => {
    const repositoryCatalog = readyRepositoryCatalog([
      {
        groupKey: "infra",
        groupKind: "platform",
        groupReason: "fixture",
        groupSource: "repo_slug_namespace",
        groupTruth: "derived",
        id: "repository:r_infra",
        isDependency: false,
        name: "infra-eks",
        remoteUrl: "",
        repoSlug: "acme/infra-eks",
      },
    ]);

    const { unmount } = render(
      <MemoryRouter initialEntries={["/cloud"]}>
        <AppRoutes
          client={makeClient()}
          model={demoModel}
          onOpenService={vi.fn()}
          repositories={repositoryCatalog.repositories}
          repositoryCatalog={repositoryCatalog}
          source={{ base: "", key: "", mode: "demo", status: "connected", msg: "" }}
        />
      </MemoryRouter>,
    );

    const cloudPicker = await screen.findByRole("combobox", { name: "owning repository filter" });
    fireEvent.focus(cloudPicker);
    expect(screen.getByRole("option", { name: /infra-eks/i })).toBeInTheDocument();
    unmount();

    render(
      <MemoryRouter initialEntries={["/iac"]}>
        <AppRoutes
          client={makeClient()}
          model={demoModel}
          onOpenService={vi.fn()}
          repositories={repositoryCatalog.repositories}
          repositoryCatalog={repositoryCatalog}
          source={{ base: "", key: "", mode: "demo", status: "connected", msg: "" }}
        />
      </MemoryRouter>,
    );

    const iacPicker = await screen.findByRole("combobox", { name: "Filter by repository" });
    fireEvent.focus(iacPicker);
    expect(screen.getByRole("option", { name: /infra-eks/i })).toBeInTheDocument();
  });

  it("threads repositories into CICDRunCorrelationsPage filter picker", async () => {
    const repositoryCatalog = readyRepositoryCatalog([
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
    ]);

    render(
      <MemoryRouter initialEntries={["/ci-cd/run-correlations"]}>
        <AppRoutes
          client={makeClient()}
          model={demoModel}
          onOpenService={vi.fn()}
          repositories={repositoryCatalog.repositories}
          repositoryCatalog={repositoryCatalog}
          source={{ base: "", key: "", mode: "demo", status: "connected", msg: "" }}
        />
      </MemoryRouter>,
    );

    const cicdPicker = await screen.findByRole("combobox", { name: "Repository id" });
    fireEvent.focus(cicdPicker);
    expect(screen.getByRole("option", { name: /payments-api/i })).toBeInTheDocument();
  });
});
