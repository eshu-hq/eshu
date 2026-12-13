// RepoSourcePage.refConflict.test.tsx
// Structured 409 handling for the repository source browser (#12492): a ref
// the content store has not indexed is disclosed with the requested and
// indexed refs and recovered in one click, and an ambiguous repository
// selector is told apart from it. Split out of RepoSourcePage.test.tsx to keep
// that file under the 500-line cap.
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import { RepoSourcePage } from "./RepoSourcePage";
import { EshuApiHttpError, type EshuApiClient } from "../api/client";

const requestedHead = "def456abc1239999";
const indexedHead = "abc123def4560000";

function refNotIndexed(): EshuApiHttpError {
  return new EshuApiHttpError(409, {
    code: "ref_not_indexed",
    message: "selected ref is not indexed",
    details: {
      requested_ref: "main",
      requested_ref_head_sha: requestedHead,
      indexed_ref: indexedHead,
    },
  });
}

// reindexingClient models a repository whose default branch head moved ahead
// of the indexed snapshot: reads that select ref=main conflict, reads without
// a ref serve the indexed snapshot.
function reindexingClient(calls: string[] = []): EshuApiClient {
  return {
    get: async (path: string) => {
      calls.push(path);
      if (path.includes("/branches")) {
        return {
          data: {
            default_branch: "main",
            branches: [
              { name: "main", kind: "branch", head_sha: requestedHead, is_default: true },
              { name: "release", kind: "branch", head_sha: "0000release", is_default: false },
            ],
            truncated: false,
          },
          error: null,
          truth: null,
        };
      }
      if (path.includes("ref=main")) throw refNotIndexed();
      if (path.includes("/content?")) {
        return {
          data: {
            path: "README.md",
            ref: indexedHead,
            encoding: "utf-8",
            content: "indexed readme body",
            size: 19,
            language: "markdown",
            truncated: false,
          },
          error: null,
          truth: null,
        };
      }
      if (path.includes("/tree")) {
        return {
          data: {
            ref: indexedHead,
            path: "",
            entries: [{ name: "README.md", type: "file", path: "README.md", size: 5 }],
          },
          error: null,
          truth: null,
        };
      }
      return { data: { languages: [] }, error: null, truth: null };
    },
  } as unknown as EshuApiClient;
}

function renderSource(client: EshuApiClient, entry: string): void {
  render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route
          path="/repositories/:id/source"
          element={
            <>
              <RepoSourcePage client={client} />
              <LocationProbe />
            </>
          }
        />
      </Routes>
    </MemoryRouter>,
  );
}

