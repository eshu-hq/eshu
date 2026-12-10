// api/securityCommandCache.ts
// Lightweight per-client in-memory TTL + in-flight request deduplication cache
// for Security Command views. Keyed by EshuApiClient identity via WeakMap so
// separate clients (demo mode, live reconnections, and unit tests) never share
// cached entries.

import type { EshuApiClient } from "./client";

export const SECURITY_CACHE_TTL_MS = 30_000;

interface CacheEntry<T> {
  readonly expiresAt: number;
  readonly value: T;
}

interface ClientCacheState {
  readonly values: Map<string, CacheEntry<unknown>>;
  readonly inFlight: Map<string, Promise<unknown>>;
  readonly unavailableRoutes: Map<string, number>;
}

const clientCaches = new WeakMap<EshuApiClient, ClientCacheState>();

function stateFor(client: EshuApiClient): ClientCacheState {
  let state = clientCaches.get(client);
  if (!state) {
    state = {
      values: new Map(),
      inFlight: new Map(),
      unavailableRoutes: new Map(),
    };
    clientCaches.set(client, state);
  }
  return state;
}

export function cachedSecurityLoad<T>(
  client: EshuApiClient,
  key: string,
  loader: () => Promise<T>,
  ttlMs = SECURITY_CACHE_TTL_MS,
): Promise<T> {
  const state = stateFor(client);
  const now = Date.now();
  const hit = state.values.get(key);
  if (hit && hit.expiresAt > now) {
    return Promise.resolve(hit.value as T);
  }
  const pending = state.inFlight.get(key);
  if (pending) {
    return pending as Promise<T>;
  }
  const promise = loader()
    .then((result) => {
      state.values.set(key, { value: result, expiresAt: Date.now() + ttlMs });
      return result;
    })
    .finally(() => {
      state.inFlight.delete(key);
    });
  state.inFlight.set(key, promise);
  return promise;
}

export function isRouteKnownUnavailable(client: EshuApiClient, routeKey: string): boolean {
  const expiresAt = stateFor(client).unavailableRoutes.get(routeKey);
  if (!expiresAt) return false;
  if (expiresAt <= Date.now()) {
    stateFor(client).unavailableRoutes.delete(routeKey);
    return false;
  }
  return true;
}

export function markRouteUnavailable(
  client: EshuApiClient,
  routeKey: string,
  ttlMs = SECURITY_CACHE_TTL_MS * 4,
): void {
  stateFor(client).unavailableRoutes.set(routeKey, Date.now() + ttlMs);
}

export function clearSecurityCommandCache(client?: EshuApiClient): void {
  if (!client) return;
  const state = clientCaches.get(client);
  if (!state) return;
  state.values.clear();
  state.inFlight.clear();
  state.unavailableRoutes.clear();
}
