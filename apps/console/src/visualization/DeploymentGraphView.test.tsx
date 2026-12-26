import { fireEvent, render, screen, within } from "@testing-library/react";

import { DeploymentGraphView } from "./DeploymentGraphView";
import type { DeploymentGraph } from "../api/mockData";

describe("DeploymentGraphView", () => {
  it("renders full deployment names and lets users drill into nodes", () => {
    const graph: DeploymentGraph = {
      links: [
        {
          detail: "iac-eks-argocd owns the ApplicationSet source evidence.",
          label: "DEPLOYS_FROM",
          source: "source:iac-eks-argocd",
          target: "evidence:argocd:iac-eks-argocd",
        },
        {
          label: "configures",
          source: "evidence:argocd:iac-eks-argocd",
          target: "target:service",
        },
      ],
      nodes: [
        {
          column: 0,
          id: "source:iac-eks-argocd",
          kind: "repository",
          label: "iac-eks-argocd",
          lane: "argocd:iac-eks-argocd",
        },
        {
          column: 1,
          detail: "applicationsets/devops/core-mcps/items-search-mcp.yaml",
          id: "evidence:argocd:iac-eks-argocd",
          kind: "evidence",
          label: "ArgoCD ApplicationSet",
          lane: "argocd:iac-eks-argocd",
        },
        {
          column: 3,
          id: "target:service",
          kind: "service",
          label: "items-chatgpt-app service",
          lane: "service",
        },
      ],
    };

    render(<DeploymentGraphView graph={graph} />);

    const graphImage = screen.getByRole("group", { name: "Deployment evidence graph" });
    expect(within(graphImage).getAllByRole("button").length).toBeGreaterThan(0);
    expect(screen.queryByRole("img", { name: "Deployment evidence graph" })).toBeNull();
    expect(within(graphImage).getByText("ArgoCD")).toBeInTheDocument();
    expect(within(graphImage).getByText("ApplicationSet")).toBeInTheDocument();
    expect(within(graphImage).getByText("DEPLOYS_FROM", { selector: "text" })).toBeInTheDocument();
    expect(screen.queryByText(/\.\.\./)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /ArgoCD ApplicationSet evidence/i }));
    expect(
      screen.getByRole("button", {
        name: /DEPLOYS_FROM source:iac-eks-argocd -> evidence:argocd:iac-eks-argocd/i,
      }),
    ).toBeInTheDocument();

    expect(
      screen.getByText(/applicationsets\/devops\/core-mcps\/items-search-mcp\.yaml/i),
    ).toBeInTheDocument();

    fireEvent.click(
      within(graphImage).getByRole("button", { name: /inspect DEPLOYS_FROM relationship/i }),
    );

    expect(screen.getByText("Selected relationship")).toBeInTheDocument();
    expect(screen.getByText("source:iac-eks-argocd")).toBeInTheDocument();
    expect(screen.getByText("evidence:argocd:iac-eks-argocd")).toBeInTheDocument();
    expect(
      screen.getByText("iac-eks-argocd owns the ApplicationSet source evidence."),
    ).toBeInTheDocument();
  });

  it("gives dense evidence graphs first-class canvas controls and spacing", () => {
    const graph: DeploymentGraph = {
      links: [
        {
          label: "deploys from",
          source: "source:helm-charts",
          target: "evidence:helm",
        },
        {
          label: "targets",
          source: "evidence:helm",
          target: "environment:qa",
        },
        {
          label: "configures",
          source: "environment:qa",
          target: "target:service",
        },
      ],
      nodes: [
        {
          column: 0,
          id: "source:helm-charts",
          kind: "repository",
          label: "helm-charts",
          lane: "helm",
        },
        {
          column: 1,
          id: "evidence:helm",
          kind: "evidence",
          label: "Helm chart/values",
          lane: "helm",
        },
        {
          column: 2,
          id: "environment:qa",
          kind: "environment",
          label: "qa",
          lane: "helm",
        },
        {
          column: 0,
          id: "source:terraform-stack-node10",
          kind: "repository",
          label: "terraform-stack-node10",
          lane: "terraform-node10",
        },
        {
          column: 1,
          id: "evidence:terraform-node10",
          kind: "evidence",
          label: "Terraform ECS",
          lane: "terraform-node10",
        },
        {
          column: 0,
          id: "source:terraform-stack-saved-items",
          kind: "repository",
          label: "terraform-stack-saved-items",
          lane: "terraform-saved-items",
        },
        {
          column: 1,
          id: "evidence:terraform-saved-items",
          kind: "evidence",
          label: "Terraform ECS",
          lane: "terraform-saved-items",
        },
        {
          column: 3,
          id: "target:service",
          kind: "service",
          label: "repository service",
          lane: "service",
        },
      ],
    };

    render(<DeploymentGraphView graph={graph} />);

    const graphImage = screen.getByRole("group", { name: "Deployment evidence graph" });
    expect(graphImage).toHaveAttribute("viewBox", "0 0 1280 620");
    expect(
      screen.getByRole("button", { name: "Expand evidence graph widget" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Zoom in evidence graph" })).toBeInTheDocument();
    expect(screen.getByText("8 nodes")).toBeInTheDocument();
    expect(screen.getByText("3 relationships")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Zoom in evidence graph" }));

    expect(screen.getByTestId("deployment-graph-viewport")).toHaveAttribute(
      "transform",
      "translate(0 0) scale(1.2)",
    );
  });
});
