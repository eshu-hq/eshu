// api/sbomWorkbenchNormalize.ts
// Wire-response normalization, error extraction, and caller-abort detection
// for the 4 Go supply-chain SBOM workbench endpoints (#12782).

import { EshuEnvelopeError } from "./envelope";
import type {
  SbomAttachmentCountData,
  SbomAttachmentCountWire,
  SbomAttachmentDetailRow,
  SbomAttachmentInventoryData,
  SbomAttachmentInventoryWire,
  SbomAttachmentsListWire,
  SbomAttachmentsPageData,
  SbomComponentCatalogRow,
  SbomComponentEvidenceItem,
  SbomComponentsListWire,
  SbomComponentsPageData,
  SbomDependencyRelationshipItem,
  SbomExternalReferenceItem,
  SbomSlsaMaterialItem,
  SbomSlsaProvenance,
} from "./sbomWorkbenchTypes";

export function nonEmpty(value: string | undefined): string {
  return value === undefined ? "" : value.trim();
}

export function clampInt(
  value: number | undefined,
  fallback: number,
  min: number,
  max: number,
): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

export function isCallerAbort(err: unknown, signal?: AbortSignal): boolean {
  if (signal?.aborted) return true;
  if (!(err instanceof Error)) return false;
  return err.name === "AbortError" && signal !== undefined && signal.aborted;
}

export function extractSbomWorkbenchError(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError) return err.message;
  if (err instanceof Error && err.message.trim() !== "") return err.message.trim();
  return fallback;
}

function asStr(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function asNum(value: unknown, fallback = 0): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function asBool(value: unknown): boolean {
  return value === true;
}

function asStrList(value: unknown): readonly string[] {
  if (!Array.isArray(value)) return [];
  const out: string[] = [];
  for (const item of value) {
    if (typeof item === "string" && item.trim() !== "") out.push(item.trim());
  }
  return out;
}

function asRecordList(value: unknown): readonly Record<string, unknown>[] {
  if (!Array.isArray(value)) return [];
  const out: Record<string, unknown>[] = [];
  for (const item of value) {
    if (item !== null && typeof item === "object" && !Array.isArray(item)) {
      out.push(item as Record<string, unknown>);
    }
  }
  return out;
}

function asNumberMap(value: unknown): Readonly<Record<string, number>> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return {};
  const out: Record<string, number> = {};
  for (const [key, raw] of Object.entries(value as Record<string, unknown>)) {
    if (typeof raw === "number" && Number.isFinite(raw)) out[key] = raw;
  }
  return out;
}

function asStringMap(value: unknown): Readonly<Record<string, string>> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return {};
  const out: Record<string, string> = {};
  for (const [key, raw] of Object.entries(value as Record<string, unknown>)) {
    if (typeof raw === "string" && raw.trim() !== "") out[key] = raw.trim();
  }
  return out;
}

export function normalizeSbomAttachmentCount(
  wire: SbomAttachmentCountWire,
): SbomAttachmentCountData {
  return {
    totalAttachments: asNum(wire.total_attachments),
    byAttachmentStatus: asNumberMap(wire.by_attachment_status),
    byArtifactKind: asNumberMap(wire.by_artifact_kind),
    scope: asStringMap(wire.scope),
    missingEvidence: asStrList(wire.missing_evidence),
  };
}

export function normalizeSbomAttachmentInventory(
  wire: SbomAttachmentInventoryWire,
): SbomAttachmentInventoryData {
  const buckets = asRecordList(wire.buckets)
    .map((raw) => ({
      dimension: asStr(raw.dimension),
      value: asStr(raw.value),
      count: asNum(raw.count),
    }))
    .filter((b) => b.value !== "");
  const nextOffsetRaw = wire.next_offset;
  const nextOffset =
    typeof nextOffsetRaw === "number" && Number.isFinite(nextOffsetRaw) ? nextOffsetRaw : null;
  return {
    buckets,
    count: asNum(wire.count, buckets.length),
    limit: asNum(wire.limit, 100),
    offset: asNum(wire.offset, 0),
    groupBy: asStr(wire.group_by) || "subject_digest",
    truncated: asBool(wire.truncated),
    nextOffset,
    scope: asStringMap(wire.scope),
  };
}

