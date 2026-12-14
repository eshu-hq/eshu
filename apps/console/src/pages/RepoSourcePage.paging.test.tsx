// Tree pagination for the source browser (#12804): one bounded page per view,
// two-hop Previous/Next over the visited-cursor history, stale rows cleared on
// a failed page, and a cursor-preserving Retry.
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { RepoSourcePage } from "./RepoSourcePage";
import type { EshuApiClient } from "../api/client";

const PAGES: Readonly<Record<string, { readonly file: string; readonly next?: string }>> = {
  "": { file: "page-one.go", next: "cursor-2" },
  "cursor-2": { file: "page-two.go", next: "cursor-3" },
  "cursor-3": { file: "page-three.go" },
};

function pagedTreeClient(failCursors: Set<string>): EshuApiClient & { treeCalls: string[] } {
  const treeCalls: string[] = [];
  const client = {
    treeCalls,
    get: async (path: string) => {
      if (!path.includes("/tree")) {
        return { data: {}, error: null, truth: null };
      }
      treeCalls.push(path);
      const url = new URL(path, "http://console.test");
      const cursor = url.searchParams.get("cursor") ?? "";
      if (failCursors.has(cursor)) {
        failCursors.delete(cursor);
        throw new Error("tree read timed out");
      }
      if (url.searchParams.get("path") === "pkg") {
        return {
          data: {
            ref: "abc123",
            path: "pkg",
            truncated: false,
            entries: [{ name: "inner.go", type: "file", path: "pkg/inner.go", size: 1 }],
          },
          error: null,
          truth: null,
        };
      }
      const page = PAGES[cursor] ?? { file: "unknown.go" };
      return {
        data: {
          ref: "abc123",
          path: "",
          truncated: page.next !== undefined,
          next_cursor: page.next,
          entries: [
            { name: page.file, type: "file", path: page.file, size: 1 },
            ...(cursor === "cursor-2"
              ? [{ name: "pkg", type: "dir", path: "pkg", child_count: 1 }]
              : []),
          ],
        },
        error: null,
        truth: null,
      };
    },
  };
  return client as unknown as EshuApiClient & { treeCalls: string[] };
}

function renderSource(client: EshuApiClient): void {
  render(
    <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source"]}>
      <Routes>
        <Route path="/repositories/:id/source" element={<RepoSourcePage client={client} />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("RepoSourcePage tree paging", () => {
  it("pages two hops forward and back with the server cursor, one page per read", async () => {
    const client = pagedTreeClient(new Set());
    renderSource(client);

    expect(await screen.findByText(/page-one\.go/)).toBeInTheDocument();
    const pager = screen.getByLabelText("Tree pagination");
    fireEvent.click(within(pager).getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/page-two\.go/)).toBeInTheDocument();
    expect(screen.queryByText(/page-one\.go/)).not.toBeInTheDocument();

    fireEvent.click(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Next" }),
    );
    expect(await screen.findByText(/page-three\.go/)).toBeInTheDocument();
    expect(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Next" }),
    ).toBeDisabled();

    fireEvent.click(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Previous" }),
    );
    expect(await screen.findByText(/page-two\.go/)).toBeInTheDocument();
    fireEvent.click(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Previous" }),
    );
    expect(await screen.findByText(/page-one\.go/)).toBeInTheDocument();

    expect(client.treeCalls).toEqual([
      "/api/v0/repositories/repository%3Ar_1/tree?limit=1000",
      "/api/v0/repositories/repository%3Ar_1/tree?limit=1000&cursor=cursor-2",
      "/api/v0/repositories/repository%3Ar_1/tree?limit=1000&cursor=cursor-3",
      "/api/v0/repositories/repository%3Ar_1/tree?limit=1000&cursor=cursor-2",
      "/api/v0/repositories/repository%3Ar_1/tree?limit=1000",
    ]);
  });

  it("clears stale rows when a page fails and Retry re-reads the same cursor", async () => {
    const client = pagedTreeClient(new Set(["cursor-2"]));
    renderSource(client);

    expect(await screen.findByText(/page-one\.go/)).toBeInTheDocument();
    fireEvent.click(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Next" }),
    );

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Failed to load tree: tree read timed out");
    expect(screen.queryByText(/page-one\.go/)).not.toBeInTheDocument();

    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText(/page-two\.go/)).toBeInTheDocument();
    await waitFor(() =>
      expect(client.treeCalls.at(-1)).toBe(
        "/api/v0/repositories/repository%3Ar_1/tree?limit=1000&cursor=cursor-2",
      ),
    );
  });

  it("keeps Previous reachable when a page past the first fails", async () => {
    const client = pagedTreeClient(new Set(["cursor-3"]));
    renderSource(client);

    expect(await screen.findByText(/page-one\.go/)).toBeInTheDocument();
    fireEvent.click(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Next" }),
    );
    expect(await screen.findByText(/page-two\.go/)).toBeInTheDocument();
    fireEvent.click(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Next" }),
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Failed to load tree: tree read timed out",
    );
    const pager = screen.getByLabelText("Tree pagination");
    expect(within(pager).getByRole("button", { name: "Next" })).toBeDisabled();
    const previous = within(pager).getByRole("button", { name: "Previous" });
    await waitFor(() => expect(previous).toBeEnabled());

    fireEvent.click(previous);
    expect(await screen.findByText(/page-two\.go/)).toBeInTheDocument();
    expect(client.treeCalls.at(-1)).toBe(
      "/api/v0/repositories/repository%3Ar_1/tree?limit=1000&cursor=cursor-2",
    );
  });

  it("resets the cursor history when the directory changes", async () => {
    const client = pagedTreeClient(new Set());
    renderSource(client);
    expect(await screen.findByText(/page-one\.go/)).toBeInTheDocument();
    fireEvent.click(
      within(screen.getByLabelText("Tree pagination")).getByRole("button", { name: "Next" }),
    );
    expect(await screen.findByText(/page-two\.go/)).toBeInTheDocument();

    fireEvent.click(screen.getByText(/^📁 pkg/));
    expect(await screen.findByText(/inner\.go/)).toBeInTheDocument();
    expect(screen.queryByLabelText("Tree pagination")).not.toBeInTheDocument();
    expect(client.treeCalls.at(-1)).toBe(
      "/api/v0/repositories/repository%3Ar_1/tree?path=pkg&limit=1000",
    );
  });
});
