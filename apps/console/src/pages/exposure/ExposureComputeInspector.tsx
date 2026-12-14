// pages/exposure/ExposureComputeInspector.tsx
// Detail inspector for a selected Compute Exposure Posture resource (#12795).

import { Link } from "react-router";

import { eolStatusTone, exposureTierTone, shortDigest } from "./exposureTabState";
import type { ComputePostureResourceRow } from "../../api/exposureWorkbench";
import { Badge, Panel } from "../../components/atoms";

interface ExposureComputeInspectorProps {
  readonly onClose: () => void;
  readonly resource: ComputePostureResourceRow;
}

export function ExposureComputeInspector({
  onClose,
  resource,
}: ExposureComputeInspectorProps): React.JSX.Element {
  const imageSearch = resource.imageDigest || resource.repositoryName;

  return (
    <div data-testid="exposure-compute-inspector">
      <Panel
        action={
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        }
        sub={`${resource.resourceType} · ${resource.provider}/${resource.sourceService}`}
        title={resource.resourceId || resource.resourceArn}
      >
        <div className="exposure-inspector-badges">
          <Badge tone={exposureTierTone(resource.exposureTier)}>{resource.exposureTier}</Badge>
          <Badge tone={eolStatusTone(resource.eolStatus)}>{resource.eolStatus}</Badge>
          <Badge tone="neutral">{resource.env}</Badge>
          <Badge tone={resource.scanStatus === "ACTIVE" ? "teal" : "warn"}>
            scan: {resource.scanStatus}
          </Badge>
        </div>

        <dl className="exposure-kv">
          <dt>Resource ARN</dt>
          <dd className="mono">{resource.resourceArn || "—"}</dd>

          <dt>Account / Region</dt>
          <dd className="mono">
            {resource.accountId || "—"}
            {resource.accountAlias ? ` (${resource.accountAlias})` : ""} · {resource.region || "—"}
          </dd>

          <dt>Platform</dt>
          <dd className="mono">{resource.platform || "UNKNOWN"}</dd>

          <dt>Exposure source</dt>
          <dd className="mono">{resource.exposureSource || "—"}</dd>

          <dt>Open internet ports</dt>
          <dd>
            {resource.openInternetPorts.length > 0 ? (
              <div className="row exposure-badge-row">
                {resource.openInternetPorts.map((port) => (
                  <Badge key={port} tone={port === 22 || port === 5432 ? "crit" : "warn"}>
                    tcp/{port}
                  </Badge>
                ))}
              </div>
            ) : (
              <span className="t-mut">None observed</span>
            )}
          </dd>

          <dt>Findings by severity</dt>
          <dd className="mono">
            Critical {resource.criticalCount} · High {resource.highCount} · Medium{" "}
            {resource.mediumCount} · Low {resource.lowCount} · Info {resource.informationalCount} (
            {resource.totalFindingsCount} total)
          </dd>

          <dt>Exploitability</dt>
          <dd className="mono">
            {resource.publicExploitCount} public exploit · {resource.criticalWithExploitAndFixCount}{" "}
            critical w/ exploit + fix
          </dd>

          <dt>Fix breakdown</dt>
          <dd className="mono">
            OS update {resource.fixOsUpdate} · Kernel reboot {resource.fixKernelReboot} · App dep{" "}
            {resource.fixAppDep} · No fix yet {resource.noFixYet}
          </dd>

          {resource.imageDigest || resource.repositoryName ? (
            <>
              <dt>Container image</dt>
              <dd className="mono">
                {resource.repositoryName ? `${resource.repositoryName} · ` : ""}
                {resource.imageDigest ? shortDigest(resource.imageDigest) : "—"}
                {resource.imageTags.length > 0 ? ` [${resource.imageTags.join(", ")}]` : ""}
              </dd>
            </>
          ) : null}

          <dt>Scan timestamps</dt>
          <dd className="mono">
            Scanned {resource.lastScannedAt || "—"} · Observed {resource.observedAt || "—"}
            {resource.scanStatusReason ? ` (${resource.scanStatusReason})` : ""}
          </dd>
        </dl>

        <div className="row exposure-inspector-links">
          {imageSearch ? (
            <Link className="btn-ghost" to={`/images?q=${encodeURIComponent(imageSearch)}`}>
              Inspect image in Images
            </Link>
          ) : null}
          <Link
            className="btn-ghost"
            to={`/explorer?q=${encodeURIComponent(resource.resourceId || resource.resourceArn)}`}
          >
            Open in Graph Explorer
          </Link>
        </div>
      </Panel>
    </div>
  );
}
