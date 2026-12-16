// pages/replatforming/ReplatformingOwnershipTab.tsx
// Tab 3 (lazy): unmanaged-resource ownership packets from
// POST /api/v0/replatforming/ownership-packets (#12820). Every owner,
// repository, module, service, and environment value is a candidate, never a
// confirmed owner; missing evidence is listed per packet.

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
import { loadReplatformingOwnership, REPLATFORMING_PATHS } from "../../api/replatforming";
import { Panel, StatTile } from "../../components/atoms";
import { fmt } from "../../console/types";
import { formatLabel, shortStableId } from "../replatformingPageModel";

export function ReplatformingOwnershipTab({
  applied,
  client,
  offset,
  onPageOffset,
  reloadKey,
}: ReplatformingTabProps): React.JSX.Element {
  const section = useReplatformingSection({
    applied,
    client,
    fallbackError: "failed to load replatforming ownership packets",
    load: loadReplatformingOwnership,
    offset,
    reloadKey,
  });
  const ownership = section.page?.data ?? null;

  return (
    <div className="replatforming-tab-body" data-testid="replatforming-ownership-tab">
      <div className="grid g-4">
        <StatTile
          color="var(--violet)"
          label="Ownership packets"
          sub="candidate owners, this page"
          value={ownership ? fmt(ownership.packetsCount) : "—"}
        />
        <StatTile
          color="var(--med)"
          label="Ambiguous"
          sub="competing candidates"
          value={ownership ? fmt(ownership.ambiguousCount) : "—"}
        />
        <StatTile
          color="var(--ember)"
          label="Unattributed"
          sub="no candidate"
          value={ownership ? fmt(ownership.unattributedCount) : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Refused"
          sub="safety gate"
          value={ownership ? fmt(ownership.rejectedCount) : "—"}
        />
      </div>

      <div className="mt">
        <Panel
          action={section.page ? <TruthSummary truth={section.page.truth} /> : undefined}
          sub={`POST ${REPLATFORMING_PATHS.ownership} · candidates, missing evidence, safety gates`}
          title="Ownership packets"
        >
          <ReplatformingSectionBody
            loadingLabel="Loading bounded ownership packets..."
            section={section}
          >
            {(page) => {
              const data = page.data;
              return (
                <div className="replatforming-section">
                  <p>{data.story || "No ownership packet story returned."}</p>
                  <ZeroFindingsNote total={data.totalFindingsCount} />
                  <div className="replatforming-readiness">
                    <Readiness label="Packets" value={data.packetsCount} />
                    <Readiness label="Ambiguous" value={data.ambiguousCount} />
                    <Readiness label="Unattributed" value={data.unattributedCount} />
                    <Readiness label="Refused" value={data.rejectedCount} />
                  </div>
                  <div className="replatforming-packets">
                    {data.packets.map((packet) => (
                      <div key={packet.itemId}>
                        <CellStack title={packet.itemId} sub={shortStableId(packet.stableId)} />
                        <div className="replatforming-candidates">
                          <StatusPill value={packet.sourceState} />
                          {packet.ownerCandidates.map((candidate) => (
                            <span key={`${packet.itemId}:${candidate.kind}:${candidate.value}`}>
                              <small>{formatLabel(candidate.kind)}</small>
                              {candidate.value}
                            </span>
                          ))}
                          {packet.ownerCandidates.length === 0 ? <span>no candidates</span> : null}
                        </div>
                        <div className="replatforming-gaps">
                          {packet.missingEvidence.map((gap) => (
                            <span key={gap}>{formatLabel(gap)}</span>
                          ))}
                          {packet.missingEvidence.length === 0 ? (
                            <span>no missing evidence</span>
                          ) : null}
                        </div>
                      </div>
                    ))}
                    {data.packets.length === 0 ? (
                      <p className="empty">No ownership packets returned.</p>
                    ) : null}
                  </div>
                  <ReplatformingPager
                    busy={section.loading}
                    onPageOffset={onPageOffset}
                    window={{
                      limit: data.limit,
                      nextOffset: data.nextOffset,
                      offset: data.offset,
                      returned: data.packetsCount,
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
