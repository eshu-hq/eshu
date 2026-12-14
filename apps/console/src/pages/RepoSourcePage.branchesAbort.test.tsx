// RepoSourcePage.branchesAbort.test.tsx
// Branches stay a bounded full-traversal selector (#12804 arbiter Amendment 1):
// switching repositories mid-traversal must abort the old traversal's request
// and never render the old repository's branches, even when its late page
// answers after the switch.
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";

import { RepoSourcePage } from "./RepoSourcePage";
import type { EshuApiClient } from "../api/client";

function SwitchRepo(): React.JSX.Element {
  const navigate = useNavigate();
  return (
    <button
      type="button"
      onClick={() => {
        void navigate("/repositories/repository%3Ab/source");
      }}
    >
      switch repo
    </button>
  );
}

function branchPage(names: readonly string[], nextCursor: string) {
  return {
    data: {
      default_branch: names[0] ?? "",
      branches: names.map((name, index) => ({
        name,
        kind: "branch",
        head_sha: `${index}abc123def456`,
        is_default: index === 0,
      })),
      truncated: nextCursor !== "",
      ...(nextCursor !== "" ? { next_cursor: nextCursor } : {}),
    },
    error: null,
    truth: null,
  };
}

describe("RepoSourcePage branch traversal on repository switch", () => {
  it("aborts the old traversal and never shows its branches", async () => {
    let resolveLatePage: ((value: unknown) => void) | null = null;
    let latePageSignal: AbortSignal | undefined;
    const client = {
      get: (path: string, init?: { readonly signal?: AbortSignal }) => {
        if (path.startsWith("/api/v0/repositories/repository%3Aa/branches")) {
          if (!path.includes("cursor=")) {
            return Promise.resolve(branchPage(["a-main"], "a-cursor-2"));
          }
          latePageSignal = init?.signal;
          return new Promise((resolve) => {
            resolveLatePage = resolve;
          });
        }
        if (path.startsWith("/api/v0/repositories/repository%3Ab/branches")) {
          return Promise.resolve(branchPage(["b-main", "b-dev"], ""));
        }
        return Promise.resolve({
          data: { path: "", entries: [] },
          error: null,
          truth: null,
        });
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/repositories/repository%3Aa/source"]}>
        <SwitchRepo />
        <Routes>
          <Route path="/repositories/:id/source" element={<RepoSourcePage client={client} />} />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() => expect(resolveLatePage).not.toBeNull());
    expect(latePageSignal?.aborted).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "switch repo" }));
    await waitFor(() => expect(latePageSignal?.aborted).toBe(true));
    expect(await screen.findByRole("option", { name: /b-main/ })).toBeInTheDocument();

    // The aborted traversal answers anyway: its rows must never render.
    await act(async () => resolveLatePage?.(branchPage(["a-late", "a-other"], "")));
    expect(screen.queryByRole("option", { name: /a-main|a-late/ })).not.toBeInTheDocument();
    expect(screen.getByRole("option", { name: /b-main/ })).toBeInTheDocument();
  });
});
