// components/studio/studioFormat.ts
// Shared formatting utilities for Console Studio surfaces: zero-date guards
// for Go's zero time.Time ("0001-01-01T00:00:00Z"), concise relative
// timestamps, opaque ID truncation, and compact count formatting.

// isZeroTimestamp detects Go's zero time.Time ("0001-01-01T00:00:00Z") and
// pre-epoch sentinel timestamps so unset dates never render as "12/31/1".
export function isZeroTimestamp(iso: string | undefined | null): boolean {
  if (!iso) return true;
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() <= 1;
}

// fmtTimestamp renders an ISO timestamp in the local locale, or an em dash for
// an absent, zero-value, or unparseable timestamp. Never throws.
export function fmtTimestamp(iso: string | undefined | null): string {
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
export function fmtRelative(iso: string | undefined | null, nowMs: number = Date.now()): string {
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
// metadata chips while preserving short human IDs unchanged.
export function shortId(id: string | undefined | null): string {
  if (!id) return "—";
  if (id.length <= 18) return id;
  return `${id.slice(0, 8)}…${id.slice(-5)}`;
}

// formatCompactCount formats large integer metrics compactly ("1.4k", "2.1M")
// while returning "—" for null/undefined/NaN values.
export function formatCompactCount(value: number | undefined | null): string {
  if (value === undefined || value === null || Number.isNaN(value)) return "—";
  if (Math.abs(value) < 1000) return String(value);
  if (Math.abs(value) < 1_000_000) {
    const k = value / 1000;
    return `${k >= 10 ? Math.round(k) : Number(k.toFixed(1))}k`;
  }
  const m = value / 1_000_000;
  return `${m >= 10 ? Math.round(m) : Number(m.toFixed(1))}M`;
}
