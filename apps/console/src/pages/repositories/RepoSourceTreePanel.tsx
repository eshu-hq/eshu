// pages/repositories/RepoSourceTreePanel.tsx
// Files panel for the repository source browser (#12804 split out of
// RepoSourcePage.tsx). Renders exactly one server tree page
// (GET /api/v0/repositories/{id}/tree, keyset cursor) with Previous/Next over
// the visited-cursor history, a cursor-preserving Retry, the in-page name
// filter, and the server-side language selector. The pager row renders below
// every state (listing, loading, error) so a failed later page can step back.
// Pure presentation: the page owns the read and the cursor history.
import { hasStructuredConflict, RepoSourceConflictNotice } from "./RepoSourceConflictNotice";
import type { RepoTreePage, TreeEntry } from "../../api/repoSource";
import type { RepoSourceConflict } from "../../api/repoSourceConflict";
import { Badge, Panel } from "../../components/atoms";

export interface RepoSourceTreePanelProps {
  readonly tree: RepoTreePage | null;
  readonly treeErr: string;
  readonly treeConflict: RepoSourceConflict | null;
  readonly loading: boolean;
  readonly selectedRef: string;
  readonly requestedFile: string;
  readonly langFilter: string;
  readonly repoLanguages: readonly string[];
  readonly fileFilter: string;
  readonly pageDepth: number;
  readonly onFileFilter: (value: string) => void;
  readonly onSelectLanguage: (language: string) => void;
  readonly onOpenEntry: (entry: TreeEntry) => void;
  readonly onShowIndexedSnapshot: () => void;
  readonly onRetry: () => void;
  readonly onPreviousPage: () => void;
  readonly onNextPage: (cursor: string) => void;
}

export function RepoSourceTreePanel(props: RepoSourceTreePanelProps): React.JSX.Element {
  const { tree, treeErr, pageDepth, loading, onPreviousPage, onNextPage } = props;
  const nextCursor = tree?.nextCursor ?? "";
  const sub = tree
    ? `${tree.entries.length} entries${pageDepth > 0 ? ` · page ${pageDepth + 1}` : ""}${
        tree.truncated ? " (truncated)" : ""
      }`
    : treeErr
      ? "unavailable"
      : "loading…";
  return (
    <Panel className="flush" title="Files" sub={sub}>
      {treeErr ? (
        <TreeError {...props} />
      ) : !tree ? (
        <div className="conn-state repo-source-loading" role="status">
          <div className="conn-spinner" aria-hidden />
          <p>Loading tree…</p>
        </div>
      ) : (
        <TreeListing {...props} tree={tree} />
      )}
      {/* The pager sits outside the error/loading branch so a failed page past
          the first still offers Previous back to pages that loaded. */}
      {pageDepth > 0 || nextCursor !== "" ? (
        <div className="pager-row" aria-label="Tree pagination">
          <span className="t-mut repo-pager-label">Page {pageDepth + 1}</span>
          <button
            className="btn-ghost"
            disabled={pageDepth === 0 || loading}
            onClick={onPreviousPage}
            type="button"
          >
            Previous
          </button>
          <button
            className="btn-ghost"
            disabled={nextCursor === "" || loading}
            onClick={() => onNextPage(nextCursor)}
            type="button"
          >
            Next
          </button>
        </div>
      ) : null}
    </Panel>
  );
}

function TreeError({
  treeErr,
  treeConflict,
  selectedRef,
  onShowIndexedSnapshot,
  onRetry,
}: RepoSourceTreePanelProps): React.JSX.Element {
  return (
    <div className="empty repo-source-tree-error">
      {hasStructuredConflict(treeConflict) ? null : (
        <div className="repo-error-bar" role="alert">
          <span>Failed to load tree: {treeErr}</span>
          {treeConflict === null && treeErr !== "requires a live connection" ? (
            <button className="btn-ghost" onClick={onRetry} type="button">
              Retry
            </button>
          ) : null}
        </div>
      )}
      {treeConflict ? (
        <RepoSourceConflictNotice
          conflict={treeConflict}
          selectedRef={selectedRef}
          onShowIndexedSnapshot={onShowIndexedSnapshot}
        />
      ) : null}
    </div>
  );
}

function TreeListing({
  tree,
  requestedFile,
  langFilter,
  repoLanguages,
  fileFilter,
  onFileFilter,
  onSelectLanguage,
  onOpenEntry,
}: RepoSourceTreePanelProps & { readonly tree: RepoTreePage }): React.JSX.Element {
  const visible = visibleEntries(tree.entries, fileFilter);
  const languageOptions =
    langFilter !== "" && !repoLanguages.includes(langFilter)
      ? [langFilter, ...repoLanguages]
      : repoLanguages;
  return (
    <>
      <div className="searchbox repo-source-tree-search">
        <input
          type="text"
          placeholder="Filter files…"
          aria-label="Filter files in directory"
          value={fileFilter}
          onChange={(ev) => onFileFilter(ev.target.value)}
        />{" "}
        {repoLanguages.length > 0 || langFilter !== "" ? (
          <>
            <label htmlFor="tree-lang-filter" className="t-mut repo-source-lang-label">
              Language
            </label>{" "}
            <select
              id="tree-lang-filter"
              aria-label="Filter files by language"
              value={langFilter}
              onChange={(ev) => onSelectLanguage(ev.target.value)}
            >
              <option value="">All</option>
              {languageOptions.map((lang) => (
                <option key={lang} value={lang}>
                  {lang}
                </option>
              ))}
            </select>
          </>
        ) : null}
      </div>
      <table className="tbl">
        <tbody>
          {visible.map((e) => (
            <tr
              key={e.path}
              className={e.path === requestedFile ? "is-sel repo-source-row" : "repo-source-row"}
              onClick={() => onOpenEntry(e)}
            >
              <td className="t-name">
                {e.type === "dir" ? "📁 " : "📄 "}
                {e.name}
                {e.type === "file" && e.language ? (
                  <>
                    {" "}
                    <Badge tone="violet">{e.language}</Badge>
                  </>
                ) : null}
              </td>
              <td className="t-mut mono repo-source-size">
                {e.type === "dir"
                  ? `${e.childCount ?? 0} files`
                  : e.size != null
                    ? `${e.size} lines`
                    : ""}
              </td>
            </tr>
          ))}
          {visible.length === 0 ? (
            <tr>
              <td className="empty">
                {tree.entries.length === 0
                  ? langFilter === ""
                    ? "Empty directory."
                    : `No ${langFilter} files here.`
                  : `No files match "${fileFilter}".`}
              </td>
            </tr>
          ) : null}
        </tbody>
      </table>
    </>
  );
}

function visibleEntries<T extends { readonly name: string }>(
  entries: readonly T[],
  filter: string,
): readonly T[] {
  const needle = filter.trim().toLowerCase();
  if (needle === "") return entries;
  return entries.filter((e) => e.name.toLowerCase().includes(needle));
}
