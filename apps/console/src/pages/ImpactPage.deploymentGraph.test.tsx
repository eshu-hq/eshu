import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import { ImpactPage } from "./ImpactPage";
import type { EshuApiClient } from "../api/client";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";

describe("ImpactPage deployment topology", () => {
  it("renders exact graph composition, structured evidence, narrative, and pivots", async () => {
    const client = {
      post: async (path: string) => {
        if (path === "/api/v0/impact/change-surface/investigate") {
          return { data: zeroChangeSurface(), error: null, truth: truth("derived", "fresh") };
        }
        if (path === "/api/v0/impact/trace-deployment-chain") {
          return { data: deploymentTrace(), error: null, truth: truth("exact", "stale") };
        }
        throw new Error(`unexpected path ${path}`);
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/impact?kind=service&target=catalog-api&tab=deployment"]}>
        <ImpactPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Deployment topology")).toBeInTheDocument();
    const composition = screen.getByLabelText("Graph composition evidence");
    expect(within(composition).getByText("deployment trace")).toBeInTheDocument();
    expect(within(composition).getByText("truth exact")).toBeInTheDocument();
    expect(within(composition).getByText("basis authoritative_graph")).toBeInTheDocument();
    expect(within(composition).getByText("freshness stale")).toBeInTheDocument();
    expect(within(composition).getByText("10/10 nodes")).toBeInTheDocument();
    expect(within(composition).getByText("7/7 edges")).toBeInTheDocument();
    expect(within(composition).getByText(/composition \d+\.\d{3} ms/)).toBeInTheDocument();
    expect(document.querySelector(".gnode-instance")).not.toBeNull();
    expect(document.querySelector(".gnode-platform")).not.toBeNull();

    expect(await screen.findByText("Full deployment narrative")).toBeInTheDocument();
    expect(
      screen.getByText("catalog-api runs on ECS and Kubernetes through deployment-config."),
    ).toBeInTheDocument();
    expect(screen.getByText("2 runtime instances")).toBeInTheDocument();
    expect(screen.getByText("Runtime instances and platforms")).toBeInTheDocument();
    expect(screen.getAllByText(/platform:ecs:catalog-ecs/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/platform:kubernetes:catalog-eks/).length).toBeGreaterThan(0);
    expect(screen.getByText("Deployment facts")).toBeInTheDocument();
    expect(screen.getByText("DEPLOYS FROM")).toBeInTheDocument();
    expect(screen.getByText("Cloud resources")).toBeInTheDocument();
    expect(screen.getByText("Kubernetes resources")).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByRole("link", { name: "Service story" })).toHaveAttribute(
        "href",
        "/service-story/catalog-api",
      );
    });
    expect(screen.getByRole("link", { name: "Workload context" })).toHaveAttribute(
      "href",
      "/workspace/services/workload%3Acatalog-api",
    );
    expect(screen.getByRole("link", { name: "Repository source" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_catalog/source",
    );
    expect(screen.getByRole("link", { name: "deployment-config" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_config/source",
    );
    expect(
      screen.queryByRole("button", { name: "Inspect graph for prod environment" }),
    ).not.toBeInTheDocument();
    const runtimeInstanceRow = screen.getByText("instance:catalog:prod").closest("article");
    expect(runtimeInstanceRow).not.toBeNull();
    expect(
      within(runtimeInstanceRow as HTMLElement).queryByText("Outside bounded graph"),
    ).not.toBeInTheDocument();
    expect(screen.getAllByText("prod").length).toBeGreaterThan(0);
    expect(
      screen.getByRole("button", { name: "Inspect graph for prod runtime instance" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Inspect graph for catalog-ecs platform" }),
    ).toBeInTheDocument();
    const selectedPanel = screen.getByText("Selected entity").closest("section");
    expect(selectedPanel).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Inspect graph for lead-events" }));
    expect(within(selectedPanel as HTMLElement).getByText("cloud:queue")).toBeInTheDocument();
  });

  it("labels evidence pivots that fall outside the bounded graph", async () => {
    const cloudResources = Array.from({ length: 70 }, (_, index) => ({
      id: `cloud:${String(index).padStart(2, "0")}`,
      name: `cloud-${String(index).padStart(2, "0")}`,
      resource_type: "aws_sqs_queue",
    }));
    const client = {
      post: async (path: string) => {
        if (path === "/api/v0/impact/change-surface/investigate") {
          return { data: zeroChangeSurface(), error: null, truth: truth("derived", "fresh") };
        }
        if (path === "/api/v0/impact/trace-deployment-chain") {
          return {
            data: deploymentTrace(cloudResources),
            error: null,
            truth: truth("exact", "fresh"),
          };
        }
        throw new Error(`unexpected path ${path}`);
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/impact?kind=service&target=catalog-api&tab=deployment"]}>
        <ImpactPage client={client} model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Deployment topology")).toBeInTheDocument();
    const omittedRow = (await screen.findByText("cloud-69")).closest("article");
    expect(omittedRow).not.toBeNull();
    expect(
      within(omittedRow as HTMLElement).queryByRole("button", {
        name: "Inspect graph for cloud-69",
      }),
    ).not.toBeInTheDocument();
    expect(
      within(omittedRow as HTMLElement).getByText("Outside bounded graph"),
    ).toBeInTheDocument();
  });
});

function deploymentTrace(
  cloudResources: readonly Record<string, unknown>[] = [
    { id: "cloud:queue", name: "lead-events", resource_type: "aws_sqs_queue" },
  ],
): Record<string, unknown> {
  return {
    cloud_resources: cloudResources,
    deployment_sources: [
      {
        confidence: 0.98,
        reason: "canonical deployment source",
        relationship_type: "DEPLOYS_FROM",
        repo_id: "repository:r_config",
        repo_name: "deployment-config",
        source_id: "repository:r_config",
        target_id: "repository:r_catalog",
      },
    ],
    deployment_facts: [
      {
        confidence: 0.98,
        reason: "canonical deployment source",
        target: "deployment-config",
        target_id: "repository:r_config",
        type: "DEPLOYS_FROM",
      },
    ],
    instances: [
      {
        environment: "prod",
        instance_id: "instance:catalog:prod",
        platforms: [
          {
            platform_id: "platform:ecs:catalog-ecs",
            platform_kind: "ecs",
            platform_name: "catalog-ecs",
            ...directRuntimeTopology("instance:catalog:prod", "platform:ecs:catalog-ecs"),
          },
          {
            platform_id: "platform:kubernetes:catalog-eks",
            platform_kind: "kubernetes",
            platform_name: "catalog-eks",
            ...directRuntimeTopology("instance:catalog:prod", "platform:kubernetes:catalog-eks"),
          },
        ],
      },
      {
        environment: "stage",
        instance_id: "instance:catalog:stage",
        platforms: [
          {
            platform_id: "platform:kubernetes:catalog-stage-eks",
            platform_kind: "kubernetes",
            platform_name: "catalog-stage-eks",
            ...directRuntimeTopology(
              "instance:catalog:stage",
              "platform:kubernetes:catalog-stage-eks",
            ),
          },
        ],
      },
    ],
    k8s_resources: [{ entity_id: "k8s:catalog", entity_name: "catalog-api", kind: "Deployment" }],
    repo_id: "repository:r_catalog",
    repo_name: "catalog-api",
    service_name: "catalog-api",
    story: "catalog-api runs on ECS and Kubernetes through deployment-config.",
    topology_edges: [
      {
        relationship_type: "DEFINES",
        source_id: "repository:r_catalog",
        target_id: "workload:catalog-api",
      },
      {
        relationship_type: "INSTANCE_OF",
        source_id: "instance:catalog:prod",
        target_id: "workload:catalog-api",
      },
      {
        relationship_type: "INSTANCE_OF",
        source_id: "instance:catalog:stage",
        target_id: "workload:catalog-api",
      },
    ],
    workload_id: "workload:catalog-api",
  };
}

function directRuntimeTopology(sourceID: string, targetID: string): Record<string, unknown> {
  return {
    topology_basis: "direct_runtime",
    topology_edges: [
      {
        relationship_type: "RUNS_ON",
        source_id: sourceID,
        target_id: targetID,
      },
    ],
  };
}

function truth(level: string, freshness: string): Record<string, unknown> {
  return {
    basis: "authoritative_graph",
    capability: "platform_impact.deployment_chain",
    freshness: { state: freshness },
    level,
    profile: "local_authoritative",
  };
}

function zeroChangeSurface(): Record<string, unknown> {
  return {
    code_surface: {
      changed_files: [],
      matched_file_count: 0,
      source_backends: [],
      symbol_count: 0,
      touched_symbols: [],
    },
    coverage: {
      direct_count: 0,
      limit: 25,
      max_depth: 4,
      query_shape: "resolved_change_surface_traversal",
      transitive_count: 0,
      truncated: false,
    },
    direct_impact: [],
    impact_summary: { direct_count: 0, total_count: 0, transitive_count: 0 },
    scope: { limit: 25, max_depth: 4, target: "catalog-api", target_type: "service" },
    source_backend: "authoritative_graph",
    target_resolution: {
      input: "catalog-api",
      selected: { id: "workload:catalog-api", labels: ["Workload"], name: "catalog-api" },
      status: "resolved",
      target_type: "service",
      truncated: false,
    },
    transitive_impact: [],
    truncated: false,
  };
}
