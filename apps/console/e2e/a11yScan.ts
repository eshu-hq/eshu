// a11yScan.ts - Navigates each registered page and runs one axe-core scan.
//
// Side-effect-free so tests and one-off repros can import it; the process entry
// point and the gate decision live in a11yAudit.ts.

import AxeBuilder from "@axe-core/playwright";
import type { Page } from "playwright";
import { collectConsoleErrors } from "./consoleErrors.ts";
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
  // Subset of skippedPages that never reached a real screen: navigation
  // failed, placeholder still shown, blank page, or the wait itself threw.
  unreadyPages: number;
}

// coverageFailures returns why the audit's coverage cannot be trusted. A page
// that never became ready, a failed navigation included, fails outright:
// tolerating it would let the gate pass with pages never audited, depending on
// the host. Other skipped pages (axe-core scan errors) keep the allowance of
// 10% of pages, at least 9.
export function coverageFailures(
  counts: Pick<AuditResult, "skippedPages" | "unreadyPages">,
  totalPages: number,
): string[] {
  const failures: string[] = [];
  if (counts.unreadyPages > 0) {
    failures.push(
      `${counts.unreadyPages} page(s) never became ready (navigation failed, placeholder ` +
        "still shown, blank, or the wait itself failed), so were not audited; see each one's " +
        "'on screen' line",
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
    const consoleLog = collectConsoleErrors(page);
    try {
      try {
        await page.goto(`${baseUrl}${test.path}`, {
          waitUntil: "domcontentloaded",
          timeout: navTimeoutMs,
        });
        await page.waitForTimeout(settleMs);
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
      const cause = err instanceof Error ? err.message : String(err);
      // Console errors explain a skipped page; they do not fail a scanned one.
      const msg =
        consoleLog.errors.length > 0
          ? `${cause}\n        console errors: ${consoleLog.errors.join("; ")}`
          : cause;
      pageResults.push({
        path: test.path,
        label: test.label,
        violations: 0,
        passes: 0,
        incomplete: 0,
        error: msg,
      });
      process.stdout.write(`  ERR ${test.path} (${test.label}): ${msg}\n`);
    } finally {
      consoleLog.stop();
    }
  }

  return { pageResults, structuredViolations, skippedPages, unreadyPages };
}
