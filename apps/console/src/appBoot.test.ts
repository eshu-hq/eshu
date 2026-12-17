// appBoot.test.ts — boot-phase helper behavior.
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("./api/authSession", () => ({
  loadCurrentSession: vi.fn(),
}));
vi.mock("./api/setupSession", () => ({
  getSetupState: vi.fn(),
}));
vi.mock("./api/eshuConsoleLive", () => ({
  loadConsoleSnapshot: vi.fn(),
}));
vi.mock("./api/repoCatalog", () => ({
  loadRepositoryCatalog: vi.fn(async () => ({
    completeness: "complete",
    repositories: [],
    warning: "",
  })),
}));
vi.mock("./config/environment", () => ({
  saveConsoleEnvironment: vi.fn(),
}));
vi.mock("./console/liveModel", () => ({
  emptyConsoleModel: vi.fn(() => ({})),
  modelFromSnapshot: vi.fn(() => ({})),
}));

import { loadCurrentSession } from "./api/authSession";
import { loadConsoleSnapshot } from "./api/eshuConsoleLive";
import { getSetupState } from "./api/setupSession";
import { bootFromKey, bootFromSession } from "./appBoot";
import { saveConsoleEnvironment } from "./config/environment";

describe("bootFromKey", () => {
  afterEach(() => {
    vi.clearAllMocks();
  });

  it("returns null without reading data when no key and no session exist (#3685 P2)", async () => {
    vi.mocked(loadCurrentSession).mockResolvedValue(null);

    const result = await bootFromKey("https://api.example/", "");

    expect(result).toBeNull();
    // Must NOT read the snapshot unauthenticated — that would 401 and strand
    // the user in an error state instead of routing to login.
    expect(loadConsoleSnapshot).not.toHaveBeenCalled();
    // The selected base is persisted so login renders for this deployment.
    expect(saveConsoleEnvironment).toHaveBeenCalledWith(
      expect.objectContaining({ mode: "private", apiBaseUrl: "https://api.example/", apiKey: "" }),
    );
  });

  it("loads data when an existing cookie session is found for an empty key", async () => {
    vi.mocked(loadCurrentSession).mockResolvedValue({
      auth: { mode: "browser_session", all_scopes: true },
    });
    vi.mocked(loadConsoleSnapshot).mockResolvedValue({} as never);

    const result = await bootFromKey("https://api.example/", "");

    expect(result).not.toBeNull();
    expect(loadConsoleSnapshot).toHaveBeenCalledTimes(1);
  });
});

describe("bootFromSession", () => {
  afterEach(() => {
    vi.clearAllMocks();
  });

  it("flags needsSetupSeal without loading console snapshot when owner session boots while needs_setup is true", async () => {
    vi.mocked(loadCurrentSession).mockResolvedValue({
      auth: { mode: "browser_session", all_scopes: true },
    });
    vi.mocked(getSetupState).mockResolvedValue({ needs_setup: true, bootstrap_mode: "generated" });

    const result = await bootFromSession("https://api.example/");

    expect(result?.needsSetupSeal).toBe(true);
    expect(result?.session?.auth.all_scopes).toBe(true);
    expect(loadConsoleSnapshot).not.toHaveBeenCalled();
  });

  it("treats setup-state errors as false and continues booting the console", async () => {
    vi.mocked(loadCurrentSession).mockResolvedValue({
      auth: { mode: "browser_session", all_scopes: true },
    });
    vi.mocked(getSetupState).mockRejectedValue(new Error("setup-state unavailable"));
    vi.mocked(loadConsoleSnapshot).mockResolvedValue({} as never);

    const result = await bootFromSession("https://api.example/");

    expect(result?.needsSetupSeal).toBeUndefined();
    expect(loadConsoleSnapshot).toHaveBeenCalledTimes(1);
  });

  it("skips setup-state check for non-owner sessions", async () => {
    vi.mocked(loadCurrentSession).mockResolvedValue({
      auth: { mode: "browser_session", all_scopes: false },
    });
    vi.mocked(loadConsoleSnapshot).mockResolvedValue({} as never);

    const result = await bootFromSession("https://api.example/");

    expect(result?.needsSetupSeal).toBeUndefined();
    expect(getSetupState).not.toHaveBeenCalled();
    expect(loadConsoleSnapshot).toHaveBeenCalledTimes(1);
  });

  it("returns immediately without blocking first render on a slow snapshot and streams progress", async () => {
    vi.mocked(loadCurrentSession).mockResolvedValue({
      auth: { mode: "browser_session", all_scopes: false },
    });
    let emitProgress: ((snap: unknown) => void) | undefined;
    let resolveFull: ((snap: unknown) => void) | undefined;
    vi.mocked(loadConsoleSnapshot).mockImplementation(
      (_client, options) =>
        new Promise((resolve) => {
          emitProgress = options?.onProgress as ((snap: unknown) => void) | undefined;
          resolveFull = resolve;
        }) as never,
    );

    const result = await bootFromSession("https://api.example/");

    // Boot resolves immediately while the full snapshot is still in flight.
    expect(result).not.toBeNull();
    expect(result?.modelPromise).toBeDefined();
    expect(result?.subscribeModel).toBeDefined();

    const updates: unknown[] = [];
    result?.subscribeModel?.((next) => updates.push(next));
    emitProgress?.({ services: [{ id: "workload:a", name: "a" }] });
    expect(updates).toHaveLength(1);

    resolveFull?.({ services: [{ id: "workload:a", name: "a" }] });
    await expect(result?.modelPromise).resolves.toBeDefined();
  });
});
