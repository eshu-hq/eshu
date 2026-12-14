import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import { loadRepoBranches, loadRepoFile, loadRepoSourceMeta, loadRepoTreePage } from "./repoSource";

interface RecordedCall {
  readonly path: string;
  readonly signal: AbortSignal | undefined;
}

function recordingClient(data: unknown): EshuApiClient & { calls: RecordedCall[] } {
  const calls: RecordedCall[] = [];
  const client = {
    calls,
    get: async (path: string, options?: { signal?: AbortSignal }) => {
      calls.push({ path, signal: options?.signal });
      return { data, error: null, truth: null };
    },
  };
  return client as unknown as EshuApiClient & { calls: RecordedCall[] };
}

describe("loadRepoTreePage", () => {
  it("reads exactly one bounded page and exposes next_cursor for forward paging", async () => {
    const client = recordingClient({
      ref: "abc123",
      path: "pkg",
      truncated: true,
      next_cursor: "cursor-2",
      entries: [{ name: "a.go", type: "file", path: "pkg/a.go", size: 3, language: "go" }],
    });
    const page = await loadRepoTreePage(client, "repo-1", { path: "pkg" });
    expect(client.calls.map((call) => call.path)).toEqual([
      "/api/v0/repositories/repo-1/tree?path=pkg&limit=1000",
    ]);
    expect(page).toMatchObject({
      ref: "abc123",
      path: "pkg",
      truncated: true,
      nextCursor: "cursor-2",
    });
    expect(page.entries.map((entry) => entry.path)).toEqual(["pkg/a.go"]);
  });

  it("forwards the cursor, ref, and language selectors verbatim", async () => {
    const client = recordingClient({ truncated: false, entries: [] });
    await loadRepoTreePage(client, "repository:r 1", {
      path: "cmd",
      ref: "main",
      language: "go",
      cursor: "opaque==",
    });
    expect(client.calls[0]?.path).toBe(
      "/api/v0/repositories/repository%3Ar%201/tree?path=cmd&ref=main&language=go&limit=1000&cursor=opaque%3D%3D",
    );
  });

  it("reports a scan-capped page as truncated without a next cursor", async () => {
    const client = recordingClient({ truncated: true, entries: [] });
    const page = await loadRepoTreePage(client, "repo-1", {});
    expect(page.truncated).toBe(true);
    expect(page.nextCursor).toBe("");
  });

  it("passes the caller's AbortSignal to the transport", async () => {
    const client = recordingClient({ truncated: false, entries: [] });
    const controller = new AbortController();
    await loadRepoTreePage(client, "repo-1", {}, { signal: controller.signal });
    expect(client.calls[0]?.signal).toBe(controller.signal);
  });
});

describe("source loader AbortSignal threading", () => {
  it("threads the signal through meta, branches, and file reads", async () => {
    const client = recordingClient({ truncated: false, branches: [] });
    const controller = new AbortController();
    const options = { signal: controller.signal };
    await loadRepoSourceMeta(client, "repo-1", options);
    await loadRepoBranches(client, "repo-1", options);
    await loadRepoFile(client, "repo-1", "README.md", "", options);
    expect(client.calls).toHaveLength(3);
    expect(client.calls.every((call) => call.signal === controller.signal)).toBe(true);
  });

  it("keeps the single-argument transport call when no signal is supplied", async () => {
    const client = recordingClient({ truncated: false, branches: [] });
    await loadRepoSourceMeta(client, "repo-1");
    expect(client.calls[0]?.signal).toBeUndefined();
  });
});

describe("loadRepoBranches abort", () => {
  it("stops the branch traversal before the next page once the signal aborts", async () => {
    const controller = new AbortController();
    const calls: string[] = [];
    // The transport ignores the signal, so only the loader's own check can stop
    // the walk between pages.
    const client = {
      get: async (path: string) => {
        calls.push(path);
        controller.abort();
        return {
          data: {
            default_branch: "main",
            truncated: true,
            next_cursor: `cursor-${calls.length + 1}`,
            branches: [{ name: `b-${calls.length}`, head_sha: "abc" }],
          },
          error: null,
          truth: null,
        };
      },
    } as unknown as EshuApiClient;

    await expect(
      loadRepoBranches(client, "repo-1", { signal: controller.signal }),
    ).rejects.toMatchObject({ name: "AbortError" });
    expect(calls).toHaveLength(1);
  });

  it("does not start a traversal when the signal is already aborted", async () => {
    const controller = new AbortController();
    controller.abort();
    const client = recordingClient({ truncated: false, branches: [] });
    await expect(
      loadRepoBranches(client, "repo-1", { signal: controller.signal }),
    ).rejects.toMatchObject({ name: "AbortError" });
    expect(client.calls).toHaveLength(0);
  });
});