describe("RepoSourcePage ref conflicts", () => {
  it("discloses the requested and indexed refs and recovers the tree in one click", async () => {
    renderSource(reindexingClient(), "/repositories/repository%3Ar_1/source?ref=main");

    const notice = await screen.findByRole("status", { name: "Ref not indexed" });
    expect(within(notice).getByText(/is not indexed yet/)).toBeInTheDocument();
    expect(within(notice).getByTestId("conflict-requested-ref")).toHaveTextContent("main");
    expect(within(notice).getByTestId("conflict-requested-ref")).toHaveTextContent("def456abc1");
    expect(within(notice).getByTestId("conflict-indexed-ref")).toHaveTextContent("abc123def4");
    // The header must not label the requested, unindexed head as the indexed ref.
    const header = screen.getByText("Indexed ref").parentElement;
    if (!header) throw new Error("missing indexed-ref header");
    expect(within(header).getByText("abc123def4")).toBeInTheDocument();
    expect(within(header).queryByText("def456abc1")).toBeNull();
    // The raw transport error is replaced by the disclosure, never shown beside it.
    expect(screen.queryByText(/Failed to load tree/)).not.toBeInTheDocument();
    expect(screen.queryByText(/HTTP 409/)).not.toBeInTheDocument();

    fireEvent.click(within(notice).getByRole("button", { name: /Show indexed snapshot/ }));

    expect(
      await screen.findByText(
        (_, element) =>
          element?.className === "t-name" && (element.textContent ?? "").includes("README.md"),
      ),
    ).toBeInTheDocument();
    expect(screen.getByTestId("source-location")).toHaveTextContent(
      "/repositories/repository%3Ar_1/source",
    );
    expect(screen.getByTestId("source-location")).not.toHaveTextContent("ref=");
    expect(screen.queryByRole("status", { name: "Ref not indexed" })).not.toBeInTheDocument();
  });

  it("recovers the file viewer too, keeping the open file", async () => {
    const calls: string[] = [];
    renderSource(
      reindexingClient(calls),
      "/repositories/repository%3Ar_1/source?path=README.md&ref=main",
    );

    await waitFor(() =>
      expect(screen.getAllByRole("status", { name: "Ref not indexed" })).toHaveLength(2),
    );
    expect(screen.queryByText("File content unavailable from this source.")).toBeNull();

    const [first] = screen.getAllByRole("button", { name: /Show indexed snapshot/ });
    if (!first) throw new Error("missing recovery button");
    fireEvent.click(first);

    expect(await screen.findByText(/indexed readme body/)).toBeInTheDocument();
    expect(screen.getByTestId("source-location")).toHaveTextContent(
      "/repositories/repository%3Ar_1/source?path=README.md",
    );
    expect(screen.getByTestId("source-location")).not.toHaveTextContent("ref=");
    expect(calls).toContain("/api/v0/repositories/repository%3Ar_1/content?path=README.md");
    expect(screen.queryByRole("status", { name: "Ref not indexed" })).not.toBeInTheDocument();
  });

  it("serves the default read without a notice while the branch head is ahead", async () => {
    const calls: string[] = [];
    renderSource(reindexingClient(calls), "/repositories/repository%3Ar_1/source");

    expect(
      await screen.findByText(
        (_, element) =>
          element?.className === "t-name" && (element.textContent ?? "").includes("README.md"),
      ),
    ).toBeInTheDocument();
    expect(calls).toContain("/api/v0/repositories/repository%3Ar_1/tree?limit=1000");
    expect(calls.some((path) => path.includes("ref="))).toBe(false);
    expect(screen.queryByRole("status", { name: "Ref not indexed" })).not.toBeInTheDocument();
  });

  it("explains unavailable branch metadata and still offers the indexed snapshot", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/tree") && path.includes("ref=main")) {
          throw new EshuApiHttpError(409, {
            code: "ref_metadata_unavailable",
            message: "repository branch metadata unavailable; selected ref cannot be verified",
            details: { requested_ref: "main", indexed_ref: indexedHead },
          });
        }
        if (path.includes("/tree")) {
          return { data: { ref: indexedHead, path: "", entries: [] }, error: null, truth: null };
        }
        return { data: { languages: [], branches: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;
    renderSource(client, "/repositories/repository%3Ar_1/source?ref=main");

    const notice = await screen.findByRole("status", { name: "Ref cannot be verified" });
    expect(within(notice).getByText(/no branch metadata/)).toBeInTheDocument();
    expect(within(notice).getByTestId("conflict-requested-ref")).toHaveTextContent("main");
    expect(within(notice).getByTestId("conflict-indexed-ref")).toHaveTextContent("abc123def4");
    expect(within(notice).queryByText(/is not indexed yet/)).toBeNull();

    fireEvent.click(within(notice).getByRole("button", { name: /Show indexed snapshot/ }));
    await waitFor(() =>
      expect(screen.getByTestId("source-location")).not.toHaveTextContent("ref="),
    );
  });

  it("tells an ambiguous repository selector apart and links each candidate", async () => {
    const client = {
      get: async (path: string) => {
        if (path.includes("/tree")) {
          throw new EshuApiHttpError(409, {
            code: "ambiguous",
            message: 'repository selector "shared" matched multiple repositories',
            details: {
              status: "ambiguous",
              selector: "shared",
              candidates: [
                { repo_id: "repository:r_a", repo_name: "shared-api" },
                { repo_id: "repository:r_b" },
              ],
            },
          });
        }
        return { data: { languages: [], branches: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;
    renderSource(client, "/repositories/shared/source?ref=main");

    const notice = await screen.findByRole("status", { name: "Ambiguous repository" });
    expect(within(notice).getByText(/matches more than one repository/)).toBeInTheDocument();
    expect(within(notice).getByRole("link", { name: /shared-api/ })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_a/source",
    );
    expect(within(notice).getByRole("link", { name: "repository:r_b" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Ar_b/source",
    );
    // Dropping the ref cannot fix an ambiguous selector, so no ref recovery is offered.
    expect(screen.queryByRole("button", { name: /Show indexed snapshot/ })).toBeNull();
    expect(screen.queryByRole("status", { name: "Ref not indexed" })).toBeNull();
    expect(screen.queryByText(/is not indexed yet/)).toBeNull();
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="source-location">{location.pathname + location.search}</output>;
}
