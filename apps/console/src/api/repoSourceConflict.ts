// api/repoSourceConflict.ts
// Classifies the HTTP 409 answers of the repository tree and content routes
// (#12492) so the source browser can tell a ref the content store has not
// indexed from an ambiguous repository selector, and disclose the requested
// and indexed refs instead of a bare status.

import { EshuApiHttpError } from "./client";

export type RepoSourceConflictKind =
  // The selected ref names a captured source ref whose head is not indexed.
  | "ref_not_indexed"
  // The repository has no captured source refs to check the selected ref against.
  | "ref_metadata_unavailable"
  // The repository selector in the route matched more than one repository.
  | "ambiguous_repository_selector"
  // A 409 without a recognized code, for example from an older API build.
  | "unknown";

export interface RepoSelectorCandidate {
  readonly repoId: string;
  readonly repoName: string;
}

export interface RepoSourceConflict {
  readonly kind: RepoSourceConflictKind;
  // message is the API's fixed text for the conflict; empty on a bare 409.
  readonly message: string;
  readonly requestedRef: string;
  // requestedRefHeadSha is the head of the ref the selector matched; empty
  // unless the kind is ref_not_indexed.
  readonly requestedRefHeadSha: string;
  // indexedRef is the commit the content store holds; a read without a ref
  // serves it. Empty when the API did not report one.
  readonly indexedRef: string;
  readonly selector: string;
  readonly candidates: readonly RepoSelectorCandidate[];
}

const conflictKinds: Readonly<Record<string, RepoSourceConflictKind>> = {
  ref_not_indexed: "ref_not_indexed",
  ref_metadata_unavailable: "ref_metadata_unavailable",
  ambiguous: "ambiguous_repository_selector",
};

// repoSourceConflict returns the conflict a failed tree or content read
// reported, or null when the failure is not an HTTP 409. Detail values are
// unvalidated wire data, so anything that is not a string reads as empty.
export function repoSourceConflict(error: unknown): RepoSourceConflict | null {
  if (!(error instanceof EshuApiHttpError) || error.status !== 409) {
    return null;
  }
  const details = error.error?.details ?? {};
  return {
    kind: conflictKinds[error.error?.code ?? ""] ?? "unknown",
    message: error.error?.message ?? "",
    requestedRef: text(details.requested_ref),
    requestedRefHeadSha: text(details.requested_ref_head_sha),
    indexedRef: text(details.indexed_ref),
    selector: text(details.selector),
    candidates: candidates(details.candidates),
  };
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function candidates(value: unknown): readonly RepoSelectorCandidate[] {
  if (!Array.isArray(value)) return [];
  const result: RepoSelectorCandidate[] = [];
  for (const entry of value as readonly unknown[]) {
    if (typeof entry !== "object" || entry === null) continue;
    const row = entry as Record<string, unknown>;
    const repoId = text(row.repo_id);
    if (repoId === "") continue;
    result.push({ repoId, repoName: text(row.repo_name) });
  }
  return result;
}
