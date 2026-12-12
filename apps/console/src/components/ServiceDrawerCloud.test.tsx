import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { CloudResourcesSection, providerLabel } from "./ServiceDrawerCloud";
import type { ServiceCloudResource, ServiceSpotlight } from "../api/eshuService";

function spotlight(overrides: Partial<ServiceSpotlight> = {}): ServiceSpotlight {
  return {
    name: "checkout",
    kind: "service",
    repo: "checkout",
    repoId: "repository:r_checkout",
    story: "story",
    environments: [],
    dependencies: [],
    deployedTargets: [],
    iacReferences: [],
    cloudResources: [],
    endpoints: [],
    limitations: [],
    stats: [],
    truth: "exact",
    freshness: "fresh",
    source: "live",
    ...overrides,
  };
}

function resource(
  index: number,
  overrides: Partial<ServiceCloudResource> = {},
): ServiceCloudResource {
  return {
    id: `cloud:${index}`,
    name: `resource-${index}`,
    provider: "aws",
    resourceType: "aws_ecs_service",
    region: "us-east-1",
    accountId: "123456789012",
    environment: "prod",
    correlated: true,
    basis: "",
    ...overrides,
  };
}

function renderSection(spot: ServiceSpotlight, onClose = () => {}): void {
  render(
    <MemoryRouter>
      <CloudResourcesSection spot={spot} onClose={onClose} />
    </MemoryRouter>,
  );
}

describe("providerLabel", () => {
  it("labels known providers cleanly", () => {
    expect(providerLabel("aws")).toBe("AWS");
    expect(providerLabel("gcp")).toBe("GCP");
    expect(providerLabel("azure")).toBe("Azure");
    expect(providerLabel("")).toBe("");
  });
});

describe("CloudResourcesSection", () => {
  it("renders an honest empty state", () => {
    renderSection(spotlight());
    expect(screen.getByText("No cloud resources or endpoints indexed.")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Browse cloud inventory/ })).not.toBeInTheDocument();
  });

  it("renders correlated ECS, ALB, and RDS resources with provider, type, and metadata", () => {
    renderSection(
      spotlight({
        cloudResources: [
          resource(1, { name: "checkout-ecs-service" }),
          resource(2, { name: "checkout-alb", resourceType: "aws_lb" }),
          resource(3, {
            name: "checkout-db",
            resourceType: "aws_db_instance",
            region: "us-west-2",
          }),
        ],
      }),
    );

    const section = screen.getByRole("region", { name: "Cloud resources and endpoints" });
    expect(within(section).getByText("checkout-ecs-service")).toBeInTheDocument();
    expect(within(section).getByText("checkout-alb")).toBeInTheDocument();
    expect(within(section).getByText("checkout-db")).toBeInTheDocument();
    expect(within(section).getAllByText("AWS")).toHaveLength(3);
    expect(within(section).getByText("aws_ecs_service")).toBeInTheDocument();
    expect(within(section).getAllByText("prod · us-east-1 · acct 123456789012")).toHaveLength(2);
    expect(within(section).queryByText("uncorrelated candidate")).not.toBeInTheDocument();
  });

  it("labels uncorrelated resources as candidates with their basis, never as confirmed", () => {
    renderSection(
      spotlight({
        cloudResources: [
          resource(1, {
            name: "maybe-queue",
            correlated: false,
            resourceType: "aws_sqs_queue",
            basis: "ambiguous_anchor",
          }),
          resource(2, {
            name: "plain-candidate",
            correlated: false,
            resourceType: "aws_sqs_queue",
            basis: "uncorrelated",
          }),
        ],
      }),
    );
    expect(screen.getAllByText("uncorrelated candidate")).toHaveLength(2);
    expect(screen.getByText("ambiguous anchor")).toBeInTheDocument();
    expect(screen.queryByText("uncorrelated")).not.toBeInTheDocument();
    expect(screen.getByText("maybe-queue")).toBeInTheDocument();
  });

  it("renders endpoints with public visibility and a clickable source link that closes the drawer", () => {
    const onClose = vi.fn();
    renderSection(
      spotlight({
        endpoints: [
          {
            target: "checkout.example.com",
            kind: "hostname",
            environment: "prod",
            visibility: "public",
            filePath: "k8s/ingress.yaml",
          },
          {
            target: "/prod/docs",
            kind: "docs_route",
            environment: "prod",
            visibility: "internal",
            filePath: "",
          },
        ],
      }),
      onClose,
    );

    expect(screen.getByText("checkout.example.com")).toBeInTheDocument();
    expect(screen.getAllByText("prod")).toHaveLength(2);
    expect(screen.getByText("public")).toBeInTheDocument();
    expect(screen.queryByText("hostname")).not.toBeInTheDocument();
    expect(screen.getByText("docs_route")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "k8s/ingress.yaml" });
    expect(link).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_checkout/source?path=k8s%2Fingress.yaml",
    );
    fireEvent.click(link);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("collapses cloud resources past six rows with Show all (N) and Show fewer", () => {
    renderSection(spotlight({ cloudResources: Array.from({ length: 8 }, (_, i) => resource(i)) }));
    expect(screen.getAllByRole("listitem")).toHaveLength(6);
    const toggle = screen.getByRole("button", { name: "Show all (8)" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);
    expect(screen.getAllByRole("listitem")).toHaveLength(8);
    fireEvent.click(screen.getByRole("button", { name: "Show fewer" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(6);
  });

  it("links to the cloud inventory and closes the drawer on click", () => {
    const onClose = vi.fn();
    renderSection(spotlight({ cloudResources: [resource(1)] }), onClose);
    const link = screen.getByRole("link", { name: "Browse cloud inventory →" });
    expect(link).toHaveAttribute("href", "/cloud");
    fireEvent.click(link);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
