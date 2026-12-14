// SetupMFAStep.tsx — wizard step 3 content: recovery codes + interactive QR
// TOTP enrollment (#4965, #12778). SetupPage.tsx issues the authenticated
// owner session via POST /api/v0/auth/setup/mfa (with defer_seal=true), so
// TOTPEnrollmentControl can enroll an authenticator app immediately while the
// operator saves their one-time recovery codes before advancing to step 4.
import { Check, Copy, Download, ShieldAlert } from "lucide-react";
import { useState } from "react";

import { TOTPEnrollmentControl } from "./TOTPEnrollmentControl";
import type { BrowserSessionResponse, EshuApiClient } from "../api/client";

export interface SetupMFAStepProps {
  readonly client: EshuApiClient;
  readonly codes: readonly string[] | null;
  readonly session: BrowserSessionResponse | null;
  readonly saved: boolean;
  readonly failed?: boolean;
  readonly retrying?: boolean;
  readonly onRetry?: () => void;
  readonly onSavedChange: (saved: boolean) => void;
  readonly headingRef: React.RefObject<HTMLHeadingElement | null>;
}

export function SetupMFAStep({
  client,
  codes,
  session,
  saved,
  failed = false,
  retrying = false,
  onRetry,
  onSavedChange,
  headingRef,
}: SetupMFAStepProps): React.JSX.Element {
  const [copied, setCopied] = useState(false);
  const [totpEnrolled, setTotpEnrolled] = useState(false);

  async function copyAll(): Promise<void> {
    if (!codes) return;
    try {
      await navigator.clipboard.writeText(codes.join("\n"));
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch {
      // Clipboard access can be denied; Download remains available.
    }
  }

  function download(): void {
    if (!codes) return;
    const blob = new Blob([codes.join("\n") + "\n"], { type: "text/plain" });
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = "eshu-recovery-codes.txt";
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
    setTimeout(() => URL.revokeObjectURL(url), 2000);
  }

  if (codes === null) {
    return (
      <div className="stage">
        <div className="card-head">
          <h2 ref={headingRef} tabIndex={-1}>
            Securing your account
          </h2>
          <p>
            {failed
              ? "Could not generate your one-time recovery codes. Try again to continue setup."
              : "Generating your one-time recovery codes…"}
          </p>
        </div>
        {failed && onRetry ? (
          <div>
            <button type="button" className="btn-secondary" disabled={retrying} onClick={onRetry}>
              Retry
            </button>
          </div>
        ) : null}
      </div>
    );
  }

  return (
    <div className="stage">
      <div className="card-head">
        <h2 ref={headingRef} tabIndex={-1}>
          Secure your super-user account
        </h2>
        <p>
          Save your one-time recovery codes and optionally pair an authenticator app (TOTP) now.
          Recovery codes will not be shown again.
        </p>
      </div>

      {session !== null ? (
        <>
          <p className="section-label">Authenticator app (TOTP — optional)</p>
          <div className="setup-totp-box">
            <TOTPEnrollmentControl client={client} onEnrolled={() => setTotpEnrolled(true)} />
            {totpEnrolled ? (
              <p className="setup-totp-note">
                Your authenticator app is active. Save your backup recovery codes below to continue.
              </p>
            ) : null}
          </div>
        </>
      ) : null}

      <p className="section-label">One-time recovery codes</p>
      <div className="recovery">
        <div className="recovery-head">
          <ShieldAlert aria-hidden />
          <span>
            <strong>Each code works once.</strong>&nbsp;Store them safely in case you lose your
            device.
          </span>
        </div>
        <ul className="codes" aria-label="Recovery codes">
          {codes.map((code) => (
            <li key={code}>{code}</li>
          ))}
        </ul>
        <div className="recovery-actions">
          <button
            className={`btn-mini${copied ? " ok" : ""}`}
            type="button"
            onClick={() => {
              void copyAll();
            }}
          >
            {copied ? <Check aria-hidden /> : <Copy aria-hidden />}
            <span>{copied ? "Copied" : "Copy all"}</span>
          </button>
          <button className="btn-mini" type="button" onClick={download}>
            <Download aria-hidden />
            <span>Download .txt</span>
          </button>
        </div>
      </div>

      <label className="confirm" htmlFor="setup-codes-saved">
        <input
          id="setup-codes-saved"
          type="checkbox"
          checked={saved}
          onChange={(e) => onSavedChange(e.target.checked)}
        />
        <span className="checkbox" aria-hidden>
          <Check />
        </span>
        <span>
          I&apos;ve saved my recovery codes in a secure location and understand they won&apos;t be
          shown again.
        </span>
      </label>
    </div>
  );
}
