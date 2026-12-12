import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { vi } from "vitest";

import { ServiceDrawer } from "./ServiceDrawer";
import type { EshuApiClient } from "../api/client";
import { demoModel } from "../console/demoModel";
import type { ConsoleModel } from "../console/types";

function renderDrawer(model: ConsoleModel, name = "checkout-service"): void {
  render(
    <MemoryRouter>
      <ServiceDrawer name={name} model={model} onClose={() => {}} />
    </MemoryRouter>,
  );
}

describe("ServiceDrawer drill-downs", () => {
  it("derives the findings count from the same vulnerabilities the rows list (no drift)", () => {
    const model: ConsoleModel = {
      ...demoModel,
      vulnerabilities: [
        {
          id: "CVE-2026-1",
          package: "left-pad",
          severity: "high",
          cvss: 8.1,
          kev: false,
          fixedVersion: "2.0.1",
          services: ["checkout-service"],
        },
        {
          id: "CVE-2026-2",
          package: "other",
          severity: "low",
          cvss: 3.1,
          kev: false,
          fixedVersion: null,
          services: ["payments-api"],
        },
      ],
    };
    renderDrawer(model);
    // Only one CVE affects checkout-service, so the count must read 1.
    const findingsBtn = screen.getByRole("button", { name: /Findings \(1\)/ });
    fireEvent.click(findingsBtn);
    expect(screen.getByText("CVE-2026-1")).toBeInTheDocument();
    expect(screen.queryByText("CVE-2026-2")).not.toBeInTheDocument();
    expect(screen.getByText(/1 high/)).toBeInTheDocument();
  });

  it("exposes blast-radius and callers drill-down controls", () => {
    renderDrawer(demoModel);
    expect(screen.getByRole("button", { name: /Blast radius/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Callers \/ importers/ })).toBeInTheDocument();
  });

  it("offers an explicit Exposure Path pivot for a global service result", () => {
    renderDrawer(demoModel);

    expect(screen.getByRole("link", { name: "Trace exposure →" })).toHaveAttribute(
      "href",
      "/exposure?service=checkout-service",
    );
  });

  it("does not guess a canonical Exposure Path handle for duplicate display names", () => {
    const duplicate = demoModel.services[0];
    if (!duplicate) throw new Error("demo model must include a service fixture");
    const model: ConsoleModel = {
      ...demoModel,
      services: [
        { ...duplicate, id: "workload:shared-us", name: "Shared API" },
        { ...duplicate, id: "workload:shared-eu", name: "Shared API" },
      ],
    };

    renderDrawer(model, "Shared API");

    expect(screen.getByRole("link", { name: "Trace exposure →" })).toHaveAttribute(
      "href",
      "/exposure?service=Shared%20API",
    );
  });
});

