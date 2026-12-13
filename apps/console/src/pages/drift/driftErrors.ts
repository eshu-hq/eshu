// pages/drift/driftErrors.ts
// Turns a failed drift read into an operator-facing message. The Go drift
// handlers answer 501 when the query profile lacks reducer-materialized drift
// facts, 503 when the read model or its reader is unavailable (retryable),
// and 400 for bad input; the status, not the body, is what tells those apart.
import { EshuApiHttpError } from "../../api/client";

export function describeDriftError(err: unknown, surface: string): Error {
  if (err instanceof EshuApiHttpError) {
    const detail = err.error?.message ? ` ${err.error.message}` : "";
    if (err.status === 501) {
      return new Error(`${surface} is not available from this API profile (HTTP 501).${detail}`);
    }
    if (err.status === 503) {
      return new Error(`${surface} is temporarily unavailable (HTTP 503); retry shortly.${detail}`);
    }
    if (err.status === 400) {
      return new Error(`${surface} rejected the request (HTTP 400).${detail}`);
    }
    return err;
  }
  return err instanceof Error ? err : new Error(`${surface} failed`);
}

/** Runs a read and rethrows any failure as a described drift error. */
export async function describedRead<T>(surface: string, read: () => Promise<T>): Promise<T> {
  try {
    return await read();
  } catch (err) {
    throw describeDriftError(err, surface);
  }
}
