import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, useNavigate } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { ContentSearchPage } from "./ContentSearchPage";
import type { EshuApiClient } from "../api/client";
import {
  loadingRepositoryCatalog,
  readyRepositoryCatalog,
  type RepositoryCatalogState,
} from "../repositoryCatalogLifecycle";

const repository = {
  id: "repo-a",
  name: "Alpha",
  repoSlug: "alpha",
  remoteUrl: "",
  isDependency: false,
  groupKey: "",
  groupSource: "",
  groupTruth: "",
  groupKind: "",
  groupReason: "",
};

function NavigateToFreshSearch(): React.JSX.Element {
  const navigate = useNavigate();
  return (
    <button
      type="button"
      onClick={() => {
        void navigate("/content-search", { state: { query: "fresh" } });
      }}
    >
      Open another search
    </button>
  );
}

function answer(data: Record<string, unknown>, level = "partial") {
  return { data, truth: { level }, error: null };
}

function partial(progressed = true) {
  return {
    results: [
      {
        repo_id: "repo-a",
        relative_path: "a.go",
        content: "matching source",
        line_count: 4,
        language: "go",
      },
    ],
    count: 1,
    limit: 50,
    offset: 0,
    truncated: true,
    documents_not_searched: 90,
    partial: {
      reason: "candidate_budget_exceeded",
      rows_scanned_in_order: 10,
      rows_matched: 1,
      cursor: { repo_id: "repo-a", relative_path: "a.go" },
      budget_ms: 800,
      elapsed_ms: 780,
      overrun_ms: 0,
      progressed,
      hint: "add repo_id to scope the search",
    },
  };
}

function renderPage(post: ReturnType<typeof vi.fn>) {
  const client = { post } as unknown as EshuApiClient;
  return render(
    <MemoryRouter>
      <ContentSearchPage client={client} />
    </MemoryRouter>,
  );
}

