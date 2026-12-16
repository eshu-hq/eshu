// lib/downloadJson.ts
// Triggers a browser JSON download and schedules object-URL revocation so
// page components do not manage raw setTimeout calls (#12038 ESLint ratchet).

export function downloadBlobFile(filename: string, content: string, mimeType: string): void {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  setTimeout(() => URL.revokeObjectURL(url), 2000);
}

export function downloadJsonFile(filename: string, payload: unknown): void {
  downloadBlobFile(filename, JSON.stringify(payload, null, 2), "application/json");
}

export function downloadTextFile(filename: string, content: string): void {
  downloadBlobFile(filename, content, "text/plain");
}
