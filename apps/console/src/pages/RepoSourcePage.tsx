// pages/RepoSourcePage.tsx
// File-tree + code-viewer for a repository, wired to the merged tree (#1431,
// keyset-paged #12743) and content (#1432) endpoints plus source-backed
// branch refs (#1433). No fabricated tree, refs, or contents.
//
// Zero raw effects (#12804): every read goes through useAsyncResource, which
// owns cancellation (AbortSignal) and stale-response suppression. Each result
// is tagged with the scope it was read for, so a render between a scope change
// and the next read never shows the previous repository's, ref's, or page's
// rows. The tree reads exactly one bounded page per view and pages with the
// server's keyset cursor (Previous replays the visited-cursor history).
import { lazy, Suspense, useState } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import {
  loadRepoBranches,
  loadRepoFile,
  loadRepoSourceMeta,
  loadRepoTreePage,
  type RepoFile,
  type RepoTreePage,
  type TreeEntry,
} from "../api/repoSource";
import { repoSourceConflict, type RepoSourceConflict } from "../api/repoSourceConflict";
import { Panel } from "../components/atoms";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { fmt } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import { emptyHighlight, RepoFileViewer } from "./repositories/RepoFileViewer";
import { RepoSourceHeader } from "./repositories/RepoSourceHeader";
import { RepoSourceTreePanel } from "./repositories/RepoSourceTreePanel";
import { usePageHistory } from "./repositories/usePageHistory";
import "./repositories.css";
import "./repositories/repositoriesWorkbench.css";
import "./liveInventory.css";

export { sourceSnapshotLabel } from "./repositories/RepoSourceHeader";

// RepositoryFreshnessSection (issue #5143) is lazy-loaded so its code and the
// repositoryFreshness adapter ship in their own chunk.
const RepositoryFreshnessSection = lazy(() => import("./repositories/RepositoryFreshnessSection"));

const LIVE_CONNECTION_REQUIRED = "requires a live connection";

