// pages/repositories/RepositoryGroupCard.tsx
// One repository group on the Groups view. The first REPOSITORY_CHIP_LIMIT
// repositories show by default; larger groups expose a toggle so every
// repository stays reachable instead of being silently cut off.
import { useState } from "react";

import { groupEvidenceNote, type RepoGroup } from "./repositoryGrouping";
import { RouterSafeLink } from "./RouterSafeLink";
import { repoPlatforms, repoRole, type RepoListItem } from "../../api/repoCatalog";
import { Badge } from "../../components/atoms";

function repoTileSubtitle(repo: RepoListItem): string {
  const platforms = repoPlatforms(repo);
  if (platforms.length > 0) return platforms.map((platform) => platform.toUpperCase()).join(" · ");
  const role = repoRole(repo);
  if (role === "service") return "service";
  if (role === "iac") return "iac";
  if (role === "library") return "library";
  return "";
}

export const REPOSITORY_CHIP_LIMIT = 8;

export function repositorySourcePath(id: string): string {
  return `/repositories/${encodeURIComponent(id)}/source`;
}

export function RepositoryGroupCard({
  group,
  accent,
}: {
  readonly group: RepoGroup;
  readonly accent: string;
}): React.JSX.Element {
  const [expanded, setExpanded] = useState(false);
  const total = group.repositories.length;
  const collapsible = total > REPOSITORY_CHIP_LIMIT;
  const visible =
    collapsible && !expanded
      ? group.repositories.slice(0, REPOSITORY_CHIP_LIMIT)
      : group.repositories;
  const dependencies = group.repositories.filter((repo) => repo.isDependency).length;
  return (
    <article className="repo-group-card" style={{ "--repo-accent": accent } as React.CSSProperties}>
      <div className="repo-group-head">
        <div className="row">
          <i className="repo-group-dot" />
          <h3>{group.key}</h3>
          <span className="repo-count">{total}</span>
        </div>
        <span className="repo-link-count mono">{dependencies} dependency repos</span>
      </div>
      <div className="repo-chip-grid">
        {visible.map((repo) => {
          const subtitle = repoTileSubtitle(repo);
          return (
            <RouterSafeLink key={repo.id} className="repo-chip" to={repositorySourcePath(repo.id)}>
              <span className="repo-chip-main">
                <span>{repo.name}</span>
                {subtitle !== "" ? <span className="repo-chip-sub">{subtitle}</span> : null}
              </span>
              <Badge tone={repo.isDependency ? "neutral" : "teal"}>
                {repo.isDependency ? "dep" : "src"}
              </Badge>
            </RouterSafeLink>
          );
        })}
      </div>
      {collapsible ? (
        <button
          type="button"
          className="btn-ghost repo-chip-toggle"
          aria-expanded={expanded}
          onClick={() => setExpanded((open) => !open)}
        >
          {expanded ? "Show fewer" : `Show all (${total})`}
        </button>
      ) : null}
      <div className="repo-group-foot">
        <span title={group.reason}>{groupEvidenceNote(group)}</span>
      </div>
    </article>
  );
}
