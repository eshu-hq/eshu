// pages/replatforming/ReplatformingPlansTab.tsx
// Tab 2 (lazy): migration packet items, import candidates, waves, and refusal
// reasons from POST /api/v0/replatforming/plans (#12820). Read-only planning:
// the plan's own non_goals are shown verbatim, nothing here executes.

import type { ReplatformingTabProps } from "./ReplatformingRollupsTab";
import {
  CellStack,
  Readiness,
  ReplatformingPager,
  ReplatformingSectionBody,
  StatusPill,
  TruthSummary,
  ZeroFindingsNote,
} from "./ReplatformingSectionChrome";
import { useReplatformingSection } from "./useReplatformingSection";
import {
  loadReplatformingPlan,
  REPLATFORMING_PATHS,
  type ReplatformingPlanItem,
} from "../../api/replatforming";
import { Panel, StatTile } from "../../components/atoms";
import { fmt } from "../../console/types";
import { classToken, formatLabel, shortStableId } from "../replatformingPageModel";

export function ReplatformingPlansTab({
  applied,
  client,
  offset,
  onPageOffset,
  reloadKey,
}: ReplatformingTabProps): React.JSX.Element {
  const section = useReplatformingSection({
    applied,
    client,
    fallbackError: "failed to load replatforming plan",
    load: loadReplatformingPlan,
    offset,
    reloadKey,
  });
  const plan = section.page?.data ?? null;

  return (
    <div className="replatforming-tab-body" data-testid="replatforming-plans-tab">
      <div className="grid g-4">
        <StatTile
          color="var(--teal)"
          label="Findings"
          sub="exact total for scope"
          value={plan ? fmt(plan.totalFindingsCount) : "—"}
        />
        <StatTile
          color="var(--violet)"
          label="Packet items"
          sub="this page"
          value={plan ? fmt(plan.itemsCount) : "—"}
        />
        <StatTile
          color="var(--blue)"
          label="Ready imports"
          sub="planning only"
          value={plan ? fmt(plan.readyImportCount) : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Refused imports"
          sub="safety gate"
          value={plan ? fmt(plan.refusedImportCount) : "—"}
        />
      </div>

      <div className="mt">
        <Panel
          action={section.page ? <TruthSummary truth={section.page.truth} /> : undefined}
          sub={`POST ${REPLATFORMING_PATHS.plan} · import candidates and refusal reasons`}
          title="Migration packet"
        >
          <ReplatformingSectionBody
            loadingLabel="Loading the bounded replatforming plan..."
            section={section}
          >
            {(page) => {
              const data = page.data;
              return (
                <div className="replatforming-section">
                  <p>{data.story || "No migration packet story returned."}</p>
                  <ZeroFindingsNote total={data.totalFindingsCount} />
                  <div className="replatforming-readiness">
                    <Readiness label="Ready imports" value={data.readyImportCount} />
                    <Readiness label="Refused imports" value={data.refusedImportCount} />
                    <Readiness label="Packet items" value={data.itemsCount} />
                  </div>
                  {data.waveSummaries.length > 0 ? (
                    <div className="replatforming-buckets">
                      <strong>Waves</strong>
                      {data.waveSummaries.map((wave) => (
                        <span key={wave.waveId}>
                          {wave.order}. {wave.waveId} <b>{fmt(wave.itemCount)}</b>
                        </span>
                      ))}
                    </div>
                  ) : null}
                  {data.nonGoals.length > 0 ? (
                    <ul aria-label="Plan non-goals" className="replatforming-non-goals">
                      {data.nonGoals.map((goal) => (
                        <li key={goal}>{goal}</li>
                      ))}
                    </ul>
                  ) : null}
                  <div className="replatforming-table-wrap">
                    <table className="tbl replatforming-table">
                      <thead>
                        <tr>
                          <th>Resource</th>
                          <th>Source state</th>
                          <th>Import</th>
                          <th>Wave</th>
                        </tr>
                      </thead>
                      <tbody>
                        {data.items.map((item) => (
                          <PlanRow item={item} key={item.itemId} />
                        ))}
                        {data.items.length === 0 ? (
                          <tr>
                            <td className="empty" colSpan={4}>
                              No migration packet items returned.
                            </td>
                          </tr>
                        ) : null}
                      </tbody>
                    </table>
                  </div>
                  <ReplatformingPager
                    busy={section.loading}
                    onPageOffset={onPageOffset}
                    window={{
                      limit: data.limit,
                      nextOffset: data.nextOffset,
                      offset: data.offset,
                      returned: data.itemsCount,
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

function PlanRow({ item }: { readonly item: ReplatformingPlanItem }): React.JSX.Element {
  const refusalReason = item.importCandidate.refusalReasons[0] ?? "";
  return (
    <tr>
      <td>
        <CellStack title={item.resourceType || item.itemId} sub={shortStableId(item.stableId)} />
      </td>
      <td>
        <StatusPill value={item.sourceState} />
      </td>
      <td>
        <span
          className={`replatforming-import replatforming-import-${classToken(item.importCandidate.status)}`}
        >
          {formatLabel(item.importCandidate.status)}
        </span>
        {refusalReason ? (
          <span className="replatforming-reason">{formatLabel(refusalReason)}</span>
        ) : null}
      </td>
      <td>
        <CellStack
          title={item.waveId || "unassigned"}
          sub={`Gate: ${formatLabel(item.safetyGate.outcome || "unspecified")}`}
        />
      </td>
    </tr>
  );
}
