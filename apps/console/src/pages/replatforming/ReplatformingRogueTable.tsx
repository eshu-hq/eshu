// pages/replatforming/ReplatformingRogueTable.tsx
// Paginated concrete rogue / unmanaged cloud resources panel for Tab 1.

import type { RogueResourcesPage, TargetCloud } from "../../api/replatformingPosture";
import { Badge, Panel } from "../../components/atoms";
import { formatAccountDisplay, formatResourceIdentity } from "../../console/identityFormat";
import { fmt } from "../../console/types";
import { RouterSafeLink } from "../repositories/RouterSafeLink";

export interface ReplatformingRogueTableProps {
  readonly draftSearch: string;
  readonly error: string | null;
  readonly loading: boolean;
  readonly offset: number;
  readonly pageSize: number;
  readonly roguePage: RogueResourcesPage | null;
  readonly targetCloud: TargetCloud;
  readonly onDraftSearchChange: (next: string) => void;
  readonly onOffsetChange: (next: number) => void;
  readonly onRetry: () => void;
  readonly onSubmitSearch: () => void;
}

export function ReplatformingRogueTable({
  draftSearch,
  error,
  loading,
  offset,
  pageSize,
  roguePage,
  targetCloud,
  onDraftSearchChange,
  onOffsetChange,
  onRetry,
  onSubmitSearch,
}: ReplatformingRogueTableProps): React.JSX.Element {
  return (
    <Panel
      title={`Rogue / unmanaged cloud resources${roguePage ? ` (${fmt(roguePage.totalCount)} total)` : ""}`}
      sub="Resources observed in cloud accounts with no Terraform, Terragrunt, Crossplane, or Kubernetes management edge"
      action={
        <form
          style={{ display: "flex", gap: 6, alignItems: "center" }}
          onSubmit={(event) => {
            event.preventDefault();
            onSubmitSearch();
          }}
        >
          <input
            aria-label="Search rogue resources"
            className="popover-input"
            onChange={(event) => onDraftSearchChange(event.target.value)}
            placeholder="Filter by name, ID, type, ARN…"
            type="search"
            value={draftSearch}
          />
          <button className="btn ghost" type="submit">
            Filter
          </button>
        </form>
      }
    >
      {error ? (
        <div className="replatforming-wb-error" role="alert">
          <span>{error}</span>
          <button className="btn ghost" onClick={onRetry} type="button">
            Retry
          </button>
        </div>
      ) : loading && !roguePage ? (
        <p className="empty" role="status">
          Loading concrete rogue resources…
        </p>
      ) : roguePage && roguePage.resources.length > 0 ? (
        <>
          <div className="replatforming-table-wrap">
            <table className="tbl replatforming-table">
              <thead>
                <tr>
                  <th>Resource</th>
                  <th>Type</th>
                  <th>Account &amp; Region</th>
                  <th>Target ({targetCloud.toUpperCase()})</th>
                  <th>Effort</th>
                  <th>Inspect</th>
                </tr>
              </thead>
              <tbody>
                {roguePage.resources.map((res) => {
                  const idFmt = formatResourceIdentity({ id: res.resourceId, name: res.name });
                  const acctFmt = formatAccountDisplay(res.accountId, res.accountName);
                  return (
                    <tr key={res.uid || `${res.accountId}:${res.resourceId}`}>
                      <td>
                        <div style={{ fontWeight: 600 }}>{idFmt.primary}</div>
                        {idFmt.secondary ? (
                          <div className="mono t-mut" style={{ fontSize: "0.74rem" }}>
                            {idFmt.secondary}
                          </div>
                        ) : null}
                      </td>
                      <td className="mono">{res.resourceType}</td>
                      <td>
                        <div className="mono">{acctFmt.combined}</div>
                        {res.region ? (
                          <div className="t-mut" style={{ fontSize: "0.74rem" }}>
                            {res.provider} · {res.region}
                          </div>
                        ) : null}
                      </td>
                      <td>{res.targetEquivalent}</td>
                      <td>
                        <Badge
                          tone={
                            res.migrationEffort === "high"
                              ? "warn"
                              : res.migrationEffort === "low"
                                ? "teal"
                                : res.migrationEffort === "medium"
                                  ? "violet"
                                  : "neutral"
                          }
                        >
                          {res.migrationEffort}
                        </Badge>
                      </td>
                      <td>
                        <div style={{ display: "flex", gap: 8 }}>
                          <RouterSafeLink
                            className="rel-edge-link"
                            to={`/cloud?q=${encodeURIComponent(res.resourceId || res.name)}`}
                          >
                            Cloud ↗
                          </RouterSafeLink>
                          <RouterSafeLink
                            className="rel-edge-link"
                            to={`/explorer?q=${encodeURIComponent(res.uid || res.resourceId)}`}
                          >
                            Graph ↗
                          </RouterSafeLink>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <div className="replatforming-pagination">
            <span className="t-mut">
              Showing {offset + 1}–{offset + roguePage.resources.length} of{" "}
              {fmt(roguePage.totalCount)}
            </span>
            <button
              className="btn ghost"
              disabled={offset <= 0 || loading}
              onClick={() => onOffsetChange(Math.max(0, offset - pageSize))}
              type="button"
            >
              Previous
            </button>
            <button
              className="btn ghost"
              disabled={roguePage.nextOffset === null || loading}
              onClick={() => {
                if (roguePage.nextOffset !== null) onOffsetChange(roguePage.nextOffset);
              }}
              type="button"
            >
              Next
            </button>
          </div>
        </>
      ) : (
        <p className="empty">No rogue cloud resources match the current filters.</p>
      )}
    </Panel>
  );
}
