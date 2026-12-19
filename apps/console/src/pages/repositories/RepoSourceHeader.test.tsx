import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { RepoSourceHeader, sourceSnapshotLabel } from "./RepoSourceHeader";

describe("RepoSourceHeader", () => {
  it("renders studio header, indexed badge, safe remote link, and snapshot label", () => {
    render(
      <MemoryRouter>
        <RepoSourceHeader
          repositoryLabel="widget-service"
          meta={{
            name: "widget-service",
            repoSlug: "acme/widget-service",
            remoteUrl: "https://github.com/acme/widget-service",
            fileCount: 12,
            languages: ["go", "ts"],
          }}
          branches={{
            defaultBranch: "main",
            complete: true,
            branches: [{ name: "main", headSha: "abcdef123456", lastIndexedAt: null }],
          }}
          branchesErr=""
          treeRef="abcdef123456"
          treeConflict={null}
          selectedRef=""
          onSelectRef={vi.fn()}
        />
      </MemoryRouter>,
    );

    expect(screen.getByText("CODE · SOURCE")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "widget-service · source" })).toBeInTheDocument();
    expect(screen.getByText("Indexed")).toBeInTheDocument();
    expect(screen.getByText("abcdef1234")).toBeInTheDocument();
    expect(
      screen.getByText("Indexed source snapshot · 12 files across go, ts"),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open remote ↗" })).toHaveAttribute(
      "href",
      "https://github.com/acme/widget-service",
    );
  });

  it("shows Ref mismatch badge on conflict and hides unsafe remote URLs", () => {
    render(
      <MemoryRouter>
        <RepoSourceHeader
          repositoryLabel="widget-service"
          meta={{
            name: "widget-service",
            repoSlug: "widget-service",
            remoteUrl: "javascript:alert(1)",
            fileCount: null,
            languages: [],
          }}
          branches={{
            defaultBranch: "main",
            complete: true,
            branches: [{ name: "feature", headSha: "999999999999", lastIndexedAt: null }],
          }}
          branchesErr=""
          treeRef=""
          treeConflict={{
            kind: "ref_not_indexed",
            requestedRef: "feature",
            requestedRefHeadSha: "999999999999",
            indexedRef: "111122223333",
            selector: "ref",
            candidates: [],
            message: "Ref not indexed",
          }}
          selectedRef="feature"
          onSelectRef={vi.fn()}
        />
      </MemoryRouter>,
    );

    expect(screen.getByText("Ref mismatch")).toBeInTheDocument();
    expect(screen.getByText("1111222233")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Open remote/i })).not.toBeInTheDocument();
    expect(sourceSnapshotLabel(null)).toBe("Indexed source snapshot");
  });
});