describe("ContentSearchPage", () => {
  it("discloses the first and resumed pass separately and keeps the ordered prefix", async () => {
    const post = vi
      .fn()
      .mockResolvedValueOnce(answer(partial()))
      .mockResolvedValueOnce(
        answer(
          {
            results: [
              {
                repo_id: "repo-b",
                relative_path: "b.go",
                content: "another match",
                line_count: 2,
              },
            ],
            count: 1,
            limit: 49,
            offset: 0,
            truncated: false,
            documents_not_searched: 0,
          },
          "derived",
        ),
      );
    renderPage(post);
    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "token" } });
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));
    expect(await screen.findByText(/scanned 10 indexed files of 100/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Resume search" }));
    expect(await screen.findByText(/Exact page/)).toBeInTheDocument();
    expect(screen.getByText("a.go")).toBeInTheDocument();
    expect(screen.getByText("b.go")).toBeInTheDocument();
    expect(post).toHaveBeenLastCalledWith("/api/v0/content/files/search", {
      query: "token",
      limit: 49,
      offset: 0,
      cursor: { repo_id: "repo-a", relative_path: "a.go" },
    });
  });

  it("does not offer an unchanged resume when no cursor progress was made", async () => {
    const post = vi.fn().mockResolvedValue(answer(partial(false)));
    renderPage(post);
    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "token" } });
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));
    expect(await screen.findByText(/This pass made no progress/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Resume search" })).not.toBeInTheDocument();
  });

  it("clears stale results when the query changes during an in-flight search", async () => {
    let resolve: ((value: unknown) => void) | undefined;
    const post = vi.fn().mockImplementation(
      () =>
        new Promise((done) => {
          resolve = done;
        }),
    );
    renderPage(post);
    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "first" } });
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));
    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "second" } });
    await act(async () => {
      resolve?.(answer(partial()));
    });
    expect(screen.queryByText("a.go")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Resume search" })).not.toBeInTheDocument();
  });

  it("keeps an exact scoped page when the repository catalog finishes loading", async () => {
    const post = vi.fn().mockResolvedValue(
      answer(
        {
          results: [
            {
              repo_id: "repo-a",
              relative_path: "a.go",
              content: "match",
              line_count: 1,
            },
          ],
          count: 1,
          limit: 50,
          offset: 0,
          truncated: true,
        },
        "derived",
      ),
    );
    const client = { post } as unknown as EshuApiClient;
    const entry = { pathname: "/content-search", state: { query: "seed", repoId: "repo-a" } };
    const page = (catalog: RepositoryCatalogState) => (
      <MemoryRouter initialEntries={[entry]}>
        <ContentSearchPage client={client} repositoryCatalog={catalog} />
      </MemoryRouter>
    );
    const view = render(page(loadingRepositoryCatalog));
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));
    expect(await screen.findByText(/Exact page/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeInTheDocument();
    view.rerender(page(readyRepositoryCatalog([repository])));
    expect(screen.getByText("a.go")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeInTheDocument();
    expect(screen.getByLabelText("Content pattern")).toHaveValue("seed");
  });

  it("clears the old result when navigation supplies a new search state", async () => {
    const post = vi.fn().mockResolvedValue(
      answer(
        {
          results: [{ repo_id: "repo-a", relative_path: "a.go", content: "match", line_count: 1 }],
          count: 1,
          limit: 50,
          offset: 0,
          truncated: false,
        },
        "derived",
      ),
    );
    const client = { post } as unknown as EshuApiClient;
    render(
      <MemoryRouter initialEntries={[{ pathname: "/content-search", state: { query: "seed" } }]}>
        <NavigateToFreshSearch />
        <ContentSearchPage client={client} />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));
    expect(await screen.findByText("a.go")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Open another search" }));
    expect(screen.getByLabelText("Content pattern")).toHaveValue("fresh");
    expect(screen.queryByText("a.go")).not.toBeInTheDocument();
  });

  it("resolves a pending repository name without replacing a user-edited query", async () => {
    const client = { post: vi.fn() } as unknown as EshuApiClient;
    const entry = { pathname: "/content-search", state: { query: "seed", repoName: "Alpha" } };
    const page = (catalog: RepositoryCatalogState) => (
      <MemoryRouter initialEntries={[entry]}>
        <ContentSearchPage client={client} repositoryCatalog={catalog} />
      </MemoryRouter>
    );
    const view = render(page(loadingRepositoryCatalog));
    expect(screen.getByRole("button", { name: "Fresh search" })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "edited" } });
    view.rerender(page(readyRepositoryCatalog([repository])));
    await waitFor(() => expect(screen.getByLabelText("Repository")).toHaveValue("repo-a"));
    expect(screen.getByLabelText("Content pattern")).toHaveValue("edited");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Fresh search" })).toBeEnabled();
  });

  it("labels truth-partial without cursor metadata as incomplete", async () => {
    const post = vi.fn().mockResolvedValue(
      answer({
        results: [],
        count: 0,
        limit: 50,
        offset: 0,
        truncated: true,
        documents_not_searched: -1,
      }),
    );
    renderPage(post);
    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "token" } });
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));
    await waitFor(() =>
      expect(screen.getByText(/No resume cursor was returned/)).toBeInTheDocument(),
    );
    expect(screen.queryByRole("button", { name: "Resume search" })).not.toBeInTheDocument();
  });

  it("displays repository name alongside canonical ID and supports quick pattern chips and client swaps", async () => {
    const postA = vi.fn().mockResolvedValue(
      answer(
        {
          results: [
            {
              repo_id: "repo-a",
              relative_path: "Dockerfile",
              content: "FROM golang:1.25",
              line_count: 10,
              language: "dockerfile",
            },
          ],
          count: 1,
          limit: 50,
          offset: 0,
          truncated: false,
        },
        "derived",
      ),
    );
    const clientA = { post: postA } as unknown as EshuApiClient;
    const clientB = { post: vi.fn() } as unknown as EshuApiClient;
    const catalog = readyRepositoryCatalog([repository]);

    const view = render(
      <MemoryRouter>
        <ContentSearchPage client={clientA} repositoryCatalog={catalog} />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Dockerfile" }));
    expect(screen.getByLabelText("Content pattern")).toHaveValue("Dockerfile");
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));

    expect(await screen.findByText("Alpha (repo-a)")).toBeInTheDocument();

    // Swapping client clears prior client's results and does not resurrect them on swap back.
    view.rerender(
      <MemoryRouter>
        <ContentSearchPage client={clientB} repositoryCatalog={catalog} />
      </MemoryRouter>,
    );
    expect(screen.queryByText("Alpha (repo-a)")).not.toBeInTheDocument();

    view.rerender(
      <MemoryRouter>
        <ContentSearchPage client={clientA} repositoryCatalog={catalog} />
      </MemoryRouter>,
    );
    expect(screen.queryByText("Alpha (repo-a)")).not.toBeInTheDocument();
  });

  it("drops an in-flight search from an old client when swapping away and back", async () => {
    let resolveInFlight: ((value: unknown) => void) | undefined;
    const postA = vi.fn().mockImplementation(
      () =>
        new Promise((done) => {
          resolveInFlight = done;
        }),
    );
    const clientA = { post: postA } as unknown as EshuApiClient;
    const clientB = { post: vi.fn() } as unknown as EshuApiClient;
    const catalog = readyRepositoryCatalog([repository]);

    const view = render(
      <MemoryRouter>
        <ContentSearchPage client={clientA} repositoryCatalog={catalog} />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "token" } });
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));

    // Swap A -> B -> A while A's request is still in flight.
    view.rerender(
      <MemoryRouter>
        <ContentSearchPage client={clientB} repositoryCatalog={catalog} />
      </MemoryRouter>,
    );
    view.rerender(
      <MemoryRouter>
        <ContentSearchPage client={clientA} repositoryCatalog={catalog} />
      </MemoryRouter>,
    );

    await act(async () => {
      resolveInFlight?.(answer(partial()));
    });
    expect(screen.queryByText("a.go")).not.toBeInTheDocument();
  });

  it("omits the snippet block when a matched file returns empty content", async () => {
    const post = vi.fn().mockResolvedValue(
      answer(
        {
          results: [
            {
              repo_id: "repo-a",
              relative_path: ".dockerignore",
              content: "",
              line_count: 58,
              language: "raw_text",
            },
          ],
          count: 1,
          limit: 50,
          offset: 0,
          truncated: false,
        },
        "derived",
      ),
    );
    renderPage(post);
    fireEvent.change(screen.getByLabelText("Content pattern"), { target: { value: "Dockerfile" } });
    fireEvent.click(screen.getByRole("button", { name: "Fresh search" }));
    expect(await screen.findByText(".dockerignore")).toBeInTheDocument();
    expect(document.querySelector(".content-search-snippet")).toBeNull();
  });
});
