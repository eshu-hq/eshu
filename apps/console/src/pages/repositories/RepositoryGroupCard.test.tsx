import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";

import { RepositoryGroupCard } from "./RepositoryGroupCard";
import type { RepoGroup } from "./repositoryGrouping";
import type { RepoListItem } from "../../api/repoCatalog";

function item(index: number, isDependency = false): RepoListItem {
  return {
    id: `repository:repo-${index}`,
    name: `repo-${index}`,
    repoSlug: `org/repo-${index}`,
    remoteUrl: "",
    isDependency,
    groupKey: "Platform",
    groupSource: "repo_slug_namespace",
    groupTruth: "derived",
    groupKind: "source",
    groupReason: "derived from repository slug namespace",
  };
}

function group(count: number): RepoGroup {
  return {
    key: "Platform",
    source: "dependency_cluster",
    truth: "derived",
    kind: "source",
    reason: "derived from repository slug namespace",
    repositories: Array.from({ length: count }, (_, i) => item(i, i % 2 === 1)),
  };
}

function renderCard(count: number): void {
  render(<RepositoryGroupCard group={group(count)} accent="var(--teal)" />, {
    wrapper: MemoryRouter,
  });
}

describe("RepositoryGroupCard", () => {
  it("shows every repository and no toggle for a group of exactly 8", () => {
    renderCard(8);
    expect(screen.getAllByRole("link")).toHaveLength(8);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("collapses a 9+ group to 8 chips and expands to every repository", () => {
    renderCard(11);
    expect(screen.getAllByRole("link")).toHaveLength(8);
    expect(screen.queryByText("repo-10")).not.toBeInTheDocument();

    const toggle = screen.getByRole("button", { name: "Show all (11)" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);

    expect(screen.getAllByRole("link")).toHaveLength(11);
    expect(screen.getByText("repo-10")).toBeInTheDocument();
    const collapse = screen.getByRole("button", { name: "Show fewer" });
    expect(collapse).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(collapse);
    expect(screen.getAllByRole("link")).toHaveLength(8);
    expect(screen.getByRole("button", { name: "Show all (11)" })).toBeInTheDocument();
  });

  it("shows a platform or role subtitle on each tile when present", () => {
    const withMeta: RepoGroup = {
      key: "Services & Workers",
      source: "repository_role",
      truth: "derived",
      kind: "role",
      reason: "Grouped by role",
      repositories: [
        { ...item(0), role: "service", platforms: ["eks"] },
        { ...item(1), role: "iac" },
      ],
    };
    render(<RepositoryGroupCard group={withMeta} accent="var(--teal)" />, {
      wrapper: MemoryRouter,
    });
    expect(screen.getByText("EKS")).toBeInTheDocument();
    expect(screen.getByText("iac")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /repo-0/ })).toHaveAttribute(
      "href",
      "/repositories/repository%3Arepo-0/source",
    );
  });

  it("humanizes the evidence note and keeps the raw reason in the title", () => {
    renderCard(2);
    const note = screen.getByText("derived · dependency cluster");
    expect(note).toHaveAttribute("title", "derived from repository slug namespace");
  });
});
