// pages/RepoSourcePage.tsx
// File-tree + code-viewer for a repository, wired to the merged tree (#1431) and
// content (#1432) endpoints plus source-backed branch refs (#1433). No
// fabricated tree, refs, or contents.
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import {
  branchByValue,
  branchOptionLabel,
  branchSelectorValue,
  branchValueForTree,
  loadRepoBranches,
  loadRepoFile,
  loadRepoSourceMeta,
  loadRepoTree,
  sortBranchesDefaultFirst,
} from "../api/repoSource";
import type { RepoBranches, RepoFile, RepoSourceMeta, RepoTree } from "../api/repoSource";
import { repoSourceConflict, type RepoSourceConflict } from "../api/repoSourceConflict";
import { Panel, Badge } from "../components/atoms";
import { emptyHighlight, RepoFileViewer } from "./repositories/RepoFileViewer";
import {
  hasStructuredConflict,
  RepoSourceConflictNotice,
} from "./repositories/RepoSourceConflictNotice";
import "./repositories.css";

// RepositoryFreshnessSection (issue #5143) is lazy-loaded so its code and the
// repositoryFreshness adapter ship in their own chunk rather than growing
// this eagerly loaded page past the console's main-bundle budget (mirrors
// OperationsLiveBoard in OperationsPage.tsx).
const RepositoryFreshnessSection = lazy(() => import("./repositories/RepositoryFreshnessSection"));

