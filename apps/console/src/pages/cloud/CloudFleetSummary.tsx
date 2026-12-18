// pages/cloud/CloudFleetSummary.tsx
// Fleet summary strip and cross-filter facets for the Resources tab (#12705).
// Totals come from GET /api/v0/cloud/resources/summary for the active filter
// scope, so they describe the whole fleet rather than the page on screen.
// When the summary is unavailable (older server, transient error) the strip
// says so and falls back to counts from the current page, labeled "on this
// page"; it never invents fleet totals and never blocks the table.
import { distinctCount, familyRollups } from "./cloudFamilies";
import { cloudResourceFilter } from "./cloudFilters";
import type { CloudFilterField, CloudFilters } from "./cloudFilters";
import type { EshuApiClient } from "../../api/client";
import type { CloudResourceRow } from "../../api/cloudResources";
import { loadCloudResourceSummary } from "../../api/cloudResourceSummary";
import type {
  CloudResourceSummary,
  CloudResourceSummaryGroupBy,
} from "../../api/cloudResourceSummary";
import { StudioBentoStrip, type StudioBentoTile } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

const FACET_LIMIT = 100;
const FACET_PILLS = 8;

type FacetField = Exclude<CloudFilterField, "managementOrigin" | "q" | "owningRepoId" | "provider">;

const FACETS: ReadonlyArray<{
  readonly groupBy: CloudResourceSummaryGroupBy;
  readonly field: FacetField;
  readonly label: string;
}> = [
  { groupBy: "account_id", field: "accountId", label: "Accounts" },
  { groupBy: "resource_type", field: "resourceType", label: "Resource types" },
  { groupBy: "region", field: "region", label: "Regions" },
];

export interface FleetSummaries {
  readonly byType: CloudResourceSummary;
  readonly byAccount: CloudResourceSummary;
  readonly byRegion: CloudResourceSummary;
}

function summaryFor(
  summaries: FleetSummaries,
  groupBy: CloudResourceSummaryGroupBy,
): CloudResourceSummary {
  if (groupBy === "account_id") return summaries.byAccount;
  if (groupBy === "region") return summaries.byRegion;
  return summaries.byType;
}

// distinctLabel renders a distinct-key count; a truncated summary only lists
// the top groups, so its count is a lower bound.
export function distinctLabel(summary: CloudResourceSummary): string {
  return summary.truncated ? `${summary.groups.length}+` : String(summary.groups.length);
}

