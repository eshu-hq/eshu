// pages/service-report/serviceReportPaging.ts
// Client-side pagination helpers for the /service-report workbench. The Go
// packet routes bound their rows server-side; these helpers page the returned
// rows for rendering without new requests.

export const SERVICE_REPORT_FINDINGS_PAGE_SIZE = 10;

export const SERVICE_REPORT_REPOS_PAGE_SIZE = 10;

export const SERVICE_REPORT_CALLS_PAGE_SIZE = 10;

export function parsePageParam(raw: string | null): number {
  const parsed = Number(raw);
  if (!Number.isInteger(parsed) || parsed < 1) {
    return 1;
  }
  return parsed;
}

export function totalPages(total: number, pageSize: number): number {
  if (total <= 0) {
    return 1;
  }
  return Math.max(1, Math.ceil(total / pageSize));
}

export function clampPage(page: number, total: number, pageSize: number): number {
  return Math.min(Math.max(1, page), totalPages(total, pageSize));
}

export function pageSlice<T>(rows: readonly T[], page: number, pageSize: number): readonly T[] {
  const start = (page - 1) * pageSize;
  return rows.slice(start, start + pageSize);
}

export function pageRange(page: number, pageSize: number, total: number): string {
  if (total === 0) {
    return "0 of 0";
  }
  const start = (page - 1) * pageSize + 1;
  const end = Math.min(page * pageSize, total);
  return `${start}\u2013${end} of ${total}`;
}
