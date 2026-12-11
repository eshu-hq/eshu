// pages/repositories/RepoSourceConflictNotice.tsx
// Disclosure for an HTTP 409 on the repository tree or content read (#12492).
// A ref the content store has not indexed names the requested ref, its head,
// and the indexed snapshot, and offers that snapshot in one click; an
// ambiguous repository selector lists the repositories it matched instead,
// because dropping the ref cannot resolve it. A 409 without a recognized code
// keeps the generic recovery it had before the API reported a code.
import { Link } from "react-router";

import type { RepoSourceConflict } from "../../api/repoSourceConflict";

const shortShaLength = 10;

export interface RepoSourceConflictNoticeProps {
  readonly conflict: RepoSourceConflict;
  // selectedRef is the ref in the page URL, shown when the API did not echo
  // the requested ref back.
  readonly selectedRef: string;
  readonly onShowIndexedSnapshot: () => void;
}

// hasStructuredConflict reports whether conflict carries a recognized code.
// An unknown 409 has nothing to disclose, so the caller keeps its own error
// text beside the generic recovery the notice renders for it.
export function hasStructuredConflict(
  conflict: RepoSourceConflict | null,
): conflict is RepoSourceConflict {
  return conflict !== null && conflict.kind !== "unknown";
}

export function RepoSourceConflictNotice({
  conflict,
  selectedRef,
  onShowIndexedSnapshot,
}: RepoSourceConflictNoticeProps): React.JSX.Element {
  if (conflict.kind === "unknown") {
    return (
      <div style={{ marginTop: 10 }}>
        <p className="t-mut" style={{ fontSize: ".8rem" }}>
          The selected branch ref is newer than the currently indexed snapshot (or is still being
          indexed).
        </p>
        {selectedRef ? (
          <button
            type="button"
            className="link-btn"
            style={{ marginTop: 6 }}
            onClick={onShowIndexedSnapshot}
          >
            Load currently indexed snapshot →
          </button>
        ) : null}
      </div>
    );
  }
  if (conflict.kind === "ambiguous_repository_selector") {
    return <AmbiguousRepositoryNotice conflict={conflict} />;
  }

  const requestedRef = conflict.requestedRef || selectedRef;
  const notIndexed = conflict.kind === "ref_not_indexed";
  const indexedShort = conflict.indexedRef.slice(0, shortShaLength);
  return (
    <div
      role="status"
      aria-label={notIndexed ? "Ref not indexed" : "Ref cannot be verified"}
      style={{ textAlign: "left" }}
    >
      <p>
        <strong>
          {notIndexed ? (
            <>
              <span className="mono">{requestedRef}</span> is not indexed yet.
            </>
          ) : (
            <>
              <span className="mono">{requestedRef}</span> cannot be verified.
            </>
          )}
        </strong>
      </p>
      <p className="t-mut" style={{ fontSize: ".8rem", marginTop: 6 }}>
        {notIndexed
          ? "This ref points at a commit Eshu has not indexed. That happens while a newer commit is still being indexed, or when the ref is a branch Eshu does not index."
          : "Eshu has no branch metadata for this repository, so it cannot tell whether this ref matches the indexed snapshot."}
      </p>
      <p className="t-mut" style={{ fontSize: ".8rem", marginTop: 6 }}>
        Requested ref{" "}
        <span className="mono" data-testid="conflict-requested-ref">
          {requestedRef}
          {conflict.requestedRefHeadSha
            ? ` · ${conflict.requestedRefHeadSha.slice(0, shortShaLength)}`
            : ""}
        </span>
        {" · "}Indexed snapshot{" "}
        <span className="mono" data-testid="conflict-indexed-ref">
          {indexedShort || "unavailable"}
        </span>
      </p>
      <button
        type="button"
        className="link-btn"
        style={{ marginTop: 8 }}
        onClick={onShowIndexedSnapshot}
      >
        Show indexed snapshot{indexedShort ? ` ${indexedShort}` : ""} →
      </button>
    </div>
  );
}

function AmbiguousRepositoryNotice({
  conflict,
}: {
  readonly conflict: RepoSourceConflict;
}): React.JSX.Element {
  return (
    <div role="status" aria-label="Ambiguous repository" style={{ textAlign: "left" }}>
      <p>
        <strong>
          {conflict.selector ? (
            <>
              <span className="mono">{conflict.selector}</span> matches more than one repository.
            </>
          ) : (
            "This selector matches more than one repository."
          )}
        </strong>
      </p>
      {conflict.candidates.length > 0 ? (
        <>
          <p className="t-mut" style={{ fontSize: ".8rem", marginTop: 6 }}>
            Open the repository you meant:
          </p>
          <ul style={{ marginTop: 6, paddingLeft: 18 }}>
            {conflict.candidates.map((candidate) => (
              <li key={candidate.repoId}>
                <Link
                  className="mono"
                  to={`/repositories/${encodeURIComponent(candidate.repoId)}/source`}
                >
                  {candidate.repoName
                    ? `${candidate.repoName} · ${candidate.repoId}`
                    : candidate.repoId}
                </Link>
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </div>
  );
}
