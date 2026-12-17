// appBoot.ts — extracted boot-phase helpers for App.tsx.
// Keeps App.tsx under 500 lines by isolating session-aware boot logic here.
import { loadCurrentSession } from "./api/authSession";
import type { BrowserSessionResponse } from "./api/client";
import { EshuApiClient } from "./api/client";
import { loadConsoleSnapshot } from "./api/eshuConsoleLive";
import { getSetupState } from "./api/setupSession";
import { saveConsoleEnvironment } from "./config/environment";
import { emptyConsoleModel, modelFromSnapshot } from "./console/liveModel";
import type { ConsoleModel } from "./console/types";
import {
  loadingRepositoryCatalog,
  loadRepositoryCatalogState,
  type RepositoryCatalogState,
} from "./repositoryCatalogLifecycle";

export interface BootResult {
  readonly client: EshuApiClient;
  readonly model: ConsoleModel;
  readonly modelPromise?: Promise<ConsoleModel>;
  readonly subscribeModel?: (listener: (next: ConsoleModel) => void) => () => void;
  readonly repositoryCatalog: Promise<RepositoryCatalogState>;
  readonly session: BrowserSessionResponse | null;
  readonly needsSetupSeal?: boolean;
}

export interface BootFromSessionOptions {
  readonly checkSetupState?: boolean;
}

function startBackgroundHydration(nextClient: EshuApiClient): {
  readonly model: ConsoleModel;
  readonly modelPromise: Promise<ConsoleModel>;
  readonly subscribeModel: (listener: (next: ConsoleModel) => void) => () => void;
  readonly repositoryCatalog: Promise<RepositoryCatalogState>;
} {
  const listeners = new Set<(next: ConsoleModel) => void>();
  let latestPartial: ConsoleModel | null = null;
  let catalogStarted = false;
  let resolveCatalogTrigger: (() => void) | null = null;
  const catalogReadyToStart = new Promise<void>((resolve) => {
    resolveCatalogTrigger = resolve;
  });
  const triggerCatalog = (): void => {
    if (catalogStarted) return;
    catalogStarted = true;
    resolveCatalogTrigger?.();
  };

  const snapshotPromise = Promise.resolve(
    loadConsoleSnapshot(nextClient, {
      onProgress: (partialSnap) => {
        const nextModel = modelFromSnapshot(partialSnap);
        latestPartial = nextModel;
        for (const listener of listeners) listener(nextModel);
        triggerCatalog();
      },
    }),
  );

  const modelPromise = snapshotPromise
    .finally(() => {
      triggerCatalog();
    })
    .then((snap) => modelFromSnapshot(snap));

  // Start the full-projection repository catalog right after core services
  // resolve so both heavy graph scans never fight for Neo4j workers at t=0.
  const repositoryCatalog = catalogReadyToStart.then(() => loadRepositoryCatalogState(nextClient));

  return {
    model: emptyConsoleModel("loading"),
    modelPromise,
    subscribeModel: (listener) => {
      listeners.add(listener);
      if (latestPartial !== null) listener(latestPartial);
      return () => {
        listeners.delete(listener);
      };
    },
    repositoryCatalog,
  };
}

async function isSetupSealPending(
  client: EshuApiClient,
  session: BrowserSessionResponse,
): Promise<boolean> {
  if (session.auth.all_scopes !== true) {
    return false;
  }
  try {
    const state = await getSetupState(client);
    return state.needs_setup === true;
  } catch (err: unknown) {
    console.warn(
      "[eshu] GET /api/v0/auth/setup-state failed during boot — skipping seal resume",
      err,
    );
    return false;
  }
}

// bootFromSession attempts to load live data using the existing browser session
// cookie (no API key). Used on page load when a session cookie may already
// exist. Returns null if no session cookie is present. When an owner session
// exists while setup has not yet been sealed (needs_setup=true), returns
// needsSetupSeal: true so the app resumes wizard step 4 instead of entering
// the console unsealed.
export async function bootFromSession(
  baseUrl: string,
  options: BootFromSessionOptions = {},
): Promise<BootResult | null> {
  const client = new EshuApiClient({ baseUrl });
  const session = await loadCurrentSession(client);
  if (session === null) {
    return null;
  }
  if (options.checkSetupState !== false && (await isSetupSealPending(client, session))) {
    return {
      client,
      model: emptyConsoleModel(),
      repositoryCatalog: Promise.resolve(loadingRepositoryCatalog),
      session,
      needsSetupSeal: true,
    };
  }
  const hydration = startBackgroundHydration(client);
  return {
    client,
    ...hydration,
    session,
  };
}

// bootFromKey attempts to exchange an API key for a browser session, then load
// live data. Falls back to bearer reads when the key cannot create a session
// (status 400 — shared key without tenant context). Used from SourcePopover.
export async function bootFromKey(base: string, key: string): Promise<BootResult | null> {
  const { EshuApiHttpError } = await import("./api/client");
  let nextClient = new EshuApiClient({ baseUrl: base, apiKey: key });
  let session: BrowserSessionResponse | null = null;
  if (key.trim().length > 0) {
    try {
      const created = await nextClient.createBrowserSession();
      session = created;
      // Session established — switch to cookie-only client.
      nextClient = new EshuApiClient({ baseUrl: base });
    } catch (e) {
      if (!(e instanceof EshuApiHttpError && e.status === 400)) {
        throw e;
      }
      // 400: shared key cannot create a session; continue with bearer key.
    }
  } else {
    // No key — try to use an existing cookie session.
    session = await loadCurrentSession(nextClient);
    if (session === null) {
      // No key and no existing session for this base. Do not read data
      // unauthenticated (those reads 401 and would strand the user in an error
      // state). Persist the selected base and signal no-session so the caller
      // routes to local login for this deployment. (#3685 P2)
      saveConsoleEnvironment({
        mode: "private",
        apiBaseUrl: base,
        apiKey: "",
        recentApiBaseUrls: [base],
      });
      return null;
    }
  }
  const hydration = startBackgroundHydration(nextClient);
  saveConsoleEnvironment({
    mode: "private",
    apiBaseUrl: base,
    apiKey: "",
    recentApiBaseUrls: [base],
  });
  return {
    client: nextClient,
    ...hydration,
    session,
  };
}
