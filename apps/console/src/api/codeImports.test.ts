import type { EshuApiClient } from "./client";
import { loadCodeImportCycles } from "./codeImports";

describe("loadCodeImportCycles", () => {
  it("shares only an identical in-flight request and fetches fresh truth after settle", async () => {
    let calls = 0;
    let resolveRequest: ((value: { data: object; error: null; truth: null }) => void) | undefined;
    const client = {
      post: async () => {
        calls += 1;
        return new Promise<{ data: object; error: null; truth: null }>((resolve) => {
          resolveRequest = resolve;
        });
      },
    } as unknown as EshuApiClient;

    const first = loadCodeImportCycles(client, "repository:r1", 6);
    const second = loadCodeImportCycles(client, "repository:r1", 6);

    expect(calls).toBe(1);
    resolveRequest?.({ data: { cycles: [] }, error: null, truth: null });
    await Promise.all([first, second]);

    const third = loadCodeImportCycles(client, "repository:r1", 6);
    expect(calls).toBe(2);
    resolveRequest?.({ data: { cycles: [] }, error: null, truth: null });
    await third;
  });

  it("does not share requests across repositories or clients", async () => {
    let calls = 0;
    const client = {
      post: async () => {
        calls += 1;
        return { data: { cycles: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;
    const otherClient = {
      post: async () => {
        calls += 1;
        return { data: { cycles: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    await Promise.all([
      loadCodeImportCycles(client, "repository:r1", 6),
      loadCodeImportCycles(client, "repository:r2", 6),
      loadCodeImportCycles(otherClient, "repository:r1", 6),
    ]);

    expect(calls).toBe(3);
  });

  it("keeps caller 2 resolving when caller 1 aborts a coalesced or StrictMode-remounted load", async () => {
    const resolvers: ((value: { data: object; error: null; truth: null }) => void)[] = [];
    const client = {
      post: async (_path: string, _body: unknown, options?: { readonly signal?: AbortSignal }) =>
        new Promise<{ data: object; error: null; truth: null }>((resolve, reject) => {
          const onAbort = (): void => {
            const err = new Error("The operation was aborted.");
            err.name = "AbortError";
            reject(err);
          };
          if (options?.signal?.aborted) {
            onAbort();
            return;
          }
          options?.signal?.addEventListener("abort", onAbort, { once: true });
          resolvers.push((value) => {
            options?.signal?.removeEventListener("abort", onAbort);
            resolve(value);
          });
        }),
    } as unknown as EshuApiClient;

    // Concurrent subscribers: caller 1 aborts while caller 2 stays active.
    const c1 = new AbortController();
    const c2 = new AbortController();
    const p1 = loadCodeImportCycles(client, "repository:r1", 6, c1.signal);
    const p2 = loadCodeImportCycles(client, "repository:r1", 6, c2.signal);
    expect(resolvers).toHaveLength(1);
    c1.abort();
    await expect(p1).rejects.toMatchObject({ name: "AbortError" });
    resolvers[0]?.({
      data: { cycles: [{ source_file: "src/a.ts", target_file: "src/b.ts" }], count: 1 },
      error: null,
      truth: null,
    });
    const pageConcurrent = await p2;
    expect(pageConcurrent.cycles).toHaveLength(1);

    // StrictMode sequence: mount 1 -> cleanup abort -> synchronous remount 2.
    const s1 = new AbortController();
    const s2 = new AbortController();
    const m1 = loadCodeImportCycles(client, "repository:r1", 6, s1.signal);
    s1.abort();
    const m2 = loadCodeImportCycles(client, "repository:r1", 6, s2.signal);
    await expect(m1).rejects.toMatchObject({ name: "AbortError" });
    expect(resolvers).toHaveLength(3);
    resolvers[2]?.({
      data: { cycles: [{ source_file: "src/c.ts", target_file: "src/d.ts" }], count: 1 },
      error: null,
      truth: null,
    });
    const pageRemount = await m2;
    expect(pageRemount.cycles[0]?.sourceFile).toBe("src/c.ts");
  });
});