function normalizeComponentEvidence(raw: Record<string, unknown>): SbomComponentEvidenceItem {
  return {
    componentId: asStr(raw.component_id),
    name: asStr(raw.name),
    version: asStr(raw.version),
    purl: asStr(raw.purl),
    cpe: asStr(raw.cpe),
    factId: asStr(raw.fact_id),
  };
}

function normalizeDependencyRel(raw: Record<string, unknown>): SbomDependencyRelationshipItem {
  return {
    fromComponentId: asStr(raw.from_component_id),
    toComponentId: asStr(raw.to_component_id),
    relationshipType: asStr(raw.relationship_type),
    relationshipOrigin: asStr(raw.relationship_origin),
    factId: asStr(raw.fact_id),
  };
}

function normalizeExternalRef(raw: Record<string, unknown>): SbomExternalReferenceItem {
  return {
    componentId: asStr(raw.component_id),
    referenceType: asStr(raw.reference_type),
    referenceUrl: asStr(raw.reference_url),
    referenceLocator: asStr(raw.reference_locator),
    factId: asStr(raw.fact_id),
  };
}

function normalizeSlsaMaterial(raw: Record<string, unknown>): SbomSlsaMaterialItem {
  return {
    uri: asStr(raw.uri),
    digest: asStringMap(raw.digest),
  };
}

function normalizeSlsaProvenance(raw: Record<string, unknown>): SbomSlsaProvenance | null {
  const predicateType = asStr(raw.slsa_provenance_predicate_type);
  const builderId = asStr(raw.slsa_provenance_builder_id);
  const configSourceUri = asStr(raw.slsa_provenance_config_source_uri);
  const configSourceEntryPoint = asStr(raw.slsa_provenance_config_source_entry_point);
  const configSourceDigest = asStringMap(raw.slsa_provenance_config_source_digest);
  const materials = asRecordList(raw.slsa_provenance_materials).map(normalizeSlsaMaterial);
  const materialCount = asNum(raw.slsa_provenance_material_count, materials.length);
  const materialsTruncated =
    asBool(raw.slsa_provenance_materials_truncated) || materialCount > materials.length;
  if (
    predicateType === "" &&
    builderId === "" &&
    configSourceUri === "" &&
    configSourceEntryPoint === "" &&
    Object.keys(configSourceDigest).length === 0 &&
    materials.length === 0 &&
    materialCount === 0
  ) {
    return null;
  }
  return {
    predicateType,
    builderId,
    configSourceUri,
    configSourceEntryPoint,
    configSourceDigest,
    materials,
    materialCount,
    materialsTruncated,
  };
}

