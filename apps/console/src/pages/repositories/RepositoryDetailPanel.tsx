// pages/repositories/RepositoryDetailPanel.tsx
// Body of the Grid view's "Repository detail" panel. Lazy-loaded from
// RepositoriesPage.tsx (like RepositoryFreshnessChip) so the story rendering
// ships in its own chunk instead of growing the eagerly loaded main bundle.
// Everything shown comes from RepoDetail (GET .../stats and .../story); empty
// sections are omitted and a failed or partial story read is called out.
import { RouterSafeLink } from "./RouterSafeLink";
import type { RepoDetail } from "../../api/repoCatalog";
import { Badge, StatTile } from "../../components/atoms";

// safeRemoteUrl returns the URL only when it parses as http(s). Anything else
// (javascript:, data:, relative text) must never become an anchor href.
export function safeRemoteUrl(raw: string): string | null {
  try {
    const url = new URL(raw);
    return url.protocol === "http:" || url.protocol === "https:" ? url.href : null;
  } catch {
    return null;
  }
}

export function RepositoryDetailPanel({
  detail,
  onOpenService,
}: {
  readonly detail: RepoDetail;
  readonly onOpenService?: (name: string) => void;
}): React.JSX.Element {
  const remote = safeRemoteUrl(detail.remoteUrl);
  return (
    <>
      <div className="grid g-2">
        <StatTile
          label="Files"
          value={detail.stats.fileCount ?? "—"}
          color="var(--teal)"
          sub={detail.stats.coverageState}
        />
        <StatTile
          label="Entities"
          value={detail.stats.entityCount ?? "—"}
          color="var(--blue)"
          sub={`${detail.stats.entityTypes.length} types`}
        />
      </div>
      {detail.limitations.length > 0 ? (
        <div className="repo-partial-read" role="status">
          <strong>Partial read</strong>
          <ul className="plain-list">
            {detail.limitations.map((limitation) => (
              <li key={limitation} className="t-mut">
                {limitation}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {detail.story ? <p className="repo-story t-mut">{detail.story}</p> : null}
      {detail.dependencyCount !== null ? (
        <p className="t-mut mono repo-dependency-line">
          {detail.dependencyCount} dependency link{detail.dependencyCount === 1 ? "" : "s"}
        </p>
      ) : null}
      {detail.workloads.length > 0 ? (
        <>
          <div className="section-label" style={{ marginTop: 14 }}>
            Workloads
          </div>
          <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
            {detail.workloads.map((workload) =>
              onOpenService ? (
                <button
                  key={workload}
                  type="button"
                  className="repo-workload-chip"
                  aria-label={`Open service ${workload}`}
                  onClick={() => onOpenService(workload)}
                >
                  {workload}
                </button>
              ) : (
                <span key={workload} className="repo-workload-chip is-static">
                  {workload}
                </span>
              ),
            )}
          </div>
        </>
      ) : null}
      {detail.platforms.length > 0 || detail.infraFamilies.length > 0 ? (
        <>
          <div className="section-label" style={{ marginTop: 14 }}>
            Platforms &amp; IaC
          </div>
          <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
            {detail.platforms.map((platform) => (
              <Badge key={`platform:${platform}`} tone="teal">
                {platform}
              </Badge>
            ))}
            {detail.infraFamilies.map((family) => (
              <Badge key={`iac:${family}`} tone="violet">
                {family}
              </Badge>
            ))}
          </div>
        </>
      ) : null}
      <div className="section-label" style={{ marginTop: 14 }}>
        Languages
      </div>
      <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
        {detail.stats.languages.length ? (
          detail.stats.languages.map((l) => (
            <Badge key={l} tone="neutral">
              {l}
            </Badge>
          ))
        ) : (
          <span className="t-mut">—</span>
        )}
      </div>
      {detail.highlights.length > 0 ? (
        <>
          <div className="section-label" style={{ marginTop: 14 }}>
            Story highlights
          </div>
          <ul className="plain-list">
            {detail.highlights.slice(0, 8).map((h, i) => (
              <li key={i} className="t-mut">
                {h}
              </li>
            ))}
          </ul>
        </>
      ) : null}
      <div className="row" style={{ marginTop: 14, gap: 8, flexWrap: "wrap" }}>
        <RouterSafeLink
          to={`/repositories/${encodeURIComponent(detail.id)}/source`}
          className="btn-ghost active"
        >
          Browse source →
        </RouterSafeLink>
        <RouterSafeLink
          to={`/dependencies?repo=${encodeURIComponent(detail.id)}`}
          className="btn-ghost"
        >
          Dependency chains →
        </RouterSafeLink>
        <RouterSafeLink to="/code-graph" className="btn-ghost">
          Code graph →
        </RouterSafeLink>
        {remote ? (
          <a href={remote} className="btn-ghost" target="_blank" rel="noopener noreferrer">
            Remote repository ↗
          </a>
        ) : null}
      </div>
    </>
  );
}

export default RepositoryDetailPanel;
