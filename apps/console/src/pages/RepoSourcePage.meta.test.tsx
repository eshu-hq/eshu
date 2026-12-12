import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { vi } from "vitest";

import { RepoSourcePage, sourceSnapshotLabel } from "./RepoSourcePage";
import type { EshuApiClient } from "../api/client";

function makeClient(calls: string[]): EshuApiClient {
  return {
    get: async (path: string) => {
      calls.push(path);
      if (path.includes("/stats")) {
        return {
          data: {
            repository: {
              id: "repository:r_1",
              name: "repository:r_1",
              repo_slug: "acme/widget",
              remote_url: "https://github.com/acme/widget.git",
            },
            languages: ["go"],
            file_count: 142,
          },
          error: null,
          truth: null,
        };
      }
      if (path.includes("/content")) {
        return {
          data: {
            path: "alpha.ts",
            ref: "main",
            encoding: "utf-8",
            content: "export const a = 1;",
            size: 1,
            language: "typescript",
            truncated: false,
          },
          error: null,
          truth: null,
        };
      }
      if (path.includes("/branches")) {
        return { data: { default_branch: "main", branches: [] }, error: null, truth: null };
      }
      return {
        data: {
          ref: "main",
          path: "",
          entries: [
            { name: "alpha.ts", type: "file", path: "alpha.ts", size: 1, language: "typescript" },
            { name: "beta.go", type: "file", path: "beta.go", size: 1, language: "go" },
          ],
        },
        error: null,
        truth: null,
      };
    },
  } as unknown as EshuApiClient;
}

function BackButton(): React.JSX.Element {
  const navigate = useNavigate();
  return (
    <button type="button" onClick={() => void navigate("/repositories/repository%3Ar_1/source")}>
      back-to-tree
    </button>
  );
}

