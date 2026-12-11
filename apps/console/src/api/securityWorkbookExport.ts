// api/securityWorkbookExport.ts
// Zero-dependency CSV and multi-sheet OOXML (.xlsx) workbook generator for
// Security Remediation export (Summary by Account, By Resource, Top Ranked Actions).

import type {
  RemediationActionRow,
  RemediationResourceRow,
  SecurityAccountBreakdown,
} from "./securityCommandTypes";

export interface WorkbookSheet {
  readonly name: string;
  readonly headers: readonly string[];
  readonly rows: readonly (readonly (string | number | boolean | null | undefined)[])[];
}

// Neutralize spreadsheet formula prefixes (including leading whitespace/LF) so
// untrusted finding titles or repo paths cannot execute formulas in Excel/Sheets.
export function sanitizeCellString(raw: string): string {
  if (/^[\t\r\n]|^\s*[=+\-@]/.test(raw)) {
    return `'${raw}`;
  }
  return raw;
}

export function formatCsv(headers: readonly string[], rows: WorkbookSheet["rows"]): string {
  const encode = (cell: string | number | boolean | null | undefined): string => {
    if (cell === null || cell === undefined) return "";
    const str = typeof cell === "string" ? sanitizeCellString(cell) : String(cell);
    if (/[",\r\n]/.test(str)) {
      return `"${str.replace(/"/g, '""')}"`;
    }
    return str;
  };
  const lines = [headers.map(encode).join(",")];
  for (const row of rows) {
    lines.push(row.map(encode).join(","));
  }
  return `${lines.join("\r\n")}\r\n`;
}

export function buildRemediationWorkbookSheets(
  accounts: readonly SecurityAccountBreakdown[],
  resources: readonly RemediationResourceRow[],
  actions: readonly RemediationActionRow[],
): readonly WorkbookSheet[] {
  return [
    {
      name: "Summary by Account",
      headers: [
        "Account ID",
        "Account Name",
        "Total Findings",
        "Critical",
        "High",
        "Medium",
        "Low",
        "Inspector2",
        "GuardDuty",
        "Security Hub",
        "500+ Collector Cap",
      ],
      rows: accounts.map((a) => [
        a.account_id,
        a.account_name ?? "",
        a.total,
        a.critical,
        a.high,
        a.medium,
        a.low,
        a.inspector_count ?? 0,
        a.guardduty_count ?? 0,
        a.securityhub_count ?? 0,
        a.collector_cap_reached ? "YES (500+)" : "NO",
      ]),
    },
    {
      name: "By Resource",
      headers: [
        "Resource ID",
        "Resource Name",
        "Type",
        "Account ID",
        "Account Name",
        "Region",
        "Total",
        "Critical",
        "High",
        "Medium",
        "Low",
        "Inspector2",
        "GuardDuty",
        "Security Hub",
        "Toxic Score",
        "Owning Repo",
        "CODEOWNERS",
        "Terraform State Address",
        "Terraform HCL",
      ],
      rows: resources.map((r) => [
        r.resource_id,
        r.resource_name,
        r.resource_type,
        r.account_id,
        r.account_name ?? "",
        r.region ?? "",
        r.total_findings,
        r.critical,
        r.high,
        r.medium,
        r.low,
        r.inspector_count,
        r.guardduty_count,
        r.securityhub_count,
        r.toxic_risk_score ?? "",
        r.owning_repo_slug ?? r.owning_repo_id ?? "",
        r.effective_owner ?? "",
        r.terraform_state_address ?? "",
        r.terraform_hcl_path ?? "",
      ]),
    },
    {
      name: "Top Ranked Actions",
      headers: [
        "Rank",
        "Action",
        "Category",
        "Severity",
        "Affected Resources",
        "Findings",
        "Account",
        "Owning Repo",
        "CODEOWNERS",
        "Rationale",
      ],
      rows: actions.map((a) => [
        a.rank,
        a.title,
        a.category,
        a.severity,
        a.affected_resources,
        a.finding_count,
        a.account_name ? `${a.account_name} (${a.account_id ?? ""})` : (a.account_id ?? ""),
        a.repo_slug ?? a.repo_id ?? "",
        a.effective_owner ?? "",
        a.rationale ?? "",
      ]),
    },
  ];
}

// Pure-TypeScript stored-ZIP OOXML (.xlsx) writer so multi-sheet Excel workbooks
// work without adding heavy third-party dependencies to the console bundle.
export function buildXlsxBytes(sheets: readonly WorkbookSheet[]): Uint8Array {
  const usedNames = new Set<string>();
  const safeSheets = sheets.map((s, idx) => ({
    ...s,
    safeName: sanitizeSheetName(s.name, idx + 1, usedNames),
  }));

  const entries: { readonly name: string; readonly data: Uint8Array }[] = [
    { name: "[Content_Types].xml", data: utf8(contentTypesXml(safeSheets.length)) },
    { name: "_rels/.rels", data: utf8(rootRelsXml()) },
    { name: "xl/workbook.xml", data: utf8(workbookXml(safeSheets)) },
    { name: "xl/_rels/workbook.xml.rels", data: utf8(workbookRelsXml(safeSheets.length)) },
    { name: "xl/styles.xml", data: utf8(stylesXml()) },
  ];

  safeSheets.forEach((sheet, idx) => {
    entries.push({
      name: `xl/worksheets/sheet${idx + 1}.xml`,
      data: utf8(worksheetXml(sheet)),
    });
  });

  return buildStoredZip(entries);
}

export function triggerBlobDownload(
  bytes: Uint8Array | string,
  mime: string,
  filename: string,
): void {
  const part = typeof bytes === "string" ? bytes : new Uint8Array(bytes);
  const blob = new Blob([part], { type: mime });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function sanitizeSheetName(name: string, fallbackIndex: number, usedNames: Set<string>): string {
  const cleaned = name
    .replace(/[\\/?*[\]:]/g, " ")
    .replace(/^'+|'+$/g, "")
    .trim()
    .slice(0, 31);
  const base = cleaned.length > 0 ? cleaned : `Sheet${fallbackIndex}`;
  let candidate = base;
  let suffix = 2;
  while (usedNames.has(candidate.toLowerCase())) {
    const tag = ` (${suffix})`;
    candidate = `${base.slice(0, Math.max(1, 31 - tag.length))}${tag}`;
    suffix++;
  }
  usedNames.add(candidate.toLowerCase());
  return candidate;
}

// Strip XML 1.0 illegal control characters (NUL..0x08, 0x0B, 0x0C, 0x0E..0x1F,
// 0xFFFE, 0xFFFF) before escaping so Excel never rejects malformed worksheet XML.
function stripIllegalXmlChars(text: string): string {
  let out = "";
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (
      code <= 0x08 ||
      code === 0x0b ||
      code === 0x0c ||
      (code >= 0x0e && code <= 0x1f) ||
      code === 0xfffe ||
      code === 0xffff
    ) {
      continue;
    }
    out += text[i];
  }
  return out;
}

function escapeXml(text: string): string {
  return stripIllegalXmlChars(text)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&apos;");
}

function colRef(colIdx: number): string {
  let n = colIdx + 1;
  let out = "";
  while (n > 0) {
    const rem = (n - 1) % 26;
    out = String.fromCharCode(65 + rem) + out;
    n = Math.floor((n - 1) / 26);
  }
  return out;
}

function worksheetXml(sheet: WorkbookSheet): string {
  const rowsXml: string[] = [];
  const emitRow = (
    cells: readonly (string | number | boolean | null | undefined)[],
    rowNum: number,
    styleId: number,
  ): void => {
    const cellXml = cells.map((val, cIdx) => {
      const ref = `${colRef(cIdx)}${rowNum}`;
      if (typeof val === "number" && Number.isFinite(val)) {
        return `<c r="${ref}" s="${styleId}"><v>${val}</v></c>`;
      }
      const str =
        val === null || val === undefined
          ? ""
          : typeof val === "string"
            ? sanitizeCellString(val)
            : String(val);
      return `<c r="${ref}" t="inlineStr" s="${styleId}"><is><t>${escapeXml(str)}</t></is></c>`;
    });
    rowsXml.push(`<row r="${rowNum}">${cellXml.join("")}</row>`);
  };

  emitRow(sheet.headers, 1, 1);
  sheet.rows.forEach((row, i) => emitRow(row, i + 2, 0));

  return (
    `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
    `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
    `<sheetData>${rowsXml.join("")}</sheetData>` +
    `</worksheet>`
  );
}

function contentTypesXml(sheetCount: number): string {
  const overrides = Array.from(
    { length: sheetCount },
    (_, i) =>
      `<Override PartName="/xl/worksheets/sheet${i + 1}.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`,
  ).join("");
  return (
    `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
    `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
    `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
    `<Default Extension="xml" ContentType="application/xml"/>` +
    `<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
    `<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
    overrides +
    `</Types>`
  );
}

function rootRelsXml(): string {
  return (
    `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
    `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
    `<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
    `</Relationships>`
  );
}

function workbookXml(sheets: readonly { readonly safeName: string }[]): string {
  const tags = sheets
    .map((s, i) => `<sheet name="${escapeXml(s.safeName)}" sheetId="${i + 1}" r:id="rId${i + 1}"/>`)
    .join("");
  return (
    `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
    `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
    `<sheets>${tags}</sheets>` +
    `</workbook>`
  );
}

function workbookRelsXml(sheetCount: number): string {
  const rels = Array.from(
    { length: sheetCount },
    (_, i) =>
      `<Relationship Id="rId${i + 1}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet${i + 1}.xml"/>`,
  ).join("");
  return (
    `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
    `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
    rels +
    `<Relationship Id="rId${sheetCount + 1}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
    `</Relationships>`
  );
}

function stylesXml(): string {
  return (
    `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
    `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
    `<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
    `<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
    `<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
    `<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
    `<cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/></cellXfs>` +
    `</styleSheet>`
  );
}

const encoder = new TextEncoder();
function utf8(text: string): Uint8Array {
  return encoder.encode(text);
}

const crcTable = (() => {
  const t = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) {
      c = (c & 1) !== 0 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    t[i] = c >>> 0;
  }
  return t;
})();

function crc32(data: Uint8Array): number {
  let c = 0xffffffff;
  for (let i = 0; i < data.length; i++) {
    c = crcTable[(c ^ data[i]) & 0xff] ^ (c >>> 8);
  }
  return (c ^ 0xffffffff) >>> 0;
}

function buildStoredZip(
  entries: readonly { readonly name: string; readonly data: Uint8Array }[],
): Uint8Array {
  const localParts: Uint8Array[] = [];
  const centralParts: Uint8Array[] = [];
  let offset = 0;

  for (const entry of entries) {
    const nameBytes = utf8(entry.name);
    const crc = crc32(entry.data);
    const size = entry.data.length;

    const local = new Uint8Array(30 + nameBytes.length);
    const lv = new DataView(local.buffer);
    lv.setUint32(0, 0x04034b50, true);
    lv.setUint16(4, 20, true);
    lv.setUint16(6, 0x0800, true);
    lv.setUint16(8, 0, true);
    lv.setUint32(14, crc, true);
    lv.setUint32(18, size, true);
    lv.setUint32(22, size, true);
    lv.setUint16(26, nameBytes.length, true);
    local.set(nameBytes, 30);
    localParts.push(local, entry.data);

    const central = new Uint8Array(46 + nameBytes.length);
    const cv = new DataView(central.buffer);
    cv.setUint32(0, 0x02014b50, true);
    cv.setUint16(4, 20, true);
    cv.setUint16(6, 20, true);
    cv.setUint16(8, 0x0800, true);
    cv.setUint16(10, 0, true);
    cv.setUint32(16, crc, true);
    cv.setUint32(20, size, true);
    cv.setUint32(24, size, true);
    cv.setUint16(28, nameBytes.length, true);
    cv.setUint32(42, offset, true);
    central.set(nameBytes, 46);
    centralParts.push(central);

    offset += local.length + size;
  }

  const centralSize = centralParts.reduce((acc, part) => acc + part.length, 0);
  const eocd = new Uint8Array(22);
  const ev = new DataView(eocd.buffer);
  ev.setUint32(0, 0x06054b50, true);
  ev.setUint16(8, entries.length, true);
  ev.setUint16(10, entries.length, true);
  ev.setUint32(12, centralSize, true);
  ev.setUint32(16, offset, true);

  const totalSize = offset + centralSize + eocd.length;
  const out = new Uint8Array(totalSize);
  let cursor = 0;
  for (const part of [...localParts, ...centralParts, eocd]) {
    out.set(part, cursor);
    cursor += part.length;
  }
  return out;
}
