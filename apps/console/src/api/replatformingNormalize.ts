// api/replatformingNormalize.ts
// Wire -> console model normalizers for the Go replatforming routes (#12820),
// split out of replatforming.ts to keep both files under the size cap.
import type {
  ReplatformingBlastRadiusSummary,
  ReplatformingImportCandidate,
  ReplatformingOwnerCandidate,
  ReplatformingOwnership,
  ReplatformingOwnershipPacket,
  ReplatformingPlan,
  ReplatformingPlanItem,
  ReplatformingReadiness,
  ReplatformingRollupBucket,
  ReplatformingRollups,
  ReplatformingSafetyGate,
  ReplatformingWaveSummary,
} from "./replatforming";
import type {
  ReplatformingBlastRadiusSummaryWire,
  ReplatformingImportCandidateWire,
  ReplatformingOwnerCandidateWire,
  ReplatformingOwnershipPacketWire,
  ReplatformingOwnershipWire,
  ReplatformingPlanItemWire,
  ReplatformingPlanWire,
  ReplatformingReadinessWire,
  ReplatformingRollupBucketWire,
  ReplatformingRollupsWire,
  ReplatformingSafetyGateWire,
  ReplatformingWaveSummaryWire,
} from "./replatformingWireTypes";

export function normalizeRollups(wire: ReplatformingRollupsWire): ReplatformingRollups {
  return {
    dimensions: {
      account: normalizeBuckets(wire.dimensions?.account),
      environment: normalizeBuckets(wire.dimensions?.environment),
      service: normalizeBuckets(wire.dimensions?.service),
    },
    limit: wire.limit ?? 100,
    nextOffset: wire.next_offset ?? null,
    offset: wire.offset ?? 0,
    readinessTotals: normalizeReadiness(wire.readiness_totals),
    rollupFindingsCount: wire.rollup_findings_count ?? 0,
    sourceStateTotals: wire.source_state_totals ?? {},
    story: str(wire.story),
    totalFindingsCount: wire.total_findings_count ?? 0,
    truncated: wire.truncated ?? false,
  };
}

function normalizeBuckets(
  wire: readonly ReplatformingRollupBucketWire[] | undefined,
): ReplatformingRollupBucket[] {
  return (wire ?? []).map((bucket) => ({
    key: str(bucket.key, "unattributed"),
    readiness: normalizeReadiness(bucket.readiness),
    sourceStateCounts: bucket.source_state_counts ?? {},
    total: bucket.total ?? 0,
  }));
}

function normalizeReadiness(wire: ReplatformingReadinessWire | undefined): ReplatformingReadiness {
  return {
    importReady: wire?.import_ready ?? 0,
    needsReview: wire?.needs_review ?? 0,
    refused: wire?.refused ?? 0,
  };
}

export function normalizePlan(wire: ReplatformingPlanWire): ReplatformingPlan {
  const plan = wire.plan;
  return {
    blastRadiusSummaries: (wire.blast_radius_summaries ?? []).map(normalizeBlastRadiusSummary),
    items: (plan?.items ?? []).map(normalizePlanItem),
    itemsCount: wire.items_count ?? plan?.items?.length ?? 0,
    limit: wire.limit ?? 100,
    nextOffset: wire.next_offset ?? null,
    nonGoals: plan?.non_goals ?? [],
    offset: wire.offset ?? 0,
    readyImportCount: wire.ready_import_count ?? 0,
    refusedImportCount: wire.refused_import_count ?? 0,
    story: str(wire.story),
    totalFindingsCount: wire.total_findings_count ?? 0,
    truncated: wire.truncated ?? false,
    waveSummaries: (wire.wave_summaries ?? []).map(normalizeWaveSummary),
  };
}

function normalizePlanItem(wire: ReplatformingPlanItemWire): ReplatformingPlanItem {
  return {
    blastRadiusGroup: str(wire.blast_radius_group),
    importCandidate: normalizeImportCandidate(wire.import_candidate),
    itemId: str(wire.item_id, "item"),
    ownerCandidates: (wire.owner_candidates ?? []).map(normalizeOwnerCandidate),
    provider: str(wire.provider),
    resourceType: str(wire.resource_type),
    safetyGate: normalizeSafetyGate(wire.safety_gate),
    sourceState: str(wire.source_state, "unknown"),
    stableId: str(wire.stable_id),
    waveId: str(wire.wave_id),
  };
}

function normalizeImportCandidate(
  wire: ReplatformingImportCandidateWire | undefined,
): ReplatformingImportCandidate {
  return {
    refusalReasons: wire?.refusal_reasons ?? [],
    status: str(wire?.status, "unknown"),
  };
}

function normalizeOwnerCandidate(
  wire: ReplatformingOwnerCandidateWire,
): ReplatformingOwnerCandidate {
  return {
    ambiguityReasons: wire.ambiguity_reasons ?? [],
    confidence: str(wire.confidence),
    kind: str(wire.kind),
    value: str(wire.value),
  };
}

function normalizeSafetyGate(
  wire: ReplatformingSafetyGateWire | undefined,
): ReplatformingSafetyGate {
  return {
    outcome: str(wire?.outcome),
    refusedActions: wire?.refused_actions ?? [],
    reviewRequired: wire?.review_required ?? false,
  };
}

function normalizeWaveSummary(wire: ReplatformingWaveSummaryWire): ReplatformingWaveSummary {
  return {
    itemCount: wire.item_count ?? 0,
    order: wire.order ?? 0,
    waveId: str(wire.wave_id),
  };
}

function normalizeBlastRadiusSummary(
  wire: ReplatformingBlastRadiusSummaryWire,
): ReplatformingBlastRadiusSummary {
  return {
    groupId: str(wire.group_id),
    itemCount: wire.item_count ?? 0,
    severity: str(wire.severity),
  };
}

export function normalizeOwnership(wire: ReplatformingOwnershipWire): ReplatformingOwnership {
  return {
    ambiguousCount: wire.ambiguous_count ?? 0,
    limit: wire.limit ?? 100,
    nextOffset: wire.next_offset ?? null,
    offset: wire.offset ?? 0,
    packets: (wire.ownership_packets ?? []).map(normalizeOwnershipPacket),
    packetsCount: wire.packets_count ?? wire.ownership_packets?.length ?? 0,
    rejectedCount: wire.rejected_count ?? 0,
    story: str(wire.story),
    totalFindingsCount: wire.total_findings_count ?? 0,
    truncated: wire.truncated ?? false,
    unattributedCount: wire.unattributed_count ?? 0,
  };
}

function normalizeOwnershipPacket(
  wire: ReplatformingOwnershipPacketWire,
): ReplatformingOwnershipPacket {
  return {
    freshnessState: str(wire.freshness?.state, "fresh"),
    itemId: str(wire.item_id, "packet"),
    missingEvidence: wire.missing_evidence ?? [],
    ownerCandidates: (wire.owner_candidates ?? []).map(normalizeOwnerCandidate),
    provider: str(wire.provider),
    safetyGate: normalizeSafetyGate(wire.safety_gate),
    sourceState: str(wire.source_state, "unknown"),
    stableId: str(wire.stable_id),
  };
}

export function str(...values: readonly (string | undefined)[]): string {
  return values.find((value) => value !== undefined && value.trim().length > 0)?.trim() ?? "";
}
