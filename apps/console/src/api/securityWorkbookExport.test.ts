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
    const entries = unpackStoredZip(bytes);

    expect([...entries.keys()].sort()).toEqual([
      "[Content_Types].xml",
      "_rels/.rels",
      "xl/_rels/workbook.xml.rels",
      "xl/styles.xml",
      "xl/workbook.xml",
      "xl/worksheets/sheet1.xml",
      "xl/worksheets/sheet2.xml",
      "xl/worksheets/sheet3.xml",
    ]);

    const workbookXml = entries.get("xl/workbook.xml") ?? "";
    expect(workbookXml).toContain('name="Summary by Account"');
    expect(workbookXml).toContain('name="By Resource"');
    expect(workbookXml).toContain('name="Top Ranked Actions"');

    const sheet1Xml = entries.get("xl/worksheets/sheet1.xml") ?? "";
    expect(sheet1Xml).toContain("<t>demo-prod</t>");
    expect(sheet1Xml).toContain("<t>YES (500+)</t>");

    const sheet2Xml = entries.get("xl/worksheets/sheet2.xml") ?? "";
    expect(sheet2Xml).toContain("<t>acme/edge-infra</t>");
    expect(sheet2Xml).toContain("<t>&apos;@acme/platform</t>");

    const sheet3Xml = entries.get("xl/worksheets/sheet3.xml") ?? "";
    expect(sheet3Xml).toContain("<t>Upgrade OpenSSL</t>");
  });
});

// Minimal stored-ZIP reader that parses the End-of-Central-Directory and
// Central Directory headers so tests verify exact ZIP framing and round-trip
// every XML part back out of the generated .xlsx bytes.
function unpackStoredZip(bytes: Uint8Array): Map<string, string> {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const decoder = new TextDecoder();
  let eocdOffset = -1;
  for (let i = bytes.length - 22; i >= 0; i--) {
    if (view.getUint32(i, true) === 0x06054b50) {
      eocdOffset = i;
      break;
    }
  }
  expect(eocdOffset).toBeGreaterThan(0);
  const entryCount = view.getUint16(eocdOffset + 10, true);
  const cdOffset = view.getUint32(eocdOffset + 16, true);

  const out = new Map<string, string>();
  let pos = cdOffset;
  for (let i = 0; i < entryCount; i++) {
    expect(view.getUint32(pos, true)).toBe(0x02014b50);
    const compMethod = view.getUint16(pos + 10, true);
    const compSize = view.getUint32(pos + 20, true);
    const uncompSize = view.getUint32(pos + 24, true);
    const nameLen = view.getUint16(pos + 28, true);
    const extraLen = view.getUint16(pos + 30, true);
    const commentLen = view.getUint16(pos + 32, true);
    const localOffset = view.getUint32(pos + 42, true);
    const name = decoder.decode(bytes.subarray(pos + 46, pos + 46 + nameLen));

    expect(compMethod).toBe(0);
    expect(compSize).toBe(uncompSize);
    expect(view.getUint32(localOffset, true)).toBe(0x04034b50);
    const localNameLen = view.getUint16(localOffset + 26, true);
    const localExtraLen = view.getUint16(localOffset + 28, true);
    const dataStart = localOffset + 30 + localNameLen + localExtraLen;
    const body = decoder.decode(bytes.subarray(dataStart, dataStart + compSize));
    out.set(name, body);

    pos += 46 + nameLen + extraLen + commentLen;
  }
  return out;
}
