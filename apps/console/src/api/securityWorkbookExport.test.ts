import { describe, expect, it } from "vitest";

import {
  buildRemediationWorkbookSheets,
  buildXlsxBytes,
  formatCsv,
  sanitizeCellString,
} from "./securityWorkbookExport";

describe("securityWorkbookExport", () => {
  it("neutralizes spreadsheet formula prefixes including leading whitespace and LF", () => {
    expect(sanitizeCellString("=SUM(A1:A2)")).toBe("'=SUM(A1:A2)");
    expect(sanitizeCellString("+cmd|' /C calc'!A0")).toBe("'+cmd|' /C calc'!A0");
    expect(sanitizeCellString("@alert")).toBe("'@alert");
    expect(sanitizeCellString(" =CMD|' /C calc'!A0")).toBe("' =CMD|' /C calc'!A0");
    expect(sanitizeCellString("  +1+1")).toBe("'  +1+1");
    expect(sanitizeCellString('\n=HYPERLINK("https://evil.example")')).toBe(
      '\'\n=HYPERLINK("https://evil.example")',
    );
    expect(sanitizeCellString("normal text")).toBe("normal text");
  });

  it("strips XML 1.0 illegal control characters and deduplicates sheet names in .xlsx output", () => {
    const bytes = buildXlsxBytes([
      { name: "'Dup'", headers: ["Col"], rows: [["bad\u0000\u001btext"]] },
      { name: "Dup", headers: ["Col"], rows: [["clean"]] },
    ]);
    const text = new TextDecoder().decode(bytes);
    const wsStart = text.indexOf("<worksheet");
    const wsEnd = text.indexOf("</worksheet>", wsStart);
    const worksheetXml = text.slice(wsStart, wsEnd);
    expect(worksheetXml).toContain("badtext");
    expect(worksheetXml).not.toContain("\u0000");
    expect(worksheetXml).not.toContain("\u001b");
    expect(text).toContain('name="Dup"');
    expect(text).toContain('name="Dup (2)"');
  });

  it("formats RFC-4180 CSV with escaped quotes and neutralized formulas", () => {
    const csv = formatCsv(
      ["Resource", "Title", "Count"],
      [["i-001", '=HYPERLINK("bad"), "quoted"', 3]],
    );
    expect(csv).toContain("Resource,Title,Count\r\n");
    expect(csv).toContain(`i-001,"'=HYPERLINK(""bad""), ""quoted""",3\r\n`);
  });

  it("generates a valid multi-sheet OOXML .xlsx ZIP archive", () => {
    const sheets = buildRemediationWorkbookSheets(
      [
        {
          account_id: "111111111111",
          account_name: "demo-prod",
          total: 500,
          critical: 10,
          high: 40,
          medium: 200,
          low: 250,
          inspector_count: 500,
          collector_cap_reached: true,
        },
      ],
      [
        {
          resource_uid: "aws:ec2:i-001",
          resource_id: "i-001",
          resource_name: "edge-01",
          resource_type: "aws_ec2_instance",
          account_id: "111111111111",
          account_name: "demo-prod",
          critical: 2,
          high: 3,
          medium: 0,
          low: 0,
          total_findings: 5,
          inspector_count: 4,
          guardduty_count: 1,
          securityhub_count: 0,
          owning_repo_slug: "acme/edge-infra",
          effective_owner: "@acme/platform",
        },
      ],
      [
        {
          rank: 1,
          action_id: "act-1",
          title: "Upgrade OpenSSL",
          category: "patch",
          severity: "CRITICAL",
          affected_resources: 1,
          finding_count: 5,
        },
      ],
    );

    const bytes = buildXlsxBytes(sheets);
    // ZIP local file header magic PK\x03\x04
    expect(bytes[0]).toBe(0x50);
    expect(bytes[1]).toBe(0x4b);
    expect(bytes[2]).toBe(0x03);
    expect(bytes[3]).toBe(0x04);

    const text = new TextDecoder().decode(bytes);
    expect(text).toContain("Summary by Account");
    expect(text).toContain("By Resource");
    expect(text).toContain("Top Ranked Actions");
    expect(text).toContain("xl/worksheets/sheet1.xml");
    expect(text).toContain("xl/worksheets/sheet2.xml");
    expect(text).toContain("xl/worksheets/sheet3.xml");
    expect(text).toContain("YES (500+)");
  });
});
