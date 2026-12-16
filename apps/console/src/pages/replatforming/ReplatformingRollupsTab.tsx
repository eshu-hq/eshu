// pages/replatforming/ReplatformingRollupsTab.tsx
// Tab 1 (default): bounded drift and readiness rollups from
// POST /api/v0/replatforming/rollups (#12820). Readiness and bucket counts are
// aggregated over the requested page only (Go limitation text); the tab says
// so whenever the page does not cover every finding.

import {
  BucketGroup,
  Readiness,
  ReplatformingPager,
  ReplatformingSectionBody,
  TruthSummary,
  ZeroFindingsNote,
} from "./ReplatformingSectionChrome";
import { useReplatformingSection } from "./useReplatformingSection";
import type { EshuApiClient } from "../../api/client";
import { loadReplatformingRollups, REPLATFORMING_PATHS } from "../../api/replatforming";
import { Panel, StatTile } from "../../components/atoms";
import { fmt } from "../../console/types";
import type { ReplatformingFormState } from "../ReplatformingFilters";
import { formatLabel } from "../replatformingPageModel";

export interface ReplatformingTabProps {
  readonly applied: ReplatformingFormState;
  readonly client?: EshuApiClient;
  readonly offset: number;
  readonly onPageOffset: (offset: number) => void;
  readonly reloadKey: number;
}

export function ReplatformingRollupsTab({
  applied,
  client,
  offset,
  onPageOffset,
  reloadKey,
}: ReplatformingTabProps): React.JSX.Element {
  const section = useReplatformingSection({
    applied,
    client,
    fallbackError: "failed to load replatforming rollups",
    load: loadReplatformingRollups,
    offset,
    reloadKey,
  });
  const rollups = section.page?.data ?? null;

  return (
    <div className="replatforming-tab-body" data-testid="replatforming-rollups-tab">
      <div className="grid g-4">
        <StatTile
          color="var(--teal)"
          label="Findings"
          sub="exact total for scope"
          value={rollups ? fmt(rollups.totalFindingsCount) : "—"}
        />
        <StatTile
          color="var(--blue)"
          label="Import ready"
          sub="this page"
          value={rollups ? fmt(rollups.readinessTotals.importReady) : "—"}
        />
        <StatTile
          color="var(--med)"
          label="Needs review"
          sub="this page"
          value={rollups ? fmt(rollups.readinessTotals.needsReview) : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Refused"
          sub="safety gate, this page"
          value={rollups ? fmt(rollups.readinessTotals.refused) : "—"}
        />
      </div>

      <div className="mt">
        <Panel
          action={section.page ? <TruthSummary truth={section.page.truth} /> : undefined}
          sub={`POST ${REPLATFORMING_PATHS.rollups} · bounded drift and readiness counts`}
          title="Rollup readiness"
        >
          <ReplatformingSectionBody
            loadingLabel="Loading bounded replatforming rollups..."
            section={section}
          >
            {(page) => {
              const data = page.data;
              const partial = data.truncated || data.offset > 0;
              return (
                <div className="replatforming-section">
                  <p>{data.story || "No rollup story returned."}</p>
                  <ZeroFindingsNote total={data.totalFindingsCount} />
                  {partial ? (
                    <p className="replatforming-partial-note" role="note">
                      Readiness and bucket counts cover this page only (
                      {fmt(data.rollupFindingsCount)} of {fmt(data.totalFindingsCount)} findings).
                      Page through or tighten the scope for a full rollup.
                    </p>
                  ) : null}
                  <div className="replatforming-readiness">
                    <Readiness label="Import ready" value={data.readinessTotals.importReady} />
                    <Readiness label="Needs review" value={data.readinessTotals.needsReview} />
                    <Readiness label="Refused" value={data.readinessTotals.refused} />
                  </div>
                  <BucketGroup title="Accounts" buckets={data.dimensions.account} />
                  <BucketGroup title="Services" buckets={data.dimensions.service} />
                  <BucketGroup title="Environments" buckets={data.dimensions.environment} />
                  <div className="replatforming-buckets">
                    <strong>Source states</strong>
                    {Object.entries(data.sourceStateTotals).map(([state, count]) => (
                      <span key={state}>
                        {formatLabel(state)} <b>{fmt(count)}</b>
                      </span>
                    ))}
                    {Object.keys(data.sourceStateTotals).length === 0 ? (
                      <span>no source states</span>
                    ) : null}
                  </div>
                  <ReplatformingPager
                    busy={section.loading}
                    onPageOffset={onPageOffset}
                    window={{
                      limit: data.limit,
                      nextOffset: data.nextOffset,
                      offset: data.offset,
                      returned: data.rollupFindingsCount,
                      totalFindingsCount: data.totalFindingsCount,
                      truncated: data.truncated,
                    }}
                  />
                </div>
              );
            }}
          </ReplatformingSectionBody>
        </Panel>
      </div>
    </div>
  );
}
