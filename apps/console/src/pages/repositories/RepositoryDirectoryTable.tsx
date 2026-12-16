// pages/repositories/RepositoryDirectoryTable.tsx
// Table view of the Repository Directory (#12804): renders one client-side
// window (DIRECTORY_PAGE_SIZE rows) of the already filtered, catalog-backed
// list. The panel title and every count stay on the full filtered set; only
// the rendered rows are windowed, so a 900-row catalog never mounts 900 rows.
import { PagerRow } from "./RepositoryPagerParts";
import type { RepoListItem } from "../../api/repoCatalog";
import { repoInfraFamilies, repoPlatforms, repoRole } from "../../api/repoCatalog";
import { Badge, Panel } from "../../components/atoms";

export const DIRECTORY_PAGE_SIZE = 50;

export function RepositoryDirectoryTable({
  rows,
  page,
  activeSelected,
  emptyText,
  onSelect,
  onPage,
}: {
  readonly rows: readonly RepoListItem[];
  readonly page: number;
  readonly activeSelected: string | null;
  readonly emptyText: string;
  readonly onSelect: (id: string) => void;
  readonly onPage: (page: number) => void;
}): React.JSX.Element {
  const pageCount = Math.max(1, Math.ceil(rows.length / DIRECTORY_PAGE_SIZE));
  const start = page * DIRECTORY_PAGE_SIZE;
  const windowRows = rows.slice(start, start + DIRECTORY_PAGE_SIZE);
  return (
    <Panel
      className="flush"
      title={`${rows.length} repositories`}
      sub="live · catalog-backed, client-windowed"
    >
      <div
        aria-label="Repository directory table"
        className="repo-table-scroll"
        role="region"
        tabIndex={0}
      >
        <table className="tbl repo-table">
          <thead>
            <tr>
              <th>Repository</th>
              <th>Role / Platform</th>
              <th>Kind</th>
            </tr>
          </thead>
          <tbody>
            {windowRows.map((r) => (
              <tr
                key={r.id}
                className={activeSelected === r.id ? "is-sel" : undefined}
                onClick={() => onSelect(r.id)}
              >
                <td className="t-name">
                  <span className="repo-cell-name">{r.name}</span>
                  {r.repoSlug !== "" ? (
                    <span className="repo-cell-slug mono">{r.repoSlug}</span>
                  ) : null}
                </td>
                <td>
                  <RolePlatformCell repo={r} />
                </td>
                <td>
                  <KindBadge repo={r} />
                </td>
              </tr>
            ))}
            {rows.length === 0 ? (
              <tr>
                <td colSpan={3} className="empty">
                  {emptyText}
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
      <PagerRow
        label="Repository directory pagination"
        summary={`Rows ${rows.length === 0 ? 0 : start + 1}–${start + windowRows.length} of ${rows.length}`}
        canPrevious={page > 0}
        canNext={page < pageCount - 1}
        busy={false}
        onPrevious={() => onPage(page - 1)}
        onNext={() => onPage(page + 1)}
      />
    </Panel>
  );
}

function RolePlatformCell({ repo }: { readonly repo: RepoListItem }): React.JSX.Element {
  const platforms = repoPlatforms(repo);
  const infraFamilies = repoInfraFamilies(repo);
  if (platforms.length === 0 && infraFamilies.length === 0) {
    return <Badge tone="neutral">{repoRole(repo)}</Badge>;
  }
  return (
    <span className="repo-cell-badges">
      {platforms.map((platform) => (
        <Badge key={platform} tone="teal">
          {platform}
        </Badge>
      ))}
      {infraFamilies.map((family) => (
        <Badge key={family} tone="violet">
          {family}
        </Badge>
      ))}
    </span>
  );
}

function KindBadge({ repo }: { readonly repo: RepoListItem }): React.JSX.Element {
  if (repo.isDependency) return <Badge tone="neutral">dependency</Badge>;
  const role = repoRole(repo);
  if (role === "service") return <Badge tone="teal">service</Badge>;
  if (role === "iac") return <Badge tone="violet">iac</Badge>;
  return <Badge tone="teal">source</Badge>;
}
