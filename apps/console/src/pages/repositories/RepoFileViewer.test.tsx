import { fireEvent, render, screen } from "@testing-library/react";
import { vi } from "vitest";

import { RepoFileViewer } from "./RepoFileViewer";
import type { RepoFile } from "../../api/repoSource";

function makeFile(overrides: Partial<RepoFile> = {}): RepoFile {
  return {
    path: "src/main.ts",
    ref: "main",
    encoding: "utf-8",
    content: "line one\nline two\nline three",
    size: 24,
    language: "typescript",
    truncated: false,
    provenance: "live",
    conflict: null,
    ...overrides,
  };
}

describe("RepoFileViewer", () => {
  it("renders highlighted lines and scrolls the start line into view only once across re-renders", async () => {
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(globalThis.navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    const file = makeFile();
    const { rerender } = render(
      <RepoFileViewer
        file={file}
        fileBusy={false}
        highlight={{ start: 2, end: 2 }}
        selectedRef=""
        onShowIndexedSnapshot={() => undefined}
      />,
    );
    expect(screen.getByTestId("source-line-2")).toHaveClass("is-highlighted");
    expect(screen.getByTestId("source-line-1")).not.toHaveClass("is-highlighted");
    expect(scroll).toHaveBeenCalledTimes(1);
    expect(scroll).toHaveBeenCalledWith({ block: "center" });

    // Unrelated parent re-render and Copy path click must not yank the scroll position back.
    rerender(
      <RepoFileViewer
        file={file}
        fileBusy={false}
        highlight={{ start: 2, end: 2 }}
        selectedRef="main"
        onShowIndexedSnapshot={() => undefined}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: /copy path/i }));
    expect(await screen.findByRole("button", { name: /copied/i })).toBeInTheDocument();
    expect(scroll).toHaveBeenCalledTimes(1);
  });

  it("copies the file path and shows Copied feedback", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(globalThis.navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    render(
      <RepoFileViewer
        file={makeFile()}
        fileBusy={false}
        highlight={{ start: null, end: null }}
        selectedRef=""
        onShowIndexedSnapshot={() => undefined}
      />,
    );
    const copyButton = screen.getByRole("button", { name: /copy path/i });
    expect(copyButton).toHaveClass("repo-copy-btn");
    fireEvent.click(copyButton);
    expect(writeText).toHaveBeenCalledWith("src/main.ts");
    expect(await screen.findByRole("button", { name: /copied/i })).toBeInTheDocument();
  });

  it("shows the binary notice for base64 files", () => {
    render(
      <RepoFileViewer
        file={makeFile({ encoding: "base64", content: "//79", size: 3 })}
        fileBusy={false}
        highlight={{ start: null, end: null }}
        selectedRef=""
        onShowIndexedSnapshot={() => undefined}
      />,
    );
    expect(screen.getByText(/Binary file \(3 bytes\)/)).toBeInTheDocument();
  });

  it("shows the truncation banner for truncated files", () => {
    render(
      <RepoFileViewer
        file={makeFile({ truncated: true })}
        fileBusy={false}
        highlight={{ start: null, end: null }}
        selectedRef=""
        onShowIndexedSnapshot={() => undefined}
      />,
    );
    expect(screen.getByText(/Truncated to the size cap/)).toBeInTheDocument();
  });
});
