// pages/sbom/SbomAttachmentCard.tsx
// Rich provenance, SLSA, component, relationship, external-reference, warning,
// and missing-evidence card for one reducer-owned SBOM/attestation attachment.

import { Link } from "react-router";

import { shortDigest, statusTone, stripServicePrefix } from "./sbomTabState";
import type { SbomAttachmentDetailRow } from "../../api/sbomWorkbench";
import { Badge, FreshDot } from "../../components/atoms";
import { uiFresh } from "../../console/types";

interface SbomAttachmentCardProps {
  readonly att: SbomAttachmentDetailRow;
  readonly inRouter: boolean;
  readonly onBrowseComponents?: (subjectDigest: string) => void;
}

export function SbomAttachmentCard({
  att,
  inRouter,
  onBrowseComponents,
}: SbomAttachmentCardProps): React.JSX.Element {
  return (
    <div className="evidence-card sbom-attachment-card" data-testid="sbom-attachment-card">
      <div className="sbom-card-header">
        <div className="row sbom-badge-row">
          <Badge tone={statusTone(att.attachmentStatus)}>{att.attachmentStatus || "unknown"}</Badge>
          {att.artifactKind ? <Badge tone="neutral">{att.artifactKind}</Badge> : null}
          {att.parseStatus ? <Badge tone="neutral">parse: {att.parseStatus}</Badge> : null}
          {att.verificationStatus ? (
            <Badge tone={att.verificationStatus === "verified" ? "teal" : "warn"}>
              verify: {att.verificationStatus}
            </Badge>
          ) : null}
          {att.format ? (
            <span className="t-mut mono sbom-subcell">
              {att.format}
              {att.specVersion ? ` ${att.specVersion}` : ""}
            </span>
          ) : null}
          {att.sourceFreshness ? (
            <FreshDot
              state={uiFresh(att.sourceFreshness === "active" ? "fresh" : att.sourceFreshness)}
            />
          ) : null}
        </div>

        <div className="sbom-card-actions">
          {att.subjectDigest && onBrowseComponents ? (
            <button
              className="btn-ghost"
              onClick={() => onBrowseComponents(att.subjectDigest)}
              type="button"
            >
              Browse components
            </button>
          ) : null}
          {att.subjectDigest && inRouter ? (
            <Link
              className="btn-ghost"
              to={`/images?tab=identities&digest=${encodeURIComponent(att.subjectDigest)}`}
            >
              Open in Images
            </Link>
          ) : null}
        </div>
      </div>

      <dl className="sbom-kv-grid">
        {att.documentId ? (
          <div>
            <dt>Document ID</dt>
            <dd className="mono">{att.documentId}</dd>
          </div>
        ) : null}
        {att.documentDigest ? (
          <div>
            <dt>Document digest</dt>
            <dd className="mono" title={att.documentDigest}>
              {shortDigest(att.documentDigest)}
            </dd>
          </div>
        ) : null}
        {att.verificationPolicy ? (
          <div>
            <dt>Verification policy</dt>
            <dd className="mono">{att.verificationPolicy}</dd>
          </div>
        ) : null}
        {att.attachmentScope ? (
          <div>
            <dt>Scope &amp; confidence</dt>
            <dd>
              {att.attachmentScope}
              {att.sourceConfidence ? ` · ${att.sourceConfidence}` : ""}
              {att.canonicalWrites > 0 ? ` · ${att.canonicalWrites} writes` : ""}
            </dd>
          </div>
        ) : null}
      </dl>

      <ProvenanceList ids={att.repositoryIds} label="Repositories" />
      <ProvenanceList ids={att.workloadIds} label="Workloads" />
      <ServiceProvenanceList ids={att.serviceIds} inRouter={inRouter} />

      {att.slsaProvenance ? (
        <div className="sbom-subblock" data-testid="sbom-slsa-provenance">
          <div className="section-label">SLSA provenance</div>
          <dl className="sbom-kv-grid">
            {att.slsaProvenance.predicateType ? (
              <div>
                <dt>Predicate</dt>
                <dd className="mono">{att.slsaProvenance.predicateType}</dd>
              </div>
            ) : null}
            {att.slsaProvenance.builderId ? (
              <div>
                <dt>Builder ID</dt>
                <dd className="mono">{att.slsaProvenance.builderId}</dd>
              </div>
            ) : null}
            {att.slsaProvenance.configSourceUri ? (
              <div>
                <dt>Config source</dt>
                <dd className="mono">
                  {att.slsaProvenance.configSourceUri}
                  {att.slsaProvenance.configSourceEntryPoint
                    ? ` (${att.slsaProvenance.configSourceEntryPoint})`
                    : ""}
                </dd>
              </div>
            ) : null}
          </dl>
          {att.slsaProvenance.materials.length > 0 ? (
            <>
              <div className="section-label sbom-nested-label">
                Build materials ({att.slsaProvenance.materialCount}
                {att.slsaProvenance.materialsTruncated ? ", truncated" : ""})
              </div>
              <ul className="plain-list">
                {att.slsaProvenance.materials.slice(0, 5).map((mat, idx) => (
                  <li className="t-mut mono sbom-subcell" key={`${mat.uri}-${idx}`}>
                    {mat.uri || "(unnamed material)"}
                  </li>
                ))}
              </ul>
            </>
          ) : null}
        </div>
      ) : null}

      <div className="section-label sbom-nested-label">
        Components ({att.componentCount}
        {att.componentEvidenceTruncated ? ", bounded preview" : ""})
      </div>
      {att.components.length > 0 ? (
        <ul className="plain-list">
          {att.components.slice(0, 6).map((c, idx) => (
            <li className="t-mut mono sbom-subcell" key={c.componentId || `${c.name}-${idx}`}>
              {c.name}
              {c.version ? `@${c.version}` : ""}
              {c.purl ? ` · ${c.purl}` : c.cpe ? ` · ${c.cpe}` : ""}
            </li>
          ))}
          {att.components.length > 6 ? (
            <li className="t-mut">+{att.components.length - 6} more in preview</li>
          ) : null}
        </ul>
      ) : (
        <span className="t-mut">—</span>
      )}

      {att.dependencyRelationshipCount > 0 ? (
        <div className="sbom-subblock">
          <div className="section-label">
            Dependency relationships ({att.dependencyRelationshipCount}
            {att.dependencyRelationshipsTruncated ? ", truncated" : ""})
          </div>
          <ul className="plain-list">
            {att.dependencyRelationships.slice(0, 4).map((rel, idx) => (
              <li
                className="t-mut mono sbom-subcell"
                key={rel.factId || `${rel.fromComponentId}-${rel.toComponentId}-${idx}`}
              >
                {rel.fromComponentId} {rel.relationshipType || "→"} {rel.toComponentId}
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      {att.externalReferenceCount > 0 ? (
        <div className="sbom-subblock">
          <div className="section-label">
            External references ({att.externalReferenceCount}
            {att.externalReferencesTruncated ? ", truncated" : ""})
          </div>
          <ul className="plain-list">
            {att.externalReferences.slice(0, 4).map((ref, idx) => (
              <li
                className="t-mut mono sbom-subcell"
                key={ref.factId || `${ref.componentId}-${ref.referenceType}-${idx}`}
              >
                {ref.referenceType}: {ref.referenceUrl || ref.referenceLocator || ref.componentId}
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      {att.warningSummaryCount > 0 ? (
        <div className="sbom-subblock">
          <div className="section-label">
            Warnings ({att.warningSummaryCount}
            {att.warningSummariesTruncated ? ", truncated" : ""})
          </div>
          <div className="row sbom-badge-row">
            {att.warningSummaries.map((w) => (
              <Badge key={w} tone="warn">
                {w}
              </Badge>
            ))}
          </div>
        </div>
      ) : null}

      {att.missingEvidence.length > 0 ? (
        <div className="sbom-subblock">
          <div className="section-label">Missing evidence</div>
          <div className="row sbom-badge-row">
            {att.missingEvidence.map((m) => (
              <Badge key={m} tone="warn">
                {m}
              </Badge>
            ))}
          </div>
        </div>
      ) : null}

      {att.reason ? <p className="t-mut sbom-reason-text">{att.reason}</p> : null}
    </div>
  );
}

function ProvenanceList({
  ids,
  label,
}: {
  readonly ids: readonly string[];
  readonly label: string;
}): React.JSX.Element {
  return (
    <div className="row sbom-prov-row">
      <span className="section-label sbom-prov-label">{label}</span>
      {ids.length > 0 ? (
        ids.map((id) => (
          <Badge key={id} tone="neutral">
            {id}
          </Badge>
        ))
      ) : (
        <span className="t-mut">—</span>
      )}
    </div>
  );
}

function ServiceProvenanceList({
  ids,
  inRouter,
}: {
  readonly ids: readonly string[];
  readonly inRouter: boolean;
}): React.JSX.Element {
  return (
    <div className="row sbom-prov-row">
      <span className="section-label sbom-prov-label">Services</span>
      {ids.length > 0 ? (
        ids.map((id) => {
          const bare = stripServicePrefix(id);
          if (inRouter && bare !== "") {
            return (
              <Link
                className="sbom-service-link"
                key={id}
                to={`/service-report/${encodeURIComponent(bare)}`}
              >
                <Badge tone="neutral">{id}</Badge>
              </Link>
            );
          }
          return (
            <Badge key={id} tone="neutral">
              {id}
            </Badge>
          );
        })
      ) : (
        <span className="t-mut">—</span>
      )}
    </div>
  );
}