export function RepoSourcePage({ client }: { readonly client?: EshuApiClient }): React.JSX.Element {
  const { id = "" } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedFile = searchParams.get("path") ?? "";
  const selectedRef = searchParams.get("ref") ?? "";
  const langFilter = searchParams.get("language") ?? "";
  const highlightStart = parseLineParam(searchParams.get("lineStart"));
  const highlightEnd = parseLineParam(searchParams.get("lineEnd")) ?? highlightStart;
  const [path, setPath] = useState(parentPath(requestedFile));
  const lastDirRef = useRef(path);
  const [tree, setTree] = useState<RepoTree | null>(null);
  const [treeErr, setTreeErr] = useState("");
  const [treeConflict, setTreeConflict] = useState<RepoSourceConflict | null>(null);
  const [file, setFile] = useState<RepoFile | null>(null);
  const [fileBusy, setFileBusy] = useState(false);
  const [meta, setMeta] = useState<RepoSourceMeta | null>(null);
  const [branches, setBranches] = useState<RepoBranches | null>(null);
  const [branchesErr, setBranchesErr] = useState("");
  const [fileFilter, setFileFilter] = useState("");
  const repositoryLabel = meta?.name ?? id;
  const repoLanguages = meta?.languages ?? [];

  useEffect(() => {
    let cancelled = false;
    setMeta(null);
    setFileFilter("");
    if (!client || id === "")
      return () => {
        cancelled = true;
      };
    void loadRepoSourceMeta(client, id).then((loaded) => {
      if (!cancelled) setMeta(loaded);
    });
    return () => {
      cancelled = true;
    };
  }, [client, id]);

  useEffect(() => {
    let cancelled = false;
    if (!client) {
      setTree(null);
      setTreeErr("requires a live connection");
      setTreeConflict(null);
      return;
    }
    setTree(null);
    setTreeErr("");
    setTreeConflict(null);
    void loadRepoTree(client, id, path, selectedRef, langFilter)
      .then((t) => {
        if (!cancelled) setTree(t);
      })
      .catch((e: unknown) => {
        if (!cancelled) {
          setTreeConflict(repoSourceConflict(e));
          setTreeErr(e instanceof Error ? e.message : "failed");
        }
      });
    return () => {
      cancelled = true;
    };
  }, [client, id, path, selectedRef, langFilter]);

  useEffect(() => {
    let cancelled = false;
    if (!client) {
      setBranches(null);
      setBranchesErr("requires a live connection");
      return;
    }
    setBranches(null);
    setBranchesErr("");
    void loadRepoBranches(client, id)
      .then((refs) => {
        if (!cancelled) setBranches(refs);
      })
      .catch((e) => {
        if (!cancelled) setBranchesErr(e instanceof Error ? e.message : "failed");
      });
    return () => {
      cancelled = true;
    };
  }, [client, id]);

  useEffect(() => {
    let cancelled = false;
    if (!client || requestedFile === "") {
      setFile(null);
      setFileBusy(false);
      return () => {
        cancelled = true;
      };
    }
    const nextDir = parentPath(requestedFile);
    if (lastDirRef.current !== nextDir) {
      lastDirRef.current = nextDir;
      setFileFilter("");
    }
    setPath(nextDir);
    setFileBusy(true);
    setFile(null);
    void loadRepoFile(client, id, requestedFile, selectedRef).then((f) => {
      if (!cancelled) {
        setFile(f);
        setFileBusy(false);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [client, id, requestedFile, selectedRef]);

  function goToPath(nextPath: string): void {
    lastDirRef.current = nextPath;
    setFileFilter("");
    setPath(nextPath);
  }

  function openFile(filePath: string): void {
    const params = new URLSearchParams({ path: filePath });
    if (selectedRef) params.set("ref", selectedRef);
    // Preserve the active language filter so returning to the tree from a file
    // view keeps the selected scope (parity with selectRef).
    if (langFilter) params.set("language", langFilter);
    void navigate(`/repositories/${encodeURIComponent(id)}/source?${params.toString()}`);
  }

  function selectRef(ref: string): void {
    const params = new URLSearchParams(searchParams);
    if (ref) params.set("ref", ref);
    else params.delete("ref");
    const query = params.toString();
    void navigate(`/repositories/${encodeURIComponent(id)}/source${query ? `?${query}` : ""}`);
  }

  function selectLanguage(lang: string): void {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (lang) next.set("language", lang);
        else next.delete("language");
        return next;
      },
      { replace: true },
    );
  }

  const crumbs = path ? path.split("/") : [];
  const branchOptions =
    branches?.branches.filter((branch) => branch.name !== "" || branch.headSha !== "") ?? [];
  const namedBranches = branchOptions.filter((branch) => branch.name !== "");
  const selectedBranchValue =
    selectedRef ||
    branchValueForTree(branchOptions, tree?.ref ?? "", branches?.defaultBranch ?? "");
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
    : tree?.ref || selectedBranch?.headSha || branchOptions[0]?.headSha || "";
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

  return (
    <div className="page repo-source-page" style={{ maxWidth: "none" }}>
      <div className="page-intro">
        <Link to="/repositories" className="link-btn">
          ← Repositories
        </Link>
        <h2 style={{ marginTop: 8 }}>
          {repositoryLabel}{" "}
          <span className="t-mut" style={{ fontSize: "0.8rem", fontWeight: 400 }}>
            · source
          </span>
        </h2>
        {meta?.repoSlug && meta.repoSlug !== repositoryLabel ? (
          <p className="t-mut mono" style={{ fontSize: ".8rem" }}>
            {meta.repoSlug}
          </p>
        ) : null}
        <div className="repo-source-actions">
          {meta?.remoteUrl && isSafeRemoteUrl(meta.remoteUrl) ? (
            <a href={meta.remoteUrl} target="_blank" rel="noopener noreferrer" className="link-btn">
              Open remote ↗
            </a>
          ) : null}
          <Link to="/code-graph" className="link-btn">
            Code graph
          </Link>
        </div>
        <p>{sourceSnapshotLabel(meta)}</p>
        <div className="explorer-filters" style={{ gap: 8, marginTop: 10 }}>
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
                className="code-repo-select mono"
                value={selectedBranchValue}
                onChange={(event) => selectRef(event.target.value)}
                style={{ marginLeft: 6 }}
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
          {branches?.complete === false ? (
            <span className="t-mut">branch list truncated</span>
          ) : null}
        </div>
      </div>

      <div className="explorer-filters" style={{ gap: 4 }}>
        <button className="link-btn" onClick={() => goToPath("")}>
          root
        </button>
        {crumbs.map((c, i) => (
          <span key={i}>
            <span className="t-mut">/</span>{" "}
            <button className="link-btn" onClick={() => goToPath(crumbs.slice(0, i + 1).join("/"))}>
              {c}
            </button>
          </span>
        ))}
      </div>

      <div
        className="grid"
        style={{ gridTemplateColumns: "minmax(0,1fr) minmax(0,2fr)", gap: "var(--gap)" }}
      >
        <Panel
          className="flush"
          title="Files"
          sub={
            tree
              ? `${tree.entries.length} entries${tree.truncated ? " (truncated)" : ""}`
              : treeErr
                ? "unavailable"
                : "loading…"
          }
        >
          {treeErr ? (
            <div className="empty" style={{ padding: 20 }}>
              {hasStructuredConflict(treeConflict) ? null : <p>Failed to load tree: {treeErr}</p>}
              {treeConflict ? (
                <RepoSourceConflictNotice
                  conflict={treeConflict}
                  selectedRef={selectedRef}
                  onShowIndexedSnapshot={() => selectRef("")}
                />
              ) : null}
            </div>
          ) : !tree ? (
            <div className="conn-state" style={{ padding: 32 }}>
              <div className="conn-spinner" aria-hidden />
              <p>Loading tree…</p>
            </div>
          ) : (
            <>
              <div className="searchbox" style={{ padding: "8px 12px" }}>
                <input
                  type="text"
                  placeholder="Filter files…"
                  aria-label="Filter files in directory"
                  value={fileFilter}
                  onChange={(ev) => setFileFilter(ev.target.value)}
                />{" "}
                {repoLanguages.length > 0 || langFilter !== "" ? (
                  <>
                    <label
                      htmlFor="tree-lang-filter"
                      className="t-mut"
                      style={{ fontSize: ".72rem" }}
                    >
                      Language
                    </label>{" "}
                    <select
                      id="tree-lang-filter"
                      aria-label="Filter files by language"
                      value={langFilter}
                      onChange={(ev) => selectLanguage(ev.target.value)}
                    >
                      <option value="">All</option>
                      {(langFilter !== "" && !repoLanguages.includes(langFilter)
                        ? [langFilter, ...repoLanguages]
                        : repoLanguages
                      ).map((lang) => (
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
                  {visibleEntries(tree.entries, fileFilter).map((e) => (
                    <tr
                      key={e.path}
                      className={e.path === requestedFile ? "is-sel" : undefined}
                      style={{ cursor: "pointer" }}
                      onClick={() => (e.type === "dir" ? goToPath(e.path) : openFile(e.path))}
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
                      <td className="t-mut mono" style={{ fontSize: ".72rem", textAlign: "right" }}>
                        {e.type === "dir"
                          ? `${e.childCount ?? 0} files`
                          : e.size != null
                            ? `${e.size} lines`
                            : ""}
                      </td>
                    </tr>
                  ))}
                  {visibleEntries(tree.entries, fileFilter).length === 0 ? (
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
          )}
        </Panel>

        <Panel
          className="flush"
          title={file ? file.path : "Viewer"}
          sub={file?.language ?? (fileBusy ? "loading…" : "select a file")}
        >
          <RepoFileViewer
            key={`${file?.path ?? "none"}:${file?.ref ?? selectedRef}`}
            file={file}
            fileBusy={fileBusy}
            highlight={
              file?.path === requestedFile
                ? { start: highlightStart, end: highlightEnd }
                : emptyHighlight
            }
            selectedRef={selectedRef}
            onShowIndexedSnapshot={() => selectRef("")}
          />
        </Panel>
      </div>

      <div className="mt">
        <Suspense fallback={null}>
          <RepositoryFreshnessSection client={client} repoId={id} />
        </Suspense>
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

function visibleEntries<T extends { readonly name: string }>(
  entries: readonly T[],
  filter: string,
): readonly T[] {
  const needle = filter.trim().toLowerCase();
  if (needle === "") return entries;
  return entries.filter((e) => e.name.toLowerCase().includes(needle));
}

function parentPath(filePath: string): string {
  const idx = filePath.lastIndexOf("/");
  return idx > 0 ? filePath.slice(0, idx) : "";
}

function parseLineParam(value: string | null): number | null {
  if (value === null) return null;
  const line = Number(value);
  return Number.isInteger(line) && line > 0 ? line : null;
}
