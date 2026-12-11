import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { hasStructuredConflict, RepoSourceConflictNotice } from "./RepoSourceConflictNotice";
import type { RepoSourceConflict } from "../../api/repoSourceConflict";

function conflict(overrides: Partial<RepoSourceConflict>): RepoSourceConflict {
  return {
    kind: "ref_not_indexed",
    message: "selected ref is not indexed",
    requestedRef: "main",
    requestedRefHeadSha: "def456abc1239999",
    indexedRef: "abc123def4560000",
    selector: "",
    candidates: [],
    ...overrides,
  };
}

function renderNotice(value: RepoSourceConflict, selectedRef = "main"): () => void {
  const onShow = vi.fn<() => void>();
  render(
    <MemoryRouter>
      <RepoSourceConflictNotice
        conflict={value}
        selectedRef={selectedRef}
        onShowIndexedSnapshot={onShow}
      />
    </MemoryRouter>,
  );
  return onShow;
}

describe("RepoSourceConflictNotice", () => {
  it("names the requested ref, its head, and the indexed snapshot, and recovers on click", () => {
    const onShow = renderNotice(conflict({}));

    expect(screen.getByRole("status", { name: "Ref not indexed" })).toBeInTheDocument();
    expect(screen.getByTestId("conflict-requested-ref")).toHaveTextContent("main · def456abc1");
    expect(screen.getByTestId("conflict-indexed-ref")).toHaveTextContent("abc123def4");

    fireEvent.click(screen.getByRole("button", { name: "Show indexed snapshot abc123def4 →" }));
    expect(onShow).toHaveBeenCalledTimes(1);
  });

  it("says the indexed snapshot is unavailable instead of inventing a commit", () => {
    renderNotice(conflict({ indexedRef: "" }));

    expect(screen.getByTestId("conflict-indexed-ref")).toHaveTextContent("unavailable");
    expect(screen.getByRole("button", { name: "Show indexed snapshot →" })).toBeInTheDocument();
  });

  it("falls back to the selected ref when the API did not echo the requested ref", () => {
    renderNotice(conflict({ requestedRef: "", requestedRefHeadSha: "" }), "release");

    expect(screen.getByTestId("conflict-requested-ref")).toHaveTextContent("release");
    expect(screen.getByTestId("conflict-requested-ref")).not.toHaveTextContent("·");
  });

  it("explains unverifiable ref metadata without claiming the ref is unindexed", () => {
    renderNotice(conflict({ kind: "ref_metadata_unavailable", requestedRefHeadSha: "" }));

    expect(screen.getByRole("status", { name: "Ref cannot be verified" })).toBeInTheDocument();
    expect(screen.getByText(/no branch metadata/)).toBeInTheDocument();
    expect(screen.queryByText(/is not indexed yet/)).toBeNull();
  });

  it("lists ambiguous candidates and offers no ref recovery", () => {
    const onShow = renderNotice(
      conflict({
        kind: "ambiguous_repository_selector",
        requestedRef: "",
        indexedRef: "",
        selector: "shared",
        candidates: [
          { repoId: "repository:r_a", repoName: "shared-api" },
          { repoId: "repository:r_b", repoName: "" },
        ],
      }),
    );

    expect(screen.getByRole("status", { name: "Ambiguous repository" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "shared-api · repository:r_a" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_a/source",
    );
    expect(screen.getByRole("link", { name: "repository:r_b" })).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
    expect(onShow).not.toHaveBeenCalled();
  });

  it("states the ambiguity without a list when the API sent no candidates", () => {
    renderNotice(conflict({ kind: "ambiguous_repository_selector", selector: "", candidates: [] }));

    expect(screen.getByText("This selector matches more than one repository.")).toBeInTheDocument();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("keeps the generic recovery for an unrecognized 409, only when a ref is selected", () => {
    const onShow = renderNotice(conflict({ kind: "unknown" }));

    expect(screen.queryByRole("status")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /Load currently indexed snapshot/ }));
    expect(onShow).toHaveBeenCalledTimes(1);
  });

  it("offers no recovery for an unrecognized 409 when no ref is selected", () => {
    renderNotice(conflict({ kind: "unknown" }), "");

    expect(screen.queryByRole("button")).toBeNull();
  });

  it("reports only recognized conflict kinds as structured", () => {
    expect(hasStructuredConflict(null)).toBe(false);
    expect(hasStructuredConflict(conflict({ kind: "unknown" }))).toBe(false);
    expect(hasStructuredConflict(conflict({}))).toBe(true);
    expect(hasStructuredConflict(conflict({ kind: "ambiguous_repository_selector" }))).toBe(true);
  });
});
