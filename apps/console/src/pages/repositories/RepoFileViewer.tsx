// pages/repositories/RepoFileViewer.tsx
// Code viewer panel content for RepoSourcePage: line rendering with an
// optional highlighted range, copy-path button, truncation and binary
// notices, and the structured ref-conflict disclosure. The highlighted
// start line scrolls itself into view through a ref callback, so mounting
// a file at a line needs no extra effect.
import { useRef, useState } from "react";

import { hasStructuredConflict, RepoSourceConflictNotice } from "./RepoSourceConflictNotice";
import { decodeRepoFile, type RepoFile } from "../../api/repoSource";

export interface HighlightRange {
  readonly start: number | null;
  readonly end: number | null;
}

export const emptyHighlight: HighlightRange = { start: null, end: null };

export interface RepoFileViewerProps {
  readonly file: RepoFile | null;
  readonly fileBusy: boolean;
  readonly highlight: HighlightRange;
  readonly selectedRef: string;
  readonly onShowIndexedSnapshot: () => void;
}

export function RepoFileViewer({
  file,
  fileBusy,
  highlight,
  selectedRef,
  onShowIndexedSnapshot,
}: RepoFileViewerProps): React.JSX.Element {
  const [copied, setCopied] = useState(false);
  const lastScrolledKey = useRef("");
  if (fileBusy) {
    return (
      <div className="conn-state" style={{ padding: 40 }}>
        <div className="conn-spinner" aria-hidden />
        <p>Loading file…</p>
      </div>
    );
  }
  if (!file) {
    return (
      <p className="empty" style={{ padding: 28 }}>
        Select a file to view its source.
      </p>
    );
  }
  if (hasStructuredConflict(file.conflict)) {
    return (
      <div className="empty" style={{ padding: 28 }}>
        <RepoSourceConflictNotice
          conflict={file.conflict}
          selectedRef={selectedRef}
          onShowIndexedSnapshot={onShowIndexedSnapshot}
        />
      </div>
    );
  }
  if (file.provenance === "unavailable") {
    return (
      <p className="empty" style={{ padding: 28 }}>
        File content unavailable from this source.
      </p>
    );
  }
  const { text, binary } = decodeRepoFile(file);
  const copyPath = async (): Promise<void> => {
    try {
      await navigator.clipboard.writeText(file.path);
      // The page keys this viewer by file path, so the feedback clears
      // as soon as another file opens.
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };
  const copyButton = (
    <button type="button" className="repo-copy-btn" onClick={() => void copyPath()}>
      {copied ? "Copied" : "Copy path"}
    </button>
  );
  if (binary) {
    return (
      <div>
        <div className="repo-file-head">{copyButton}</div>
        <p className="empty" style={{ padding: 28 }}>
          Binary file ({file.size} bytes) — not shown.
        </p>
      </div>
    );
  }
  const scrollKey =
    highlight.start !== null ? `${file.path}\u0000${file.ref}\u0000${highlight.start}` : "";
  const lines = text.split("\n");
  return (
    <div className="code-view" tabIndex={0}>
      <div className="repo-file-head">{copyButton}</div>
      {file.truncated ? (
        <div className="prov-banner warn" style={{ padding: "6px 12px" }}>
          Truncated to the size cap.
        </div>
      ) : null}
      <pre className="code-pre">
        <code>
          {lines.map((ln, i) => {
            const line = i + 1;
            return (
              <span
                key={i}
                id={`L${line}`}
                data-testid={`source-line-${line}`}
                className={`code-line${isHighlighted(line, highlight) ? " is-highlighted" : ""}`}
                ref={
                  line === highlight.start
                    ? (el: HTMLSpanElement | null) => {
                        if (el && lastScrolledKey.current !== scrollKey) {
                          lastScrolledKey.current = scrollKey;
                          el.scrollIntoView?.({ block: "center" });
                        }
                      }
                    : undefined
                }
              >
                <span className="code-ln">{line}</span>
                {ln}
                {"\n"}
              </span>
            );
          })}
        </code>
      </pre>
    </div>
  );
}

function isHighlighted(line: number, range: HighlightRange): boolean {
  if (range.start === null) return false;
  return line >= range.start && line <= (range.end ?? range.start);
}
