// pages/sbom/SbomComponentInspector.tsx
// Inline inspector panel for a selected sbom_components_current row on Tab 3
// (SBOM Components), with pivots to Attachments Explorer and Container Images.

import { Link } from "react-router";

import type { SbomWorkbenchTab } from "./sbomTabState";
import type { SbomComponentCatalogRow } from "../../api/sbomWorkbench";
import { Badge, Panel } from "../../components/atoms";

interface SbomComponentInspectorProps {
  readonly inRouter: boolean;
  readonly inspected: SbomComponentCatalogRow;
  readonly onPivot: (tab: SbomWorkbenchTab, patch: Readonly<Record<string, string | null>>) => void;
}

export function SbomComponentInspector({
  inRouter,
  inspected,
  onPivot,
}: SbomComponentInspectorProps): React.JSX.Element {
  return (
    <Panel
      action={
        <div className="sbom-card-actions">
          {inspected.subjectDigest || inspected.documentId ? (
            <button
              className="btn-ghost"
              onClick={() =>
                onPivot("attachments", {
                  subject_digest: inspected.subjectDigest || null,
                  document_id: inspected.subjectDigest ? null : inspected.documentId,
                })
              }
              type="button"
            >
              Inspect subject attachments
            </button>
          ) : null}
          {inspected.subjectDigest && inRouter ? (
            <Link
              className="btn-ghost"
              to={`/images?tab=identities&digest=${encodeURIComponent(inspected.subjectDigest)}`}
            >
              Open in Images
            </Link>
          ) : null}
        </div>
      }
      sub={inspected.purl || inspected.componentKey}
      title={`Component inspector — ${inspected.packageName || inspected.componentKey}`}
    >
      <div data-testid="sbom-component-inspector">
        <dl className="sbom-kv-grid">
          <div>
            <dt>Package &amp; version</dt>
            <dd className="mono">
              {inspected.packageName || "—"}
              {inspected.version ? `@${inspected.version}` : ""}
            </dd>
          </div>
          <div>
            <dt>Ecosystem &amp; type</dt>
            <dd>
              {inspected.ecosystem || "—"}
              {inspected.componentType ? ` · ${inspected.componentType}` : ""}
              {inspected.dependencyScope ? ` (${inspected.dependencyScope})` : ""}
            </dd>
          </div>
          <div>
            <dt>PURL</dt>
            <dd className="mono">{inspected.purl || "—"}</dd>
          </div>
          <div>
            <dt>CPE</dt>
            <dd className="mono">{inspected.cpe || "—"}</dd>
          </div>
          <div>
            <dt>Document / Scope</dt>
            <dd className="mono">
              {inspected.documentId} · {inspected.scopeId}
            </dd>
          </div>
          <div>
            <dt>Subject digest</dt>
            <dd className="mono">{inspected.subjectDigest || "—"}</dd>
          </div>
          <div>
            <dt>Supplier</dt>
            <dd>{inspected.supplierName || "—"}</dd>
          </div>
          <div>
            <dt>Observed at</dt>
            <dd className="mono">{inspected.observedAt || "—"}</dd>
          </div>
        </dl>
        <div className="row sbom-prov-row">
          <span className="section-label sbom-prov-label">Repositories</span>
          {inspected.repositoryIds.length > 0 ? (
            inspected.repositoryIds.map((r) => (
              <Badge key={r} tone="neutral">
                {r}
              </Badge>
            ))
          ) : (
            <span className="t-mut">—</span>
          )}
        </div>
        <div className="row sbom-prov-row">
          <span className="section-label sbom-prov-label">Workloads</span>
          {inspected.workloadIds.length > 0 ? (
            inspected.workloadIds.map((w) => (
              <Badge key={w} tone="neutral">
                {w}
              </Badge>
            ))
          ) : (
            <span className="t-mut">—</span>
          )}
        </div>
      </div>
    </Panel>
  );
}
