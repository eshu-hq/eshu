// a11yScan.ts - Navigates each registered page and runs one axe-core scan.
//
// Side-effect-free so tests and one-off repros can import it; the process entry
// point and the gate decision live in a11yAudit.ts.

import AxeBuilder from "@axe-core/playwright";
import type { Page } from "playwright";
import { describeScreen, pageReadyTimeoutMs, waitForRealPage } from "./pageReady.ts";
import type { PageTest } from "./types.ts";

const navTimeoutMs = 30000;
const settleMs = 1500;

// The parts of an axe result this runner reads.
export interface ScanResults {
  violations: {
    id: string;
    impact?: string | null;
    description: string;
    nodes: readonly unknown[];
  }[];
  passes: readonly unknown[];
  incomplete: readonly unknown[];
}

export interface AuditOptions {
  analyze?: (page: Page) => Promise<ScanResults>;
  readyTimeoutMs?: number;
}

const analyzeWithAxe = (page: Page): Promise<ScanResults> => new AxeBuilder({ page }).analyze();

export interface PageA11yResult {
  path: string;
  label: string;
  violations: number;
  passes: number;
  incomplete: number;
  /** Non-empty when navigation or axe-core scan failed for this page. */
  error?: string;
}

export interface StructuredViolation {
  impact: string;
  id: string;
  description: string;
  nodes: number;
  path: string;
}

export interface AuditResult {
  pageResults: PageA11yResult[];
  structuredViolations: StructuredViolation[];
  skippedPages: number;
  // Subset of skippedPages whose loading placeholder never left.
  unreadyPages: number;
}

// coverageFailures returns why the audit's coverage cannot be trusted. A page
// stuck on its placeholder fails outright: tolerating it would let the gate
// pass or fail on how fast the host happened to be. Other skipped pages keep
// the allowance of 10% of pages, at least 9.
export function coverageFailures(
  counts: Pick<AuditResult, "skippedPages" | "unreadyPages">,
  totalPages: number,
): string[] {
  const failures: string[] = [];
  if (counts.unreadyPages > 0) {
    failures.push(
      `${counts.unreadyPages} page(s) never rendered past the loading placeholder, so were not audited`,
    );
  }
  const maxAllowedSkipped = Math.max(9, Math.ceil(totalPages * 0.1));
  if (counts.skippedPages > maxAllowedSkipped) {
    failures.push(
      `${counts.skippedPages} pages skipped (max allowed: ${maxAllowedSkipped}), audit coverage degraded`,
    );
  }
  return failures;
}

// auditAllPages navigates every page, runs axe-core once per page, and collects
// both per-page counts and structured violation data in a single pass. This
// avoids a false-green gate when the dev server dies between two separate passes.
export async function auditAllPages(
  page: Page,
  baseUrl: string,
  tests: readonly PageTest[],
  { analyze = analyzeWithAxe, readyTimeoutMs = pageReadyTimeoutMs }: AuditOptions = {},
): Promise<AuditResult> {
  const pageResults: PageA11yResult[] = [];
  const structuredViolations: StructuredViolation[] = [];
  let skippedPages = 0;
  let unreadyPages = 0;

  for (const test of tests) {
    try {
      await page.goto(`${baseUrl}${test.path}`, {
        waitUntil: "domcontentloaded",
        timeout: navTimeoutMs,
      });
      await page.waitForTimeout(settleMs);
      try {
        await waitForRealPage(page, readyTimeoutMs);
      } catch (err) {
        unreadyPages += 1;
        const msg = err instanceof Error ? err.message : String(err);
        throw new Error(`${msg}\n        on screen: ${await describeScreen(page)}`, { cause: err });
      }

      const results = await analyze(page);

      pageResults.push({
        path: test.path,
        label: test.label,
        violations: results.violations.length,
        passes: results.passes.length,
        incomplete: results.incomplete.length,
      });

      for (const v of results.violations) {
        structuredViolations.push({
          impact: v.impact ?? "unknown",
          id: v.id,
          description: v.description,
          nodes: v.nodes.length,
          path: test.path,
        });
      }

      const status = results.violations.length > 0 ? "VIOL" : "OK";
      process.stdout.write(`  ${status} ${test.path} (${test.label})\n`);
    } catch (err) {
      skippedPages += 1;
      const msg = err instanceof Error ? err.message : String(err);
      pageResults.push({
        path: test.path,
        label: test.label,
        violations: 0,
        passes: 0,
        incomplete: 0,
        error: msg,
      });
      process.stdout.write(`  ERR ${test.path} (${test.label}): ${msg}\n`);
    }
  }

  return { pageResults, structuredViolations, skippedPages, unreadyPages };
}
