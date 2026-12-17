// pages/admin/adminFormat.ts
// Small shared formatting helpers for the admin panels. Kept in one place so
// every panel renders timestamps, opaque IDs, and role presets identically.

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

// isZeroTimestamp detects Go's zero time.Time ("0001-01-01T00:00:00Z") and
// pre-epoch sentinel timestamps so they never render as "12/31/1, 7:03:58 PM".
export function isZeroTimestamp(iso: string | undefined): boolean {
  if (!iso) return true;
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() <= 1;
}

// fmt renders an ISO timestamp in the local locale, or an em dash for an
// absent, zero-value, or unparseable timestamp. Never throws.
export function fmt(iso: string | undefined): string {
  if (isZeroTimestamp(iso)) return "—";
  try {
    return new Date(iso!).toLocaleString();
  } catch {
    return "—";
  }
}

// fmtRelative renders a concise human-readable relative timestamp ("just now",
// "14m ago", "2d ago") for recent dates, falling back to a short date string
// for older timestamps and "—" for absent/zero dates.
export function fmtRelative(iso: string | undefined, nowMs: number = Date.now()): string {
  if (isZeroTimestamp(iso)) return "—";
  try {
    const d = new Date(iso!);
    const diffSec = Math.floor((nowMs - d.getTime()) / 1000);
    if (diffSec < 0 || diffSec > 30 * 86_400) {
      return d.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
    }
    if (diffSec < 60) return "just now";
    const diffMin = Math.floor(diffSec / 60);
    if (diffMin < 60) return `${diffMin}m ago`;
    const diffHr = Math.floor(diffMin / 60);
    if (diffHr < 24) return `${diffHr}h ago`;
    return `${Math.floor(diffHr / 24)}d ago`;
  } catch {
    return "—";
  }
}

// shortId truncates long opaque backend IDs (e.g. pc_334b…a6526) for subtle
// metadata pills while preserving short human IDs unchanged.
export function shortId(id: string | undefined): string {
  if (!id) return "—";
  if (id.length <= 18) return id;
  return `${id.slice(0, 8)}…${id.slice(-5)}`;
}

// dash renders a value or an em dash when it is absent/empty.
export function dash(value: string | undefined): string {
  return value && value.length > 0 ? value : "—";
}

// truncatedNote renders the "showing first N" hint when a list response was
// truncated by the backend, or an empty string otherwise.
export function truncatedNote(truncated: boolean, shown: number): string {
  return truncated ? `Showing first ${shown} (results truncated by the server).` : "";
}
