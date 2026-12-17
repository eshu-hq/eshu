// pages/admin/adminFormat.ts
// Small shared formatting helpers for the admin panels. Timestamp and ID
// helpers delegate to the shared Studio formatter so every workbench renders
// zero-dates, relative ages, and truncated IDs identically.

export {
  fmtRelative,
  fmtTimestamp as fmt,
  isZeroTimestamp,
  shortId,
} from "../../components/studio/studioFormat";

export interface BuiltinRoleOption {
  readonly id: string;
  readonly summary: string;
}

export const BUILTIN_ROLES: readonly BuiltinRoleOption[] = [
  { id: "owner", summary: "Full workspace admin, SSO, tokens, and replay" },
  { id: "tenant_admin", summary: "Identity providers, users, roles, and sign-in policy" },
  { id: "operator", summary: "Pipeline health, queue replay, backfill, and status" },
  { id: "developer", summary: "Code graph, service catalog, impact, and search" },
  { id: "security_analyst", summary: "Vulnerabilities, exposure, findings, and SBOM" },
  { id: "sensitive_data_reader", summary: "Read access including sensitive evidence fields" },
  { id: "auditor", summary: "Read-only audit log and compliance evidence bundles" },
];

// dash renders a value or an em dash when it is absent/empty.
export function dash(value: string | undefined): string {
  return value && value.length > 0 ? value : "—";
}

// truncatedNote renders the "showing first N" hint when a list response was
// truncated by the backend, or an empty string otherwise.
export function truncatedNote(truncated: boolean, shown: number): string {
  return truncated ? `Showing first ${shown} (results truncated by the server).` : "";
}
