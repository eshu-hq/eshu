// pages/catalog/CatalogCardGrid.tsx
// Bento card grid view for Catalog Inventory, giving operators a scannable
// visual alternative to the dense table without losing repository links,
// severity counts, truth chips, or click-to-open service navigation.

import { Link } from "react-router";

import { Badge, FreshDot, TruthChip } from "../../components/atoms";
import {
  SEVERITY_COLOR,
  type FindingRow,
  type ServiceRow,
  type Severity,
} from "../../console/types";

export interface CatalogCardGridProps {
  readonly findings: readonly FindingRow[];
  readonly inRouter: boolean;
  readonly onOpenService?: (name: string) => void;
  readonly rows: readonly ServiceRow[];
}

export function isUnlinkedService(s: ServiceRow): boolean {
  return s.ownershipStatus === "unlinked" || (!s.repo && !s.repoId);
}

export function tierTone(tier: string | undefined): "crit" | "ember" | "neutral" | "violet" {
  if (!tier) return "neutral";
  const t = tier.toLowerCase();
  if (t === "tier-1" || t === "1") return "crit";
  if (t === "tier-2" || t === "2") return "ember";
  if (t === "library" || t === "lib") return "violet";
  return "neutral";
}

export function countSeverities(
  name: string,
  findings: readonly FindingRow[],
): Partial<Record<Severity, number>> {
  const counts: Partial<Record<Severity, number>> = {};
  const lower = name.toLowerCase();
  for (const f of findings) {
    if (f.entity.toLowerCase() !== lower) continue;
    for (const label of f.labels ?? []) {
      const s = label.toLowerCase() as Severity;
      if (s in SEVERITY_COLOR) {
        counts[s] = (counts[s] ?? 0) + 1;
        break;
      }
    }
  }
  return counts;
}

const SEV_ORDER: readonly Severity[] = ["critical", "high", "medium", "low", "info"];

export function CatalogSeverityBar({
  counts,
}: {
  readonly counts: Partial<Record<Severity, number>>;
}): React.JSX.Element | null {
  const segments = SEV_ORDER.filter((s) => (counts[s] ?? 0) > 0);
  if (segments.length === 0) return null;
  return (
    <span className="catalog-sev-bar">
      {segments.map((s) => (
        <span
          key={s}
          className="catalog-sev-chip"
          style={{ background: SEVERITY_COLOR[s] }}
          title={`${counts[s]} ${s}`}
        >
          {counts[s]}
        </span>
      ))}
    </span>
  );
}

export function CatalogCardGrid({
  findings,
  inRouter,
  onOpenService,
  rows,
}: CatalogCardGridProps): React.JSX.Element {
  if (rows.length === 0) {
    return <p className="inline-state">No catalog entries from this source.</p>;
  }

  return (
    <div className="catalog-card-grid" role="region" aria-label="Catalog cards">
      {rows.map((s) => {
        const counts = countSeverities(s.name, findings);
        const activeSevs = SEV_ORDER.filter((sev) => (counts[sev] ?? 0) > 0);
        const envCount = s.environments.length;
        const repoHref = s.repoId ? `/repositories/${encodeURIComponent(s.repoId)}/source` : null;
        return (
          <article
            key={s.id}
            className="catalog-service-card"
            onClick={() => onOpenService?.(s.name)}
          >
            <div className="catalog-card-head">
              <div className="catalog-card-title-col">
                <button
                  type="button"
                  className="catalog-card-name"
                  onClick={(e) => {
                    e.stopPropagation();
                    onOpenService?.(s.name);
                  }}
                >
                  {s.name}
                </button>
                <div className="catalog-card-repo mono">
                  {isUnlinkedService(s) ? (
                    <Badge tone="warn">Unlinked</Badge>
                  ) : repoHref ? (
                    inRouter ? (
                      <Link to={repoHref} onClick={(e) => e.stopPropagation()}>
                        {s.repo || s.repoId}
                      </Link>
                    ) : (
                      <a href={repoHref} onClick={(e) => e.stopPropagation()}>
                        {s.repo || s.repoId}
                      </a>
                    )
                  ) : (
                    <span>{s.repo}</span>
                  )}
                </div>
              </div>
              <div className="catalog-card-badges">
                {s.tier ? <Badge tone={tierTone(s.tier)}>{s.tier}</Badge> : null}
                <Badge>{s.kind}</Badge>
              </div>
            </div>

            <div className="catalog-card-meta">
              {s.language ? <Badge tone="neutral">{s.language}</Badge> : null}
              {s.domain ? <Badge tone="neutral">{s.domain}</Badge> : null}
              {envCount > 0 ? (
                <span className="t-mut">{`${envCount} ${envCount === 1 ? "env" : "envs"}`}</span>
              ) : null}
              {s.instanceCount !== undefined ? (
                <span className="t-mut">{`${s.instanceCount} inst`}</span>
              ) : null}
            </div>

            <div className="catalog-card-foot">
              <div className="catalog-card-sevs">
                {activeSevs.length > 0 ? (
                  activeSevs.map((sev) => (
                    <span
                      key={sev}
                      className="catalog-sev-chip"
                      style={{ background: SEVERITY_COLOR[sev] }}
                      title={`${counts[sev]} ${sev}`}
                    >
                      {counts[sev]}
                    </span>
                  ))
                ) : (
                  <span className="t-mut">No findings</span>
                )}
              </div>
              <div className="catalog-card-truth">
                <TruthChip
                  level={
                    s.truth === "fallback"
                      ? "inferred"
                      : s.truth === "derived"
                        ? "derived"
                        : "exact"
                  }
                />
                <FreshDot
                  state={
                    s.freshness === "building"
                      ? "lagging"
                      : s.freshness === "stale" || s.freshness === "unavailable"
                        ? "stale"
                        : "fresh"
                  }
                />
              </div>
            </div>
          </article>
        );
      })}
    </div>
  );
}
