// api/abortableCoalesce.ts
// Ref-counted in-flight request coalescing with an isolated AbortController.
// Individual caller aborts detach that caller without poisoning sibling
// subscribers; the shared request aborts and evicts immediately only once
// every active subscriber has aborted (including React StrictMode mount ->
// cleanup abort -> synchronous remount).

export interface CoalescedEntry<T> {
  activeSubscribers: number;
  readonly controller: AbortController;
  readonly promise: Promise<T>;
  settled: boolean;
}

function createAbortError(signal: AbortSignal): Error {
  const reason: unknown = signal.reason;
  if (reason instanceof Error) return reason;
  const err = new Error("The operation was aborted.");
  err.name = "AbortError";
  return err;
}

export function runCoalescedAbortable<T>(
  cache: WeakMap<object, Map<string, CoalescedEntry<T>>>,
  owner: object,
  key: string,
  fetcher: (signal: AbortSignal) => Promise<T>,
  signal?: AbortSignal,
): Promise<T> {
  if (signal?.aborted) {
    return Promise.reject(createAbortError(signal));
  }
  let requests = cache.get(owner);
  if (!requests) {
    requests = new Map();
    cache.set(owner, requests);
  }
  const evict = (target: CoalescedEntry<T>): void => {
    if (requests.get(key) !== target) return;
    requests.delete(key);
    if (requests.size === 0) cache.delete(owner);
  };
  let activeEntry = requests.get(key);
  if (!activeEntry) {
    const controller = new AbortController();
    const holder: { entry?: CoalescedEntry<T> } = {};
    const promise = fetcher(controller.signal).finally(() => {
      if (holder.entry) {
        holder.entry.settled = true;
        evict(holder.entry);
      }
    });
    // Prevent unhandled rejections if every subscriber already detached via abort.
    void promise.catch(() => undefined);
    const created: CoalescedEntry<T> = {
      activeSubscribers: 0,
      controller,
      promise,
      settled: false,
    };
    holder.entry = created;
    requests.set(key, created);
    activeEntry = created;
  }

  const entry = activeEntry;
  entry.activeSubscribers += 1;
  if (!signal) {
    return entry.promise;
  }

  return new Promise<T>((resolve, reject) => {
    let done = false;
    const onAbort = (): void => {
      if (done) return;
      done = true;
      entry.activeSubscribers -= 1;
      if (entry.activeSubscribers <= 0 && !entry.settled) {
        evict(entry);
        entry.controller.abort(signal.reason);
      }
      reject(createAbortError(signal));
    };
    signal.addEventListener("abort", onAbort, { once: true });
    void entry.promise.then(
      (value) => {
        if (done) return;
        done = true;
        signal.removeEventListener("abort", onAbort);
        resolve(value);
      },
      (err: unknown) => {
        if (done) return;
        done = true;
        signal.removeEventListener("abort", onAbort);
        reject(err instanceof Error ? err : new Error(String(err)));
      },
    );
  });
}