export function CloudFleetSummary({
  client,
  filters,
  filterKey,
  pageRows,
  onToggleFilter,
}: {
  readonly client?: EshuApiClient;
  readonly filters: CloudFilters;
  readonly filterKey: string;
  readonly pageRows: readonly CloudResourceRow[] | null;
  readonly onToggleFilter: (field: FacetField, value: string) => void;
}): React.JSX.Element {
  const enabled = Boolean(client);
  const summary = useAsyncResource<FleetSummaries>(
    async () => {
      const api = client as EshuApiClient;
      const scope = cloudResourceFilter(filters);
      const [byType, byAccount, byRegion] = await Promise.all(
        (["resource_type", "account_id", "region"] as const).map((groupBy) =>
          loadCloudResourceSummary(api, { ...scope, groupBy, limit: FACET_LIMIT }),
        ),
      );
      return { byType, byAccount, byRegion };
    },
    [client, filterKey],
    { enabled, initialLoading: enabled, resetDataOnReload: true, fallbackError: "summary failed" },
  );
  const data = summary.data;
  const failed = summary.error !== null;
  const rows = pageRows ?? [];

  const families = data
    ? familyRollups(data.byType.groups.map((g) => ({ resourceType: g.key, count: g.count })))
    : [];
  const pending = summary.loading && data === null;
  const bothUnavailable = failed && pageRows === null;
  const fallbackSub = bothUnavailable ? "API not available" : "on this page";

  const tiles: readonly StudioBentoTile[] = data
    ? [
        {
          id: "resources",
          kicker: "Cloud resources",
          value: fmt(data.byType.total),
          sub: "fleet total in scope",
          tone: "teal",
        },
        {
          id: "accounts",
          kicker: "Accounts",
          value: distinctLabel(data.byAccount),
          sub: "distinct in scope",
          tone: "ember",
        },
        {
          id: "types",
          kicker: "Resource types",
          value: distinctLabel(data.byType),
          sub: `${families.length}${data.byType.truncated ? "+" : ""} families · derived`,
          tone: "teal",
        },
        {
          id: "regions",
          kicker: "Regions",
          value: distinctLabel(data.byRegion),
          sub: "distinct in scope",
          tone: "violet",
        },
      ]
    : [
        {
          id: "resources",
          kicker: "Cloud resources",
          value: pending ? "…" : bothUnavailable ? "—" : String(rows.length),
          sub: pending ? "loading fleet summary" : fallbackSub,
          tone: "teal",
        },
        {
          id: "accounts",
          kicker: "Accounts",
          value: pending
            ? "…"
            : bothUnavailable
              ? "—"
              : String(distinctCount(rows, (r) => r.accountId)),
          sub: pending ? "loading" : fallbackSub,
          tone: "ember",
        },
        {
          id: "types",
          kicker: "Resource types",
          value: pending
            ? "…"
            : bothUnavailable
              ? "—"
              : String(distinctCount(rows, (r) => r.resourceType)),
          sub: pending ? "loading" : fallbackSub,
          tone: "teal",
        },
        {
          id: "regions",
          kicker: "Regions",
          value: pending
            ? "…"
            : bothUnavailable
              ? "—"
              : String(distinctCount(rows, (r) => r.region)),
          sub: pending ? "loading" : fallbackSub,
          tone: "violet",
        },
      ];

  return (
    <section className="cloud-fleet" aria-label="Fleet summary">
      <StudioBentoStrip ariaLabel="Cloud fleet posture" tiles={tiles} />
      {failed ? (
        <p className="cloud-note" role="status">
          {bothUnavailable
            ? `Fleet summary unavailable (${summary.error}).`
            : `Fleet summary unavailable (${summary.error}). Counts above are from the current page only.`}
        </p>
      ) : null}
      {data ? (
        <div className="cloud-facets">
          {FACETS.map((facet) => {
            const groups = summaryFor(data, facet.groupBy).groups.slice(0, FACET_PILLS);
            if (groups.length === 0) return null;
            return (
              <div
                className="cloud-facet"
                key={facet.field}
                role="group"
                aria-label={`${facet.label} facets`}
              >
                <span className="cloud-facet-label">{facet.label}</span>
                {groups.map((group) => {
                  const active = filters[facet.field] === group.key;
                  const unknown = group.key === "unknown";
                  return (
                    <button
                      key={group.key}
                      type="button"
                      className={`cloud-pill${active ? " active" : ""}`}
                      aria-pressed={active}
                      disabled={unknown}
                      title={
                        unknown
                          ? "Resources without a value cannot be filtered"
                          : `Filter by ${group.key}`
                      }
                      onClick={() => onToggleFilter(facet.field, group.key)}
                    >
                      <span className="mono">{group.key}</span>
                      <strong>{fmt(group.count)}</strong>
                    </button>
                  );
                })}
              </div>
            );
          })}
          {families.length > 0 ? (
            <div className="cloud-facet" role="group" aria-label="Resource families">
              <span className="cloud-facet-label">Families</span>
              {families.map((family) => (
                <span key={family.key} className="cloud-pill static">
                  <i style={{ background: family.color }} aria-hidden />
                  {family.label}
                  <strong>
                    {fmt(family.count)}
                    {data.byType.truncated ? "+" : ""}
                  </strong>
                </span>
              ))}
            </div>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}
