import { useCallback, useRef, useState } from "react";

import type { EshuApiClient } from "./api/client";
import { loadRepositoryCatalog, type RepoListItem } from "./api/repoCatalog";
import { emptyConsoleModel } from "./console/liveModel";
import type { ConsoleModel } from "./console/types";

export type RepositoryCatalogState =
  | {
      readonly kind: "loading";
      readonly repositories: readonly RepoListItem[];
    }
  | {
      readonly kind: "ready";
      readonly completeness: "complete" | "truncated";
      readonly repositories: readonly RepoListItem[];
      readonly warning: string;
    }
  | {
      readonly kind: "unavailable";
      readonly error: string;
      readonly repositories: readonly RepoListItem[];
      readonly retry?: () => void;
    };

export const loadingRepositoryCatalog: RepositoryCatalogState = {
  kind: "loading",
  repositories: [],
};

export function readyRepositoryCatalog(
  repositories: readonly RepoListItem[],
): RepositoryCatalogState {
  return { completeness: "complete", kind: "ready", repositories, warning: "" };
}

export function loadRepositoryCatalogState(client: EshuApiClient): Promise<RepositoryCatalogState> {
  return loadRepositoryCatalog(client).then(
    (catalog) => ({
      completeness: catalog.completeness,
      kind: "ready",
      repositories: catalog.repositories,
      warning: catalog.warning,
    }),
    (error: unknown) => ({
      error: error instanceof Error ? error.message : "repository catalog unavailable",
      kind: "unavailable",
      repositories: [],
    }),
  );
}

export function useRepositoryCatalogLifecycle(initial: RepositoryCatalogState): {
  readonly activate: (client: EshuApiClient, pending: Promise<RepositoryCatalogState>) => void;
  readonly clear: () => void;
  readonly replace: (state: RepositoryCatalogState) => void;
  readonly state: RepositoryCatalogState;
} {
  const [state, setState] = useState(initial);
  const owner = useRef<EshuApiClient | null>(null);

  const activate = useCallback(
    (client: EshuApiClient, pending: Promise<RepositoryCatalogState>): void => {
      owner.current = client;
      setState(loadingRepositoryCatalog);
      void pending.then((next) => {
        if (owner.current !== client) return;
        if (next.kind === "unavailable") {
          setState({
            ...next,
            retry: () => {
              if (owner.current !== client) return;
              activate(client, loadRepositoryCatalogState(client));
            },
          });
          return;
        }
        setState(next);
      });
    },
    [],
  );
  const replace = useCallback((next: RepositoryCatalogState): void => {
    owner.current = null;
    setState(next);
  }, []);
  const clear = useCallback((): void => {
    owner.current = null;
    setState(loadingRepositoryCatalog);
  }, []);

  return { activate, clear, replace, state };
}

export function useConsoleModelLifecycle(initial: ConsoleModel): {
  readonly activate: (
    client: EshuApiClient,
    initialModel: ConsoleModel,
    pending?: Promise<ConsoleModel>,
    subscribe?: (listener: (next: ConsoleModel) => void) => () => void,
  ) => void;
  readonly model: ConsoleModel;
  readonly replace: (next: ConsoleModel) => void;
} {
  const [model, setModel] = useState(initial);
  const owner = useRef<EshuApiClient | null>(null);
  const unsubscribeRef = useRef<(() => void) | null>(null);

  const replace = useCallback((next: ConsoleModel): void => {
    owner.current = null;
    unsubscribeRef.current?.();
    unsubscribeRef.current = null;
    setModel(next);
  }, []);

  const activate = useCallback(
    (
      client: EshuApiClient,
      initialModel: ConsoleModel,
      pending?: Promise<ConsoleModel>,
      subscribe?: (listener: (next: ConsoleModel) => void) => () => void,
    ): void => {
      owner.current = client;
      unsubscribeRef.current?.();
      unsubscribeRef.current = null;
      setModel(initialModel);
      if (subscribe !== undefined) {
        unsubscribeRef.current = subscribe((partial) => {
          if (owner.current === client) setModel(partial);
        });
      }
      if (pending !== undefined) {
        void pending.then(
          (full) => {
            if (owner.current !== client) return;
            unsubscribeRef.current?.();
            unsubscribeRef.current = null;
            setModel(full);
          },
          () => {
            if (owner.current !== client) return;
            unsubscribeRef.current?.();
            unsubscribeRef.current = null;
            setModel(emptyConsoleModel("unavailable"));
          },
        );
      }
    },
    [],
  );

  return { activate, model, replace };
}