type TreeRead =
  | { readonly scope: string; readonly kind: "ok"; readonly tree: RepoTreePage }
  | {
      readonly scope: string;
      readonly kind: "error";
      readonly message: string;
      readonly conflict: RepoSourceConflict | null;
    };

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
  const [fileFilter, setFileFilter] = useState("");
  const [treeRetry, setTreeRetry] = useState(0);
  // Opening a file (URL ?path=) moves the tree to its directory; a new
  // repository starts from its own root. Synced during render instead of in
  // an effect, so the tree read never fires for the stale directory first.
  const [synced, setSynced] = useState({ id, requestedFile });
  if (synced.id !== id || synced.requestedFile !== requestedFile) {
    const nextDir = requestedFile !== "" ? parentPath(requestedFile) : synced.id !== id ? "" : path;
    setSynced({ id, requestedFile });
    if (nextDir !== path || synced.id !== id) {
      setPath(nextDir);
      setFileFilter("");
    }
  }

  const canLoad = client !== undefined && id !== "";
  const treeScope = JSON.stringify([id, path, selectedRef, langFilter]);
  const treePages = usePageHistory(treeScope, "");
  const treeReadScope = `${treeScope}|${treePages.token}`;

  const metaRes = useAsyncResource(
    async (signal) =>
      client ? { id, meta: await loadRepoSourceMeta(client, id, { signal }) } : null,
    [client, id],
    {
      enabled: canLoad,
      fallbackError: "Failed to load repository metadata.",
      resetDataOnReload: true,
    },
  );
  const meta = metaRes.data?.id === id ? metaRes.data.meta : null;

  const branchesRes = useAsyncResource(
    async (signal) =>
      client ? { id, branches: await loadRepoBranches(client, id, { signal }) } : null,
    [client, id],
    { enabled: canLoad, fallbackError: "failed", resetDataOnReload: true },
  );
  const branches = branchesRes.data?.id === id ? branchesRes.data.branches : null;
  const branchesErr = !client ? LIVE_CONNECTION_REQUIRED : (branchesRes.error ?? "");

  const treeRes = useAsyncResource<TreeRead | null>(
    async (signal) => {
      if (!client) return null;
      try {
        const tree = await loadRepoTreePage(
          client,
          id,
          { path, ref: selectedRef, language: langFilter, cursor: treePages.token },
          { signal },
        );
        return { scope: treeReadScope, kind: "ok", tree };
      } catch (e: unknown) {
        // The 409 ref-conflict notice needs the typed error, which the hook's
        // string error would lose, so the fetcher resolves to a tagged union.
        return {
          scope: treeReadScope,
          kind: "error",
          message: e instanceof Error ? e.message : "failed",
          conflict: repoSourceConflict(e),
        };
      }
    },
    [client, treeReadScope, treeRetry],
    { enabled: canLoad, fallbackError: "failed", resetDataOnReload: true },
  );
  const treeRead = treeRes.data?.scope === treeReadScope ? treeRes.data : null;
  const tree = treeRead?.kind === "ok" ? treeRead.tree : null;
  const treeConflict = treeRead?.kind === "error" ? treeRead.conflict : null;
  const treeErr = !client
    ? LIVE_CONNECTION_REQUIRED
    : treeRead?.kind === "error"
      ? treeRead.message
      : (treeRes.error ?? "");

  const fileScope = JSON.stringify([id, requestedFile, selectedRef]);
  const fileEnabled = client !== undefined && requestedFile !== "";
  const fileRes = useAsyncResource<{ scope: string; file: RepoFile } | null>(
    async (signal) =>
      client
        ? {
            scope: fileScope,
            file: await loadRepoFile(client, id, requestedFile, selectedRef, { signal }),
          }
        : null,
    [client, fileScope],
    { enabled: fileEnabled, fallbackError: "failed", resetDataOnReload: true },
  );
  const file = fileRes.data?.scope === fileScope ? fileRes.data.file : null;
  const fileBusy = fileEnabled && file === null;

  function goToPath(nextPath: string): void {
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

  function openEntry(entry: TreeEntry): void {
    if (entry.type === "dir") goToPath(entry.path);
    else openFile(entry.path);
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

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "src-files",
      kicker: "Indexed files",
      value: meta && meta.fileCount !== null ? fmt(meta.fileCount) : "—",
      sub: !client
        ? "disconnected"
        : meta && meta.languages.length > 0
          ? `${meta.languages.length} language${meta.languages.length === 1 ? "" : "s"}`
          : "file count pending",
      tone: meta && meta.fileCount !== null ? "teal" : "neutral",
    },
    {
      id: "src-branches",
      kicker: "Branches",
      value: branches ? branches.branches.length : "—",
      sub: !client
        ? "disconnected"
        : branchesErr
          ? "refs unavailable"
          : branches?.complete === false
            ? "truncated list"
            : branches?.defaultBranch
              ? `default ${branches.defaultBranch}`
              : "source-backed refs",
      tone: !client ? "neutral" : branchesErr ? "crit" : branches ? "violet" : "neutral",
    },
    {
      id: "src-entries",
      kicker: "Directory entries",
      value: tree ? tree.entries.length : "—",
      sub: !client
        ? "disconnected"
        : treeErr
          ? "tree unavailable"
          : path
            ? `in /${path}`
            : "repository root",
      tone: !client ? "neutral" : treeErr ? "crit" : tree ? "teal" : "neutral",
    },
    {
      id: "src-viewer",
      kicker: "Open file",
      value: !client
        ? "—"
        : file
          ? file.language || "Selected"
          : requestedFile
            ? "Loading"
            : "None",
      sub: !client
        ? "disconnected"
        : file
          ? `${fmt(file.size)} bytes`
          : requestedFile
            ? "reading file content"
            : "choose a file to inspect",
      tone: !client ? "neutral" : file ? "ember" : "neutral",
    },
  ];

  return (
    <div className="page repo-source-page">
      <RepoSourceHeader
        repositoryLabel={meta?.name ?? id}
        meta={meta}
        branches={branches}
        branchesErr={branchesErr}
        treeRef={tree?.ref ?? ""}
        treeConflict={treeConflict}
        selectedRef={selectedRef}
        onSelectRef={selectRef}
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Repository source posture" tiles={postureTiles} />
      </div>

      <div className="explorer-filters repo-source-crumbs">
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

      <div className="grid repo-source-grid">
        <RepoSourceTreePanel
          tree={tree}
          treeErr={treeErr}
          treeConflict={treeConflict}
          loading={treeRes.loading}
          selectedRef={selectedRef}
          requestedFile={requestedFile}
          langFilter={langFilter}
          repoLanguages={meta?.languages ?? []}
          fileFilter={fileFilter}
          pageDepth={treePages.depth}
          onFileFilter={setFileFilter}
          onSelectLanguage={selectLanguage}
          onOpenEntry={openEntry}
          onShowIndexedSnapshot={() => selectRef("")}
          onRetry={() => setTreeRetry((n) => n + 1)}
          onPreviousPage={treePages.previous}
          onNextPage={treePages.next}
        />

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

function parentPath(filePath: string): string {
  const idx = filePath.lastIndexOf("/");
  return idx > 0 ? filePath.slice(0, idx) : "";
}

function parseLineParam(value: string | null): number | null {
  if (value === null) return null;
  const line = Number(value);
  return Number.isInteger(line) && line > 0 ? line : null;
}