describe("RepoSourcePage meta and files ergonomics", () => {
  it("labels from stats and never calls the repository list endpoint", async () => {
    const calls: string[] = [];
    render(
      <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source"]}>
        <Routes>
          <Route
            path="/repositories/:id/source"
            element={<RepoSourcePage client={makeClient(calls)} />}
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByRole("heading", { name: /widget/ })).toBeInTheDocument();
    expect(calls.some((c) => c.startsWith("/api/v0/repositories?"))).toBe(false);
    expect(calls.filter((c) => c.includes("/stats"))).toHaveLength(1);
    expect(screen.getByRole("link", { name: /remote/i })).toHaveAttribute(
      "href",
      "https://github.com/acme/widget.git",
    );
    expect(screen.getByText("Indexed source snapshot · 142 files across go")).toBeInTheDocument();
    expect(screen.queryByText(/File tree \+ viewer from/)).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Code graph" })).toHaveAttribute("href", "/code-graph");
  });

  it("shows the branch name beside the commit SHA when only one branch exists, and hides the duplicate label when the Ref select renders", async () => {
    const singleBranchClient = {
      get: async (path: string) => {
        if (path.includes("/stats")) {
          return {
            data: { repository: { id: "repository:r_1", name: "widget" } },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/branches")) {
          return {
            data: {
              default_branch: "main",
              branches: [{ name: "main", head_sha: "abcdef123456" }],
            },
            error: null,
            truth: null,
          };
        }
        return { data: { ref: "abcdef123456", path: "", entries: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    const { unmount } = render(
      <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source"]}>
        <Routes>
          <Route
            path="/repositories/:id/source"
            element={<RepoSourcePage client={singleBranchClient} />}
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByText("abcdef1234")).toBeInTheDocument();
    expect(screen.getByText("main")).toBeInTheDocument();
    expect(screen.queryByLabelText("Repository ref")).not.toBeInTheDocument();
    unmount();

    const multiBranchClient = {
      get: async (path: string) => {
        if (path.includes("/stats")) {
          return {
            data: { repository: { id: "repository:r_1", name: "widget" } },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/branches")) {
          return {
            data: {
              default_branch: "main",
              branches: [
                { name: "main", head_sha: "abcdef123456" },
                { name: "release", head_sha: "9876543210ab" },
              ],
            },
            error: null,
            truth: null,
          };
        }
        return { data: { ref: "abcdef123456", path: "", entries: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source"]}>
        <Routes>
          <Route
            path="/repositories/:id/source"
            element={<RepoSourcePage client={multiBranchClient} />}
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByLabelText("Repository ref")).toBeInTheDocument();
    // Only the <option> carries "main" (no duplicate sibling span).
    expect(screen.getAllByText(/^main/)).toHaveLength(1);
  });

  it("falls back to a plain snapshot label when counts are unavailable", async () => {
    expect(sourceSnapshotLabel(null)).toBe("Indexed source snapshot");
    expect(
      sourceSnapshotLabel({ name: "x", repoSlug: "", remoteUrl: "", languages: [], fileCount: 1 }),
    ).toBe("Indexed source snapshot · 1 file");
    expect(
      sourceSnapshotLabel({
        name: "x",
        repoSlug: "",
        remoteUrl: "",
        languages: ["go", "yaml"],
        fileCount: null,
      }),
    ).toBe("Indexed source snapshot · go, yaml");
  });

  it("filters files in directory and marks the opened file row is-sel", async () => {
    const calls: string[] = [];
    render(
      <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source?path=alpha.ts"]}>
        <Routes>
          <Route
            path="/repositories/:id/source"
            element={<RepoSourcePage client={makeClient(calls)} />}
          />
        </Routes>
      </MemoryRouter>,
    );
    const alphaCell = await screen.findByText(
      (_, element) =>
        element?.className === "t-name" && (element.textContent ?? "").includes("alpha.ts"),
    );
    expect(alphaCell.closest("tr")).toHaveClass("is-sel");
    fireEvent.change(screen.getByRole("textbox", { name: "Filter files in directory" }), {
      target: { value: "BETA" },
    });
    await waitFor(() =>
      expect(
        screen.queryByText(
          (_, element) =>
            element?.className === "t-name" && (element.textContent ?? "").includes("alpha.ts"),
        ),
      ).toBeNull(),
    );
    expect(
      screen.getByText(
        (_, element) =>
          element?.className === "t-name" && (element.textContent ?? "").includes("beta.go"),
      ),
    ).toBeInTheDocument();

    fireEvent.change(screen.getByRole("textbox", { name: "Filter files in directory" }), {
      target: { value: "does-not-exist" },
    });
    expect(await screen.findByText(/No files match/i)).toBeInTheDocument();
  });

  it("rejects non-http(s) remote URLs such as javascript: and data:", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/stats")) {
          return {
            data: {
              repository: {
                id: "repository:r_1",
                name: "widget",
                remote_url: "javascript:alert(1)",
              },
              languages: [],
            },
            error: null,
            truth: null,
          };
        }
        if (path.includes("/branches")) {
          return { data: { default_branch: "main", branches: [] }, error: null, truth: null };
        }
        return { data: { ref: "main", path: "", entries: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source"]}>
        <Routes>
          <Route path="/repositories/:id/source" element={<RepoSourcePage client={client} />} />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByRole("heading", { name: /widget/ })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /remote/i })).toBeNull();
  });

  it("clears the viewed file when the path param is removed", async () => {
    const calls: string[] = [];
    render(
      <MemoryRouter initialEntries={["/repositories/repository%3Ar_1/source?path=alpha.ts"]}>
        <Routes>
          <Route
            path="/repositories/:id/source"
            element={
              <>
                <RepoSourcePage client={makeClient(calls)} />
                <BackButton />
              </>
            }
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByText(/export const a/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "back-to-tree" }));
    expect(await screen.findByText("Select a file to view its source.")).toBeInTheDocument();
    expect(screen.queryByText(/export const a/)).toBeNull();
  });

  it("scrolls the highlighted line into view when opening a file", async () => {
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    const calls: string[] = [];
    render(
      <MemoryRouter
        initialEntries={["/repositories/repository%3Ar_1/source?path=alpha.ts&lineStart=1"]}
      >
        <Routes>
          <Route
            path="/repositories/:id/source"
            element={<RepoSourcePage client={makeClient(calls)} />}
          />
        </Routes>
      </MemoryRouter>,
    );
    expect(await screen.findByText(/export const a/)).toBeInTheDocument();
    expect(scroll).toHaveBeenCalledWith({ block: "center" });
  });
});
