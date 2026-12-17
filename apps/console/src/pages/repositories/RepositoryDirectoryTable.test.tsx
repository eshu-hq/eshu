import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { RepositoriesDirectoryTab } from "./RepositoriesDirectoryTab";
import { RepositoryDirectoryTable } from "./RepositoryDirectoryTable";
import type { RepoListItem } from "../../api/repoCatalog";

const rows: readonly RepoListItem[] = [
  {
    id: "repository:r1",
    name: "iac-eks-platform",
    repoSlug: "sample/iac-eks-platform",
    remoteUrl: "",
    isDependency: true,
    groupKey: "sample",
    groupSource: "repo_slug_namespace",
    groupTruth: "derived",
    groupKind: "source",
    groupReason: "fixture",
  },
];

describe("RepositoryDirectoryTable", () => {
  it("wraps the repository table in a keyboard-focusable horizontal scroll region and keeps badges nowrap", () => {
    const css = readFileSync(resolve(__dirname, "../repositories.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      const onSelect = vi.fn();
      render(
        <RepositoryDirectoryTable
          activeSelected={null}
          emptyText="No repositories"
          onPage={vi.fn()}
          onSelect={onSelect}
          page={0}
          rows={rows}
        />,
      );

      const region = screen.getByRole("region", { name: "Repository directory table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(region).overflowX).toBe("auto");

      const badge = screen.getByText("dependency");
      expect(getComputedStyle(badge).whiteSpace).toBe("nowrap");

      fireEvent.click(screen.getByText("iac-eks-platform"));
      expect(onSelect).toHaveBeenCalledWith("repository:r1");
    } finally {
      style.remove();
    }
  });

  it("renders RepositoriesDirectoryTab Bento posture strip with studioPrimitives.css import and /dependencies link tile", () => {
    const src = readFileSync(resolve(__dirname, "RepositoriesDirectoryTab.tsx"), "utf8");
    expect(src).toMatch(
      /^import\s+["']\.\.\/\.\.\/components\/studio\/studioPrimitives\.css["'];/m,
    );

    const mixedRows: readonly RepoListItem[] = [
      ...rows,
      {
        id: "repository:r2",
        name: "checkout-service",
        repoSlug: "sample/checkout-service",
        remoteUrl: "",
        isDependency: false,
        groupKey: "sample",
        groupSource: "repo_slug_namespace",
        groupTruth: "derived",
        groupKind: "source",
        groupReason: "fixture",
      },
    ];

    render(
      <MemoryRouter>
        <RepositoriesDirectoryTab
          repositoryCatalog={{
            completeness: "complete",
            kind: "ready",
            repositories: mixedRows,
            warning: "",
          }}
        />
      </MemoryRouter>,
    );

    const posture = screen.getByRole("region", { name: "Repository inventory posture" });
    expect(within(posture).getByText("Repositories")).toBeInTheDocument();
    expect(within(posture).getByText("2")).toBeInTheDocument();
    const depLink = within(posture).getByRole("link", {
      name: /View dependency chains in the Dependencies view/,
    });
    expect(depLink).toHaveAttribute("href", "/dependencies");
    expect(within(depLink).getByText("1")).toBeInTheDocument();
  });
});
