// pages/repositories/RepositoryGroupCard.tsx
// One repository group on the Groups view. The first REPOSITORY_CHIP_LIMIT
// repositories show by default; larger groups expose a toggle so every
// repository stays reachable instead of being silently cut off.
import { useState } from "react";
import { Link } from "react-router";

import { groupEvidenceNote, type RepoGroup } from "./repositoryGrouping";
import { Badge } from "../../components/atoms";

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
        {visible.map((repo) => (
          <Link key={repo.id} className="repo-chip" to={repositorySourcePath(repo.id)}>
            <span>{repo.name}</span>
            <Badge tone={repo.isDependency ? "neutral" : "teal"}>
              {repo.isDependency ? "dep" : "src"}
            </Badge>
          </Link>
        ))}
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
