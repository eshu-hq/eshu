// pages/cloud/CloudResourceInspector.tsx
// Dismissible detail panel for one cloud resource. It shows identity, IaC
// ownership (management origin, owning repository, Terraform state address),
// and the server's allowlisted attributes, with a deep link into Graph
// Explorer. It is a non-modal side panel: it takes focus when it opens
// (remounted per resource), and Escape or the close button dismisses it.
import { useCallback, useState } from "react";
import { Link } from "react-router";

import { explorerPath, originTone, repoLabel, repoSourcePath } from "./cloudFamilies";
import type { CloudResourceRow } from "../../api/cloudResources";
import { Badge } from "../../components/atoms";
import { formatAccountDisplay, formatResourceIdentity } from "../../console/identityFormat";

function iacManagementSummary(row: CloudResourceRow): {
  readonly label: string;
  readonly tone: "teal" | "warn" | "violet" | "neutral";
} {
  const origin = row.managementOrigin.trim().toLowerCase();
  const managedBy = (
    row.attributes.managed_by ??
    row.attributes.iac_tool ??
    row.attributes.controller ??
    ""
  )
    .trim()
    .toLowerCase();
  if (managedBy.includes("crossplane") || origin.includes("crossplane")) {
    return { label: "Managed by Crossplane", tone: "teal" };
  }
  if (managedBy.includes("kubernetes") || managedBy.includes("k8s") || origin.includes("k8s")) {
    return { label: "Managed by Kubernetes", tone: "teal" };
  }
  if (managedBy.includes("terragrunt") || origin.includes("terragrunt")) {
    return { label: "Managed by Terragrunt", tone: "teal" };
  }
  if (row.terraformStateAddress || origin === "applied" || origin.includes("terraform")) {
    return { label: "Managed by Terraform", tone: "teal" };
  }
  if (origin === "declared" || row.owningRepoId) {
    return { label: "Declared in IaC", tone: "violet" };
  }
  if (origin === "observed") {
    return { label: "Unmanaged (No IaC observed)", tone: "warn" };
  }
  return { label: "Unknown IaC status", tone: "neutral" };
}

type CopyState = "idle" | "copied" | "failed";

function Field({
  label,
  value,
  mono = false,
}: {
  readonly label: string;
  readonly value: string;
  readonly mono?: boolean;
}): React.JSX.Element {
  return (
    <div className="cloud-field">
      <dt>{label}</dt>
      <dd className={mono ? "mono" : undefined}>{value || "—"}</dd>
    </div>
  );
}

export function CloudResourceInspector({
  row,
  onClose,
}: {
  readonly row: CloudResourceRow;
  readonly onClose: () => void;
}): React.JSX.Element {
  const [copy, setCopy] = useState<CopyState>("idle");
  const focusOnMount = useCallback((node: HTMLElement | null) => node?.focus(), []);
  const attributes = Object.entries(row.attributes);
  const identity = formatResourceIdentity({
    id: row.id,
    instanceProfile: row.attributes.instance_profile_arn ?? row.attributes.instance_profile,
    name: row.name,
  });
  const title = identity.primary;
  const accountDisplay = formatAccountDisplay(
    row.accountId,
    row.attributes.account_name ?? row.attributes.account_alias,
  );
  const iacStatus = iacManagementSummary(row);

  const copyArn = (): void => {
    const clipboard = typeof navigator !== "undefined" ? navigator.clipboard : undefined;
    if (!clipboard || typeof clipboard.writeText !== "function" || row.arn === "") {
      setCopy("failed");
      return;
    }
    try {
      Promise.resolve(clipboard.writeText(row.arn)).then(
        () => setCopy("copied"),
        () => setCopy("failed"),
      );
    } catch {
      setCopy("failed");
    }
  };

  return (
    <aside
      ref={focusOnMount}
      className="cloud-inspector"
      role="dialog"
      aria-modal="false"
      aria-labelledby="cloud-inspector-title"
      tabIndex={-1}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          onClose();
        }
      }}
    >
      <header className="cloud-inspector-head">
        <div>
          <p className="cloud-inspector-kicker mono">{row.resourceType || "cloud resource"}</p>
          <h3 id="cloud-inspector-title">{title}</h3>
        </div>
        <button
          type="button"
          className="drawer-close"
          aria-label="Close resource inspector"
          onClick={onClose}
        >
          ×
        </button>
      </header>
      <dl className="cloud-fields">
        <Field label="Canonical ID" value={row.id} mono />
        <div className="cloud-field">
          <dt>ARN</dt>
          <dd className="mono cloud-arn">
            <span>{row.arn || "—"}</span>
            {row.arn ? (
              <button type="button" className="btn-ghost cloud-copy" onClick={copyArn}>
                {copy === "copied" ? "Copied" : copy === "failed" ? "Copy failed" : "Copy ARN"}
              </button>
            ) : null}
          </dd>
        </div>
        <Field label="Resource type" value={row.resourceType} mono />
        <Field label="Provider" value={row.provider} />
        <Field label="Account" value={accountDisplay.combined} mono />
        <Field label="Region" value={row.region} />
        <Field label="State" value={row.state} />
        <Field
          label="Service"
          value={[row.serviceName, row.serviceKind].filter(Boolean).join(" · ")}
        />
      </dl>

      <h4 className="cloud-inspector-section">IaC &amp; ownership</h4>
      <dl className="cloud-fields">
        <div className="cloud-field">
          <dt>IaC management</dt>
          <dd>
            <Badge tone={iacStatus.tone}>{iacStatus.label}</Badge>
          </dd>
        </div>
        <div className="cloud-field">
          <dt>Management origin</dt>
          <dd>
            {row.managementOrigin ? (
              <Badge tone={originTone(row.managementOrigin)}>{row.managementOrigin}</Badge>
            ) : (
              "—"
            )}
          </dd>
        </div>
        <div className="cloud-field">
          <dt>Owning repository</dt>
          <dd>
            {row.owningRepoId ? (
              <Link to={repoSourcePath(row.owningRepoId)}>{repoLabel(row.owningRepoId)}</Link>
            ) : (
              "—"
            )}
          </dd>
        </div>
        <Field label="Terraform state address" value={row.terraformStateAddress} mono />
      </dl>

      {attributes.length > 0 ? (
        <>
          <h4 className="cloud-inspector-section">Attributes</h4>
          <table className="tbl cloud-attributes">
            <tbody>
              {attributes.map(([key, value]) => (
                <tr key={key}>
                  <th scope="row" className="mono">
                    {key}
                  </th>
                  <td className="mono">{value}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      ) : null}

      <div className="cloud-inspector-actions">
        <Link className="btn-ghost active" to={explorerPath(row.id)}>
          Open in Graph Explorer
        </Link>
      </div>
    </aside>
  );
}
