import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { RepositoryDetailPanel, safeRemoteUrl } from "./RepositoryDetailPanel";
import type { RepoDetail } from "../../api/repoCatalog";

function detail(overrides: Partial<RepoDetail> = {}): RepoDetail {
  return {
    id: "repository:checkout",
    name: "checkout",
    stats: {
      fileCount: 42,
      entityCount: 100,
      languages: ["go", "typescript"],
      entityTypes: ["function"],
      coverageState: "content_store",
    },
    story: "",
    highlights: [],
    workloads: [],
    platforms: [],
    infraFamilies: [],
    dependencyCount: null,
    remoteUrl: "",
    limitations: [],
    provenance: "live",
    ...overrides,
  };
}

function renderPanel(d: RepoDetail, onOpenService?: (name: string) => void): void {
  render(<RepositoryDetailPanel detail={d} onOpenService={onOpenService} />, {
    wrapper: MemoryRouter,
  });
}

describe("RepositoryDetailPanel", () => {
  it("renders stats, languages, and the three navigation links for a bare detail", () => {
    renderPanel(detail());
    expect(screen.getByText("Files")).toBeInTheDocument();
    expect(screen.getByText("42")).toBeInTheDocument();
    expect(screen.getByText("go")).toBeInTheDocument();
    expect(screen.queryByText("Workloads")).not.toBeInTheDocument();
    expect(screen.queryByText("Platforms & IaC")).not.toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Browse source →" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Acheckout/source",
    );
    expect(screen.getByRole("link", { name: "Dependency chains →" })).toHaveAttribute(
      "href",
      "/dependencies?repo=repository%3Acheckout",
    );
    expect(screen.getByRole("link", { name: "Code graph →" })).toHaveAttribute(
      "href",
      "/code-graph",
    );
    expect(screen.queryByRole("link", { name: /Remote repository/ })).not.toBeInTheDocument();
  });

  it("opens the service drawer from workload chips when onOpenService is wired", () => {
    const onOpenService = vi.fn();
    renderPanel(detail({ workloads: ["checkout-api", "checkout-worker"] }), onOpenService);
    fireEvent.click(screen.getByRole("button", { name: "Open service checkout-worker" }));
    expect(onOpenService).toHaveBeenCalledTimes(1);
    expect(onOpenService).toHaveBeenCalledWith("checkout-worker");
  });

  it("renders workloads as static chips when onOpenService is omitted", () => {
    renderPanel(detail({ workloads: ["checkout-api"] }));
    expect(screen.getByText("checkout-api")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Open service/ })).not.toBeInTheDocument();
  });

  it("shows platform and IaC badges, the story, highlights, and dependency links", () => {
    renderPanel(
      detail({
        story: "checkout is a Go service.",
        platforms: ["eks"],
        infraFamilies: ["terraform"],
        highlights: ["codebase: 42 indexed file(s)"],
        dependencyCount: 1,
      }),
    );
    expect(screen.getByText("Platforms & IaC")).toBeInTheDocument();
    expect(screen.getByText("eks")).toHaveClass("badge-teal");
    expect(screen.getByText("terraform")).toHaveClass("badge-violet");
    expect(screen.getByText("checkout is a Go service.")).toBeInTheDocument();
    expect(screen.getByText("codebase: 42 indexed file(s)")).toBeInTheDocument();
    expect(screen.getByText("1 dependency link")).toBeInTheDocument();
  });

  it("announces a partial read when limitations exist", () => {
    renderPanel(
      detail({
        limitations: [
          "repository story unavailable: story unavailable",
          "workload_surface_unknown",
        ],
      }),
    );
    const notice = screen.getByRole("status");
    expect(within(notice).getByText("Partial read")).toBeInTheDocument();
    expect(within(notice).getByText("workload_surface_unknown")).toBeInTheDocument();
  });

  it("links the remote only when it is a real http(s) URL", () => {
    const { unmount } = render(
      <RepositoryDetailPanel detail={detail({ remoteUrl: "https://github.com/acme/checkout" })} />,
      { wrapper: MemoryRouter },
    );
    const link = screen.getByRole("link", { name: /Remote repository/ });
    expect(link).toHaveAttribute("href", "https://github.com/acme/checkout");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    unmount();

    renderPanel(detail({ remoteUrl: "javascript:alert(1)" }));
    expect(screen.queryByRole("link", { name: /Remote repository/ })).not.toBeInTheDocument();
  });
});

describe("safeRemoteUrl", () => {
  it("accepts http and https only", () => {
    expect(safeRemoteUrl("http://example.test/a")).toBe("http://example.test/a");
    expect(safeRemoteUrl("https://example.test/a")).toBe("https://example.test/a");
    expect(safeRemoteUrl("javascript:alert(1)")).toBeNull();
    expect(safeRemoteUrl("data:text/html,x")).toBeNull();
    expect(safeRemoteUrl("git@github.com:acme/checkout.git")).toBeNull();
    expect(safeRemoteUrl("ssh://git@github.com/acme/checkout.git")).toBeNull();
    expect(safeRemoteUrl("")).toBeNull();
    expect(safeRemoteUrl("not a url")).toBeNull();
  });
});