function normalizeAttachmentRow(raw: Record<string, unknown>): SbomAttachmentDetailRow {
  const components = asRecordList(raw.component_evidence).map(normalizeComponentEvidence);
  const componentCount = Math.max(asNum(raw.component_count), components.length);
  const dependencyRelationships = asRecordList(raw.dependency_relationships).map(
    normalizeDependencyRel,
  );
  const dependencyRelationshipCount = Math.max(
    asNum(raw.dependency_relationship_count),
    dependencyRelationships.length,
  );
  const externalReferences = asRecordList(raw.external_references).map(normalizeExternalRef);
  const externalReferenceCount = Math.max(
    asNum(raw.external_reference_count),
    externalReferences.length,
  );
  const warningSummaries = asStrList(raw.warning_summaries);
  const warningSummaryCount = Math.max(asNum(raw.warning_summary_count), warningSummaries.length);

  return {
    attachmentId: asStr(raw.attachment_id),
    subjectDigest: asStr(raw.subject_digest),
    documentId: asStr(raw.document_id),
    documentDigest: asStr(raw.document_digest),
    attachmentStatus: asStr(raw.attachment_status),
    parseStatus: asStr(raw.parse_status),
    verificationStatus: asStr(raw.verification_status),
    verificationPolicy: asStr(raw.verification_policy),
    artifactKind: asStr(raw.artifact_kind),
    format: asStr(raw.format),
    specVersion: asStr(raw.spec_version),
    reason: asStr(raw.reason),
    attachmentScope: asStr(raw.attachment_scope),
    canonicalWrites: asNum(raw.canonical_writes),
    componentCount,
    components,
    componentEvidenceTruncated:
      asBool(raw.component_evidence_truncated) || componentCount > components.length,
    dependencyRelationships,
    dependencyRelationshipCount,
    dependencyRelationshipsTruncated:
      asBool(raw.dependency_relationships_truncated) ||
      dependencyRelationshipCount > dependencyRelationships.length,
    externalReferences,
    externalReferenceCount,
    externalReferencesTruncated:
      asBool(raw.external_references_truncated) ||
      externalReferenceCount > externalReferences.length,
    slsaProvenance: normalizeSlsaProvenance(raw),
    repositoryIds: asStrList(raw.repository_ids),
    workloadIds: asStrList(raw.workload_ids),
    serviceIds: asStrList(raw.service_ids),
    warningSummaries,
    warningSummaryCount,
    warningSummariesTruncated:
      asBool(raw.warning_summaries_truncated) || warningSummaryCount > warningSummaries.length,
    evidenceFactIds: asStrList(raw.evidence_fact_ids),
    missingEvidence: asStrList(raw.missing_evidence),
    sourceFreshness: asStr(raw.source_freshness),
    sourceConfidence: asStr(raw.source_confidence),
  };
}

export function normalizeSbomAttachmentsList(
  wire: SbomAttachmentsListWire,
): SbomAttachmentsPageData {
  const attachments = asRecordList(wire.attachments).map(normalizeAttachmentRow);
  let nextAfterAttachmentId: string | null = null;
  if (
    wire.next_cursor !== null &&
    typeof wire.next_cursor === "object" &&
    !Array.isArray(wire.next_cursor)
  ) {
    const id = asStr((wire.next_cursor as Record<string, unknown>).after_attachment_id);
    if (id !== "") nextAfterAttachmentId = id;
  }
  return {
    attachments,
    count: asNum(wire.count, attachments.length),
    limit: asNum(wire.limit, 25),
    truncated: asBool(wire.truncated),
    nextAfterAttachmentId,
    missingEvidence: asStrList(wire.missing_evidence),
  };
}

function normalizeComponentRow(raw: Record<string, unknown>): SbomComponentCatalogRow {
  return {
    scopeId: asStr(raw.scope_id),
    documentId: asStr(raw.document_id),
    componentKey: asStr(raw.component_key),
    factId: asStr(raw.fact_id),
    componentId: asStr(raw.component_id),
    purl: asStr(raw.purl),
    packageName: asStr(raw.package_name),
    ecosystem: asStr(raw.ecosystem),
    version: asStr(raw.version),
    licenses: asStrList(raw.licenses),
    packageId: asStr(raw.package_id),
    cpe: asStr(raw.cpe),
    componentType: asStr(raw.component_type),
    dependencyScope: asStr(raw.dependency_scope),
    supplierName: asStr(raw.supplier_name),
    subjectDigest: asStr(raw.subject_digest),
    repositoryIds: asStrList(raw.repository_ids),
    workloadIds: asStrList(raw.workload_ids),
    observedAt: asStr(raw.observed_at),
  };
}

export function normalizeSbomComponentsList(wire: SbomComponentsListWire): SbomComponentsPageData {
  const components = asRecordList(wire.components).map(normalizeComponentRow);
  const rawCursor = asStr(wire.next_cursor);
  return {
    components,
    count: asNum(wire.count, components.length),
    limit: asNum(wire.limit, 50),
    truncated: asBool(wire.truncated),
    nextCursor: rawCursor !== "" ? rawCursor : null,
  };
}
