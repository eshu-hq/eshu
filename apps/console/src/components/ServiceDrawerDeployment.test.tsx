import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import {
  DeployedSection,
  IacSection,
  LimitationsNotice,
  platformKindLabel,
  sourceHref,
} from "./ServiceDrawerDeployment";
import type { IacReference, ServiceSpotlight } from "../api/eshuService";

function spotlight(overrides: Partial<ServiceSpotlight> = {}): ServiceSpotlight {
  return {
    name: "ledger-nightly-reconcile",
    kind: "cronjob",
    repo: "ledger",
    repoId: "repository:r_ledger",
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

function ref(index: number, overrides: Partial<IacReference> = {}): IacReference {
  return {
    family: "Terraform",
    name: `resource-${index}`,
    detail: "aws_ecs_service",
    filePath: `infra/file-${index}.tf`,
    repoId: "repository:r_ledger",
    repoName: "ledger",
    ...overrides,
  };
}

function renderInRouter(node: React.JSX.Element): void {
  render(<MemoryRouter>{node}</MemoryRouter>);
}

describe("sourceHref and platformKindLabel", () => {
  it("encodes repo ids and paths", () => {
    expect(sourceHref("repository:r_a b")).toBe("/repositories/repository%3Ar_a%20b/source");
    expect(sourceHref("repository:r_a", "dir/a b.tf")).toBe(
      "/repositories/repository%3Ar_a/source?path=dir%2Fa%20b.tf",
    );
  });

  it("labels known platform kinds and title-cases the rest", () => {
    expect(platformKindLabel("eks")).toBe("EKS");
    expect(platformKindLabel("K8S")).toBe("Kubernetes");
    expect(platformKindLabel("nomad")).toBe("Nomad");
    expect(platformKindLabel("")).toBe("");
  });
});

describe("DeployedSection", () => {
  it("renders an honest empty state and still shows reported environments", () => {
    renderInRouter(<DeployedSection spot={spotlight({ environments: ["prod", "qa"] })} />);

    expect(screen.getByText("No runtime deployment targets indexed.")).toBeInTheDocument();
    expect(screen.getByText("prod")).toBeInTheDocument();
    expect(screen.getByText("qa")).toBeInTheDocument();
  });

  it("renders runtime environment, platform kind, cluster name, and provenance badges", () => {
    renderInRouter(
      <DeployedSection
        spot={spotlight({
          environments: ["prod"],
          deployedTargets: [
            {
              basis: "runtime",
              environments: ["prod"],
              platformKinds: ["eks"],
              platformNames: ["eks-prod-us-east-1"],
              provenance: ["ArgoCD", "Helm"],
            },
          ],
        })}
      />,
    );

    expect(screen.queryByText("No runtime deployment targets indexed.")).not.toBeInTheDocument();
    expect(screen.getByText("EKS")).toBeInTheDocument();
    expect(screen.getByText("eks-prod-us-east-1")).toBeInTheDocument();
    expect(screen.getByText("ArgoCD")).toBeInTheDocument();
    expect(screen.getByText("Helm")).toBeInTheDocument();
    expect(screen.getByText("runtime")).toBeInTheDocument();
  });

  it("renders a story lane fallback as a single row with its reported sets", () => {
    renderInRouter(
      <DeployedSection
        spot={spotlight({
          environments: ["prod", "qa"],
          deployedTargets: [
            {
              basis: "lane",
              environments: ["prod", "qa"],
              platformKinds: ["eks"],
              platformNames: ["eks-prod", "eks-qa"],
              provenance: ["Kubernetes Gitops"],
            },
          ],
        })}
      />,
    );

    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    expect(screen.getByText("prod")).toBeInTheDocument();
    expect(screen.getByText("qa")).toBeInTheDocument();
    expect(screen.getByText("eks-prod, eks-qa")).toBeInTheDocument();
    expect(screen.getByText("story lane")).toBeInTheDocument();
  });

  it("marks an environment-only target as having no platform record", () => {
    renderInRouter(
      <DeployedSection
        spot={spotlight({
          environments: ["dev"],
          deployedTargets: [
            {
              basis: "runtime",
              environments: ["dev"],
              platformKinds: [],
              platformNames: [],
              provenance: [],
            },
          ],
        })}
      />,
    );
    expect(screen.getByText("No platform record")).toBeInTheDocument();
  });
});

describe("IacSection", () => {
  it("renders an honest empty state", () => {
    renderInRouter(<IacSection spot={spotlight()} onClose={() => {}} />);
    expect(screen.getByText("No IaC or deployment config references indexed.")).toBeInTheDocument();
  });

  it("links files to the repository source and labels cross-repository references", () => {
    const onClose = vi.fn();
    renderInRouter(
      <IacSection
        spot={spotlight({
          iacReferences: [
            ref(1),
            ref(2, {
              family: "ArgoCD",
              name: "ledger-app",
              detail: "",
              filePath: "apps/ledger/application.yaml",
              repoId: "repository:r_gitops",
              repoName: "gitops",
            }),
            ref(3, {
              family: "Kubernetes",
              name: "ledger",
              filePath: "",
              repoId: "repository:r_ledger",
            }),
          ],
        })}
        onClose={onClose}
      />,
    );

    const own = screen.getByRole("link", { name: "infra/file-1.tf" });
    expect(own).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_ledger/source?path=infra%2Ffile-1.tf",
    );
    const cross = screen.getByRole("link", { name: "apps/ledger/application.yaml" });
    expect(cross).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_gitops/source?path=apps%2Fledger%2Fapplication.yaml",
    );
    expect(screen.getByText("in gitops")).toBeInTheDocument();
    expect(screen.getAllByText("in gitops")).toHaveLength(1);
    fireEvent.click(cross);
    expect(onClose).toHaveBeenCalled();
    // No path, no link: the Kubernetes row renders its name only.
    expect(screen.getAllByRole("link")).toHaveLength(2);
  });

  it("shows family summary pills that filter the list", () => {
    renderInRouter(
      <IacSection
        spot={spotlight({
          iacReferences: [
            ref(1),
            ref(2),
            ref(3, { family: "Helm", name: "chart", filePath: "charts/Chart.yaml" }),
          ],
        })}
        onClose={() => {}}
      />,
    );

    const terraform = screen.getByRole("button", { name: "Terraform (2)" });
    expect(screen.getByRole("button", { name: "Helm (1)" })).toBeInTheDocument();
    fireEvent.click(terraform);
    expect(terraform).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByText("chart")).not.toBeInTheDocument();
    fireEvent.click(terraform);
    expect(screen.getByText("chart")).toBeInTheDocument();
  });

  it("collapses to eight rows and expands with Show all (N) / Show fewer", () => {
    const refs = Array.from({ length: 11 }, (_, i) => ref(i));
    renderInRouter(<IacSection spot={spotlight({ iacReferences: refs })} onClose={() => {}} />);

    const list = screen.getAllByRole("list")[0];
    if (!list) throw new Error("expected the reference list");
    expect(within(list).getAllByRole("listitem")).toHaveLength(8);
    fireEvent.click(screen.getByRole("button", { name: "Show all (11)" }));
    expect(within(list).getAllByRole("listitem")).toHaveLength(11);
    fireEvent.click(screen.getByRole("button", { name: "Show fewer" }));
    expect(within(list).getAllByRole("listitem")).toHaveLength(8);
  });

  it("offers no expansion toggle at or below eight references", () => {
    renderInRouter(
      <IacSection
        spot={spotlight({ iacReferences: Array.from({ length: 8 }, (_, i) => ref(i)) })}
        onClose={() => {}}
      />,
    );
    expect(screen.queryByRole("button", { name: /Show all/ })).not.toBeInTheDocument();
  });
});

describe("LimitationsNotice", () => {
  it("renders nothing without limitations", () => {
    const { container } = render(<LimitationsNotice limitations={[]} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("lists partial-read reasons in readable words", () => {
    render(<LimitationsNotice limitations={["dependents_truncated", "Context was cut short."]} />);
    const notice = screen.getByRole("status");
    expect(within(notice).getByText("dependents truncated")).toBeInTheDocument();
    expect(within(notice).getByText("Context was cut short.")).toBeInTheDocument();
  });

  it("humanizes underscores even when the reason already contains spaces", () => {
    render(
      <LimitationsNotice
        limitations={["cloud_resources truncated_for prod_us-east-1", "plain reason"]}
      />,
    );
    const notice = screen.getByRole("status");
    expect(
      within(notice).getByText("cloud resources truncated for prod us-east-1"),
    ).toBeInTheDocument();
    expect(within(notice).getByText("plain reason")).toBeInTheDocument();
  });
});
