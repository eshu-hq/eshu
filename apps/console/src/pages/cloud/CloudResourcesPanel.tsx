// pages/cloud/CloudResourcesPanel.tsx
// Resources tab (default) of the Cloud workbench (#12705): fleet summary and
// facets from /cloud/resources/summary, the enriched resource table for one
// keyset page, and the resource inspector. Paging is race-safe: a response
// for a superseded scope or cursor is never shown.
import { useState } from "react";

import { hasActiveCloudFilters } from "./cloudFilters";
import type { CloudFilterField, CloudFilters } from "./cloudFilters";
import { CloudFleetSummary } from "./CloudFleetSummary";
import { CloudLoading, CloudPagerBar } from "./CloudPagerBar";
import { CloudResourceInspector } from "./CloudResourceInspector";
import { CloudResourceTable } from "./CloudResourceTable";
import { useCloudResourcePager } from "./useCloudResourcePager";
import type { EshuApiClient } from "../../api/client";
import type { CloudResourcePage } from "../../api/cloudResources";
import { FreshDot, Panel, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";

export default function CloudResourcesPanel({
  client,
  filters,
  filterKey,
  sourceLabel = "live",
  onToggleFilter,
}: {
  readonly client?: EshuApiClient;
  readonly filters: CloudFilters;
  readonly filterKey: string;
  readonly sourceLabel?: string;
  readonly onToggleFilter: (
    field: Exclude<CloudFilterField, "managementOrigin">,
    value: string,
  ) => void;
}): React.JSX.Element {
  const pager = useCloudResourcePager(client, filters, filterKey);
  const [selection, setSelection] = useState<{
    readonly page: CloudResourcePage | null;
    readonly id: string;
  }>({ page: null, id: "" });
  const page = pager.page;
  const rows = page?.rows ?? [];
  const selectedId = selection.page === page ? selection.id : "";
  const selected = rows.find((row) => row.id === selectedId) ?? null;
  const emptyText = !client
    ? "Connect to an Eshu API to browse cloud resources."
    : pager.error !== null
      ? `Failed to load: ${pager.error}`
      : hasActiveCloudFilters(filters)
        ? "No cloud resources match these filters."
        : "No cloud resources have been indexed yet.";

  return (
    <div className="cloud-resources">
      <CloudFleetSummary
        client={client}
        filters={filters}
        filterKey={filterKey}
        pageRows={page?.rows ?? null}
        onToggleFilter={onToggleFilter}
      />
      <div className={`cloud-workbench${selected ? " has-inspector" : ""}`}>
        <Panel
          className="flush"
          title="Cloud resources"
          sub={`Page ${pager.pageNumber} · grouped by family · ${sourceLabel}`}
          action={
            page ? (
              <div className="row cloud-truth">
                <TruthChip level={uiTruth(page.truth.level)} />
                <FreshDot state={uiFresh(page.truth.freshness)} />
              </div>
            ) : null
          }
        >
          {pager.loading ? (
            <CloudLoading label="Loading cloud resources…" />
          ) : (
            <CloudResourceTable
              rows={rows}
              selectedId={selected?.id ?? ""}
              onSelect={(id) =>
                setSelection((current) =>
                  current.page === page && current.id === id
                    ? { page: null, id: "" }
                    : { page, id },
                )
              }
              emptyText={emptyText}
            />
          )}
        </Panel>
        {selected ? (
          <CloudResourceInspector
            key={selected.id}
            row={selected}
            onClose={() => setSelection({ page: null, id: "" })}
          />
        ) : null}
      </div>
      <CloudPagerBar
        pager={pager}
        count={page?.count ?? null}
        more={page?.truncated ?? false}
        label="Cloud resources"
      />
    </div>
  );
}