describe("ServiceDrawer live deployment evidence", () => {
  const ledger = {
    id: "workload:ledger-nightly-reconcile",
    name: "ledger-nightly-reconcile",
    kind: "cronjob",
    repo: "ledger",
    repoId: "repository:r_ledger",
    environments: ["prod"],
    truth: "exact" as const,
    freshness: "fresh" as const,
  };
  const liveModel: ConsoleModel = { ...demoModel, source: "live", services: [ledger] };

  function envelope(data: unknown): unknown {
    return { data, error: null, truth: { level: "exact", freshness: { state: "fresh" } } };
  }

  function liveClient(
    story: unknown,
    context: unknown,
  ): { readonly client: EshuApiClient; readonly get: ReturnType<typeof vi.fn> } {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/story")) return envelope(story);
      if (path.includes("/context")) return envelope(context);
      throw new Error(`unexpected GET ${path}`);
    });
    return { client: { get } as unknown as EshuApiClient, get };
  }

  function renderLive(
    client: EshuApiClient,
    model: ConsoleModel = liveModel,
    onClose = () => {},
  ): void {
    render(
      <MemoryRouter>
        <ServiceDrawer
          name="ledger-nightly-reconcile"
          model={model}
          client={client}
          onClose={onClose}
        />
      </MemoryRouter>,
    );
  }

  const richContext = {
    id: "workload:ledger-nightly-reconcile",
    kind: "cronjob",
    instances: [
      {
        environment: "prod",
        platforms: [
          {
            platform_id: "platform:eks:prod-us-east-1",
            platform_name: "eks-prod-us-east-1",
            platform_kind: "eks",
          },
        ],
        materialization_provenance: ["argocd_application", "helm_chart"],
      },
    ],
    infrastructure: [
      { type: "TerraformResource", name: "aws_cronjob.ledger", file_path: "infra/cron.tf" },
      { type: "HelmChart", name: "ledger", file_path: "charts/ledger/Chart.yaml" },
    ],
    partial_reasons: ["infrastructure_truncated"],
  };

  it("requests story and workload context with the selected service id and renders where it is deployed", async () => {
    const { client, get } = liveClient(
      { repository: { id: "repository:r_ledger", name: "ledger" } },
      richContext,
    );
    renderLive(client);

    expect(await screen.findByText("eks-prod-us-east-1")).toBeInTheDocument();
    expect(get).toHaveBeenCalledWith(
      "/api/v0/services/ledger-nightly-reconcile/story?service_id=workload%3Aledger-nightly-reconcile",
    );
    expect(get).toHaveBeenCalledWith(
      "/api/v0/workloads/workload%3Aledger-nightly-reconcile/context",
    );
    expect(screen.getByText("EKS")).toBeInTheDocument();
    expect(screen.getByText("ArgoCD")).toBeInTheDocument();
    expect(screen.getByText("cronjob")).toBeInTheDocument();
  });

  it("links the repository and IaC files into the source viewer and closes on click", async () => {
    const onClose = vi.fn();
    const { client } = liveClient(
      { repository: { id: "repository:r_ledger", name: "ledger" } },
      richContext,
    );
    renderLive(client, liveModel, onClose);

    const repoLink = await screen.findByRole("link", { name: /Repository\s+ledger/ });
    expect(repoLink).toHaveAttribute("href", "/repositories/repository%3Ar_ledger/source");
    const iacLink = screen.getByRole("link", { name: "infra/cron.tf" });
    expect(iacLink).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_ledger/source?path=infra%2Fcron.tf",
    );
    fireEvent.click(iacLink);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("shows IaC family summaries and the partial-read notice", async () => {
    const { client } = liveClient(
      { repository: { id: "repository:r_ledger", name: "ledger" } },
      richContext,
    );
    renderLive(client);

    expect(await screen.findByRole("button", { name: "Terraform (1)" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Helm (1)" })).toBeInTheDocument();
    const notice = screen.getByRole("status");
    expect(within(notice).getByText("infrastructure truncated")).toBeInTheDocument();
  });

  it("renders honest empty states and an Unlinked badge for an undeployed, unowned workload", async () => {
    const orphan = { ...ledger, repo: "", repoId: undefined };
    const { client } = liveClient({}, {});
    renderLive(client, { ...liveModel, services: [orphan] });

    expect(await screen.findByText("No runtime deployment targets indexed.")).toBeInTheDocument();
    expect(screen.getByText("No IaC or deployment config references indexed.")).toBeInTheDocument();
    expect(screen.getByText("Unlinked")).toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("falls back to the repository name badge when only a name is known", async () => {
    const { client } = liveClient({ repository: { name: "name-only" } }, {});
    renderLive(client);

    expect(await screen.findByText("name-only")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Repository/ })).not.toBeInTheDocument();
    expect(screen.queryByText("Unlinked")).not.toBeInTheDocument();
  });

  it("offers service story, service report, and exposure drill-down links", async () => {
    const onClose = vi.fn();
    const { client } = liveClient({}, {});
    renderLive(client, liveModel, onClose);

    const story = await screen.findByRole("link", { name: "Service story →" });
    expect(story).toHaveAttribute("href", "/service-story/ledger-nightly-reconcile");
    expect(screen.getByRole("link", { name: "Service report →" })).toHaveAttribute(
      "href",
      "/service-report/ledger-nightly-reconcile",
    );
    expect(screen.getByRole("link", { name: "Trace exposure →" })).toHaveAttribute(
      "href",
      "/exposure?service=workload%3Aledger-nightly-reconcile",
    );
    fireEvent.click(story);
    expect(onClose).toHaveBeenCalled();
  });

  it("renders cloud resources and endpoints in the live drawer", async () => {
    const { client } = liveClient(
      { repository: { id: "repository:r_ledger", name: "ledger" } },
      {
        ...richContext,
        cloud_resources: [
          {
            id: "cloud:ecs",
            name: "ledger-ecs-service",
            resource_type: "aws_ecs_service",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "123456789012",
          },
        ],
        entrypoints: [
          {
            type: "hostname",
            target: "ledger.example.com",
            environment: "prod",
            visibility: "public",
            relative_path: "k8s/ingress.yaml",
          },
        ],
      },
    );
    renderLive(client);

    expect(await screen.findByText("ledger-ecs-service")).toBeInTheDocument();
    expect(screen.getByText("ledger.example.com")).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Cloud resources and endpoints" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Browse cloud inventory →" })).toHaveAttribute(
      "href",
      "/cloud",
    );
  });

  it("resets cloud section expansion when switching from one service to another", async () => {
    const billing = {
      ...ledger,
      id: "workload:billing-worker",
      name: "billing-worker",
      kind: "worker",
      repo: "billing",
      repoId: "repository:r_billing",
    };
    const twoServiceModel: ConsoleModel = { ...liveModel, services: [ledger, billing] };
    const cloudList = (prefix: string) =>
      Array.from({ length: 8 }, (_, i) => ({
        id: `cloud:${prefix}-${i}`,
        name: `${prefix}-resource-${i}`,
        resource_type: "aws_ecs_service",
        provider: "aws",
        environment: "prod",
        region: "us-east-1",
        account_id: "123456789012",
      }));
    const get = vi.fn(async (path: string) => {
      if (path.includes("ledger-nightly-reconcile") && path.includes("/story")) {
        return envelope({ repository: { id: "repository:r_ledger", name: "ledger" } });
      }
      if (path.includes("ledger-nightly-reconcile") && path.includes("/context")) {
        return envelope({ ...richContext, cloud_resources: cloudList("ledger") });
      }
      if (path.includes("billing-worker") && path.includes("/story")) {
        return envelope({ repository: { id: "repository:r_billing", name: "billing" } });
      }
      if (path.includes("billing-worker") && path.includes("/context")) {
        return envelope({
          id: "workload:billing-worker",
          kind: "worker",
          cloud_resources: cloudList("billing"),
        });
      }
      throw new Error(`unexpected GET ${path}`);
    });
    const client = { get } as unknown as EshuApiClient;

    const { rerender } = render(
      <MemoryRouter>
        <ServiceDrawer
          name="ledger-nightly-reconcile"
          model={twoServiceModel}
          client={client}
          onClose={() => {}}
        />
      </MemoryRouter>,
    );

    const showAll = await screen.findByRole("button", { name: "Show all (8)" });
    fireEvent.click(showAll);
    expect(screen.getByRole("button", { name: "Show fewer" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(screen.getByText("ledger-resource-7")).toBeInTheDocument();

    rerender(
      <MemoryRouter>
        <ServiceDrawer
          name="billing-worker"
          model={twoServiceModel}
          client={client}
          onClose={() => {}}
        />
      </MemoryRouter>,
    );

    const billingToggle = await screen.findByRole("button", { name: "Show all (8)" });
    expect(billingToggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByText("billing-resource-0")).toBeInTheDocument();
    expect(screen.queryByText("billing-resource-7")).not.toBeInTheDocument();
  });

  it("resets the IaC family filter when switching from one service to another", async () => {
    const billing = {
      ...ledger,
      id: "workload:billing-worker",
      name: "billing-worker",
      kind: "worker",
      repo: "billing",
      repoId: "repository:r_billing",
    };
    const twoServiceModel: ConsoleModel = { ...liveModel, services: [ledger, billing] };
    const get = vi.fn(async (path: string) => {
      if (path.includes("ledger-nightly-reconcile") && path.includes("/story")) {
        return envelope({ repository: { id: "repository:r_ledger", name: "ledger" } });
      }
      if (path.includes("ledger-nightly-reconcile") && path.includes("/context")) {
        return envelope(richContext);
      }
      if (path.includes("billing-worker") && path.includes("/story")) {
        return envelope({ repository: { id: "repository:r_billing", name: "billing" } });
      }
      if (path.includes("billing-worker") && path.includes("/context")) {
        return envelope({
          id: "workload:billing-worker",
          kind: "worker",
          infrastructure: [
            { type: "HelmChart", name: "billing", file_path: "charts/billing/Chart.yaml" },
          ],
        });
      }
      throw new Error(`unexpected GET ${path}`);
    });
    const client = { get } as unknown as EshuApiClient;

    const { rerender } = render(
      <MemoryRouter>
        <ServiceDrawer
          name="ledger-nightly-reconcile"
          model={twoServiceModel}
          client={client}
          onClose={() => {}}
        />
      </MemoryRouter>,
    );

    const tfBtn = await screen.findByRole("button", { name: "Terraform (1)" });
    fireEvent.click(tfBtn);
    expect(tfBtn).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByText("charts/ledger/Chart.yaml")).not.toBeInTheDocument();

    rerender(
      <MemoryRouter>
        <ServiceDrawer
          name="billing-worker"
          model={twoServiceModel}
          client={client}
          onClose={() => {}}
        />
      </MemoryRouter>,
    );

    expect(
      await screen.findByRole("link", { name: "charts/billing/Chart.yaml" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Helm (1)" })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
  });
});
