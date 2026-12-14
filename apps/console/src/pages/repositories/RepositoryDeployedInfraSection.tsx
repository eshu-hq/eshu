// pages/repositories/RepositoryDeployedInfraSection.tsx
// Deployed infrastructure traced from one repository (#12804), over
// GET /api/v0/repositories/{repo_id}/deployed-infrastructure with its opaque
// keyset cursor. Next follows next_cursor only; a truncated page WITHOUT a
// cursor means a per-leg candidate bound fired (partial result), so it shows a
// notice instead of a dead Next button. Previous replays visited cursors;
// Retry re-reads the same cursor; a failed page clears its rows.
import { useState } from "react";

import {
  ConnectionUnavailable,
  LoadingState,
  PagerRow,
  RetryErrorBar,
} from "./RepositoryPagerParts";
import { usePageHistory } from "./usePageHistory";
import type { EshuApiClient } from "../../api/client";
import { loadDeployedInfraPage } from "../../api/repositoryWorkbench";
import { Badge } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export const DEPLOYED_INFRA_PAGE_SIZE = 25;

const KIND_LABEL = {
  cloud_resource: "cloud",
  terraform_state_resource: "tf state",
  dns_record: "dns",
} as const;

export function RepositoryDeployedInfraSection({
  client,
  repositoryId,
}: {
  readonly client?: EshuApiClient;
  readonly repositoryId: string;
}): React.JSX.Element {
  const [retry, setRetry] = useState(0);
  const pages = usePageHistory(repositoryId, "");
  const cursor = pages.token;
  const enabled = client !== undefined && repositoryId !== "";
  const res = useAsyncResource(
    async (signal) =>
      client
        ? loadDeployedInfraPage(
            client,
            repositoryId,
            { limit: DEPLOYED_INFRA_PAGE_SIZE, cursor },
            { signal },
          )
        : null,
    [client, repositoryId, cursor, retry],
    {
      enabled,
      fallbackError: "Failed to load deployed infrastructure.",
      initialLoading: enabled,
      resetDataOnReload: true,
    },
  );
  const page = res.data?.data ?? null;
  const items = page?.items ?? [];
  const partial = page !== null && page.truncated && page.nextCursor === "";
  if (!client) return <ConnectionUnavailable />;

  return (
    <div className="repo-tab-body" data-testid="repository-deployed-infra-section">
      {page?.summary ? (
        <p className="t-mut repo-subcell">
          {page.summary.totalItems}
          {page.summary.totalIsLowerBound ? "+" : ""} matched · {page.summary.cloudResourceCount}{" "}
          cloud · {page.summary.terraformStateResourceCount} tf state ·{" "}
          {page.summary.dnsRecordCount} dns
        </p>
      ) : null}
      {res.error !== null ? (
        <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />
      ) : null}
      {res.loading && items.length === 0 && res.error === null ? (
        <LoadingState message="Loading deployed infrastructure…" />
      ) : (
        <div className="table-scroll">
          <table className="tbl">
            <thead>
              <tr>
                <th>Resource</th>
                <th>Kind</th>
                <th>Provider / Region</th>
                <th>Environment</th>
              </tr>
            </thead>
            <tbody>
              {items.map((item) => (
                <tr key={item.uid}>
                  <td className="t-name">
                    <span className="mono">{item.name || item.uid}</span>
                    {item.resourceType || item.recordType ? (
                      <span className="t-mut repo-subcell">
                        {" "}
                        {item.resourceType || item.recordType}
                      </span>
                    ) : null}
                  </td>
                  <td>
                    <Badge tone={item.kind === "dns_record" ? "violet" : "teal"}>
                      {KIND_LABEL[item.kind]}
                    </Badge>
                  </td>
                  <td className="mono repo-subcell">
                    {[item.provider, item.region].filter((part) => part !== "").join(" / ") || "—"}
                  </td>
                  <td className="mono repo-subcell">{item.environment || "—"}</td>
                </tr>
              ))}
              {items.length === 0 && !res.loading && res.error === null ? (
                <tr>
                  <td className="empty" colSpan={4}>
                    No deployed infrastructure traced from this repository.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      )}
      {partial ? (
        <p className="t-mut repo-subcell" role="note">
          Partial result: a candidate bound was reached, so more items may exist than this page
          shows.
        </p>
      ) : null}
      {page !== null && page.partialReasons.length > 0 ? (
        <p className="t-mut repo-subcell">Partial: {page.partialReasons.join(", ")}</p>
      ) : null}
      <PagerRow
        label="Deployed infrastructure pagination"
        summary={`Page ${pages.depth + 1}`}
        canPrevious={pages.depth > 0}
        canNext={page !== null && page.nextCursor !== ""}
        busy={res.loading}
        onPrevious={pages.previous}
        onNext={() => {
          if (page !== null && page.nextCursor !== "") pages.next(page.nextCursor);
        }}
      />
    </div>
  );
}
