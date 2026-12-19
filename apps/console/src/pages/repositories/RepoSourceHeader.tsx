// pages/repositories/RepoSourceHeader.tsx
// Studio header for the repository source browser (#12804 split out of
// RepoSourcePage.tsx): back link, repository label, remote/code-graph actions,
// the indexed-snapshot label, and the source-backed ref selector (#1433).
// Pure presentation over data RepoSourcePage already loaded; no fetches here.
import { Link } from "react-router";

import {
  branchByValue,
  branchOptionLabel,
  branchSelectorValue,
  branchValueForTree,
  sortBranchesDefaultFirst,
  type RepoBranches,
  type RepoSourceMeta,
} from "../../api/repoSource";
import type { RepoSourceConflict } from "../../api/repoSourceConflict";
import { Badge } from "../../components/atoms";
import { StudioHeader } from "../../components/studio/StudioHeader";

export interface RepoSourceHeaderProps {
  readonly repositoryLabel: string;
  readonly meta: RepoSourceMeta | null;
  readonly branches: RepoBranches | null;
  readonly branchesErr: string;
  readonly treeRef: string;
  readonly treeConflict: RepoSourceConflict | null;
  readonly selectedRef: string;
  readonly onSelectRef: (ref: string) => void;
}

export function RepoSourceHeader({
  repositoryLabel,
  meta,
  branches,
  branchesErr,
  treeRef,
  treeConflict,
  selectedRef,
  onSelectRef,
}: RepoSourceHeaderProps): React.JSX.Element {
  const branchOptions =
    branches?.branches.filter((branch) => branch.name !== "" || branch.headSha !== "") ?? [];
  const namedBranches = branchOptions.filter((branch) => branch.name !== "");
  const selectedBranchValue =
    selectedRef || branchValueForTree(branchOptions, treeRef, branches?.defaultBranch ?? "");
  const selectedBranch = branchByValue(branchOptions, selectedBranchValue);
  // While the selected ref is in conflict (#12492) the selected branch is the
  // one that is NOT indexed, so its head, name, and timestamp must not be
  // shown as the indexed ref. Only the commit the API reported as indexed is.
  const refConflict =
    treeConflict !== null &&
    (treeConflict.kind === "ref_not_indexed" || treeConflict.kind === "ref_metadata_unavailable")
      ? treeConflict
      : null;
  const indexedRef = refConflict
    ? refConflict.indexedRef
    : treeRef || selectedBranch?.headSha || branchOptions[0]?.headSha || "";
  // Show the branch name alongside the SHA when only a single branch exists
  // (no dropdown rendered); when the Ref select is shown, avoid repeating it.
  const indexedBranchName = refConflict
    ? ""
    : selectedBranch?.name || branchOptions[0]?.name || branches?.defaultBranch || "";
  const lastIndexedAt = refConflict
    ? null
    : (selectedBranch?.lastIndexedAt ?? branchOptions[0]?.lastIndexedAt ?? null);
  // Display order only (locked UX decision): the server returns branches
  // alphabetically (#5503), but the dropdown keeps the default branch pinned
  // to the top the way it always has. Selection matching above stays on the
  // unsorted branchOptions -- this sort is purely cosmetic.
  const displayBranchOptions = sortBranchesDefaultFirst(
    branchOptions,
    branches?.defaultBranch ?? "",
  );

  const headerActions = (
    <div className="repo-source-actions">
      <Link to="/repositories" className="link-btn">
        ← Repositories
      </Link>
      {meta?.remoteUrl && isSafeRemoteUrl(meta.remoteUrl) ? (
        <a href={meta.remoteUrl} target="_blank" rel="noopener noreferrer" className="link-btn">
          Open remote ↗
        </a>
      ) : null}
      <Link to="/code-graph" className="link-btn">
        Code graph
      </Link>
    </div>
  );

  return (
    <div className="repo-source-header">
      <StudioHeader
        eyebrow="CODE · SOURCE"
        title={`${repositoryLabel} · source`}
        badge={
          refConflict ? (
            <Badge tone="warn">Ref mismatch</Badge>
          ) : indexedRef ? (
            <Badge tone="teal">Indexed</Badge>
          ) : (
            <Badge tone="neutral">Pending</Badge>
          )
        }
        description={sourceSnapshotLabel(meta)}
        actions={headerActions}
      />
      {meta?.repoSlug && meta.repoSlug !== repositoryLabel ? (
        <p className="t-mut mono repo-source-slug">{meta.repoSlug}</p>
      ) : null}
      <div className="explorer-filters repo-source-ref-row mt">
        <span className="t-mut">Indexed ref</span>
        {indexedRef ? (
          <Badge tone="neutral">{indexedRef.slice(0, 10)}</Badge>
        ) : (
          <Badge tone="neutral">unavailable</Badge>
        )}
        {namedBranches.length > 1 ? (
          <label className="t-mut">
            Ref
            <select
              aria-label="Repository ref"
              className="code-repo-select mono repo-source-ref-select"
              value={selectedBranchValue}
              onChange={(event) => onSelectRef(event.target.value)}
            >
              {displayBranchOptions.map((branch) => (
                <option
                  key={`${branch.name}:${branch.headSha}`}
                  value={branchSelectorValue(branch)}
                >
                  {branchOptionLabel(branch)}
                </option>
              ))}
            </select>
          </label>
        ) : indexedBranchName && indexedBranchName !== indexedRef ? (
          <span className="t-mut mono">{indexedBranchName}</span>
        ) : null}
        {lastIndexedAt ? (
          <span className="t-mut mono">{new Date(lastIndexedAt).toLocaleString()}</span>
        ) : null}
        {branchesErr ? <span className="t-mut">ref list unavailable: {branchesErr}</span> : null}
        {branches?.complete === false ? <span className="t-mut">branch list truncated</span> : null}
      </div>
    </div>
  );
}

export function sourceSnapshotLabel(meta: RepoSourceMeta | null): string {
  const base = "Indexed source snapshot";
  if (!meta) return base;
  const languages = meta.languages.join(", ");
  if (meta.fileCount !== null && languages !== "") {
    return `${base} · ${meta.fileCount} ${meta.fileCount === 1 ? "file" : "files"} across ${languages}`;
  }
  if (meta.fileCount !== null) {
    return `${base} · ${meta.fileCount} ${meta.fileCount === 1 ? "file" : "files"}`;
  }
  if (languages !== "") return `${base} · ${languages}`;
  return base;
}

function isSafeRemoteUrl(url: string): boolean {
  return /^https?:\/\//i.test(url);
}
