// pages/images/ImagesIdentityInspector.tsx
// Row detail inspector for a selected reducer container-image identity fact,
// surfacing source revision provenance, clickable service links, workloads,
// source layers, missing evidence, and a pivot back to OCI Inventory.

import { Link } from "react-router";

import { ImagesInspectorShell, ImagesTokenList } from "./ImagesShared";
import type { ImagesWorkbenchTab } from "./imagesTabState";
import type { ImageIdentityRow } from "../../api/imageWorkbench";

// Reducer container-image identity facts carry entity_keys with a leading
// "service:" prefix, while /service-report/{name} resolves bare service names.
function serviceReportName(rawServiceId: string): string {
  const trimmed = rawServiceId.trim();
  if (trimmed.startsWith("service:")) return trimmed.slice("service:".length).trim();
  return trimmed;
}

export function ImagesIdentityInspector({
  onClose,
  onPivot,
  row,
}: {
  readonly onClose: () => void;
  readonly onPivot: (
    tab: ImagesWorkbenchTab,
    patch: Readonly<Record<string, string | null>>,
  ) => void;
  readonly row: ImageIdentityRow;
}): React.JSX.Element {
  return (
    <ImagesInspectorShell
      actions={
        row.digest ? (
          <button
            className="btn-ghost"
            onClick={() =>
              onPivot("inventory", {
                digest: row.digest,
                repository_id: null,
                tag: null,
                image_ref: null,
                source_repository_id: null,
                outcome: null,
              })
            }
            type="button"
          >
            View in OCI inventory
          </button>
        ) : undefined
      }
      kicker="Reducer image identity detail"
      onClose={onClose}
      testId="images-identity-inspector"
      title={row.identityId}
    >
      <div>
        <dt>Digest</dt>
        <dd className="mono">{row.digest || "—"}</dd>
      </div>
      <div>
        <dt>OCI repository ID</dt>
        <dd className="mono">{row.repositoryId || "—"}</dd>
      </div>
      <div>
        <dt>Source revision &amp; provenance</dt>
        <dd className="mono">
          {[row.sourceRevision, row.sourceRevisionProvenance].filter(Boolean).join(" · ") || "—"}
        </dd>
      </div>
      <div>
        <dt>Reason</dt>
        <dd>{row.reason || "No reason returned."}</dd>
      </div>
      <div>
        <dt>Services</dt>
        <dd>
          {row.serviceIds.length === 0 ? (
            <span className="t-mut">none</span>
          ) : (
            <span className="images-link-list">
              {row.serviceIds.map((svc) => {
                const name = serviceReportName(svc);
                return name !== "" ? (
                  <Link
                    className="mono"
                    key={svc}
                    to={`/service-report/${encodeURIComponent(name)}`}
                  >
                    {name}
                  </Link>
                ) : (
                  <span className="mono" key={svc}>
                    {svc}
                  </span>
                );
              })}
            </span>
          )}
        </dd>
      </div>
      <div>
        <dt>Workloads</dt>
        <dd>
          <ImagesTokenList raw values={row.workloadIds} />
        </dd>
      </div>
      <div>
        <dt>Source repositories</dt>
        <dd>
          <ImagesTokenList raw values={row.sourceRepositoryIds} />
        </dd>
      </div>
      <div>
        <dt>Source layers &amp; missing evidence</dt>
        <dd>
          <ImagesTokenList
            values={row.missingEvidence.length > 0 ? row.missingEvidence : row.sourceLayers}
          />
        </dd>
      </div>
      <div>
        <dt>Evidence fact IDs</dt>
        <dd className="mono">{row.evidenceFactIds.join(", ") || "—"}</dd>
      </div>
    </ImagesInspectorShell>
  );
}
