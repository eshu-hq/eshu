// pages/admin/AdminPasswordResetForm.tsx
// Inline admin password-reset card rendered inside AdminAssignmentsPanel when
// an admin clicks "Reset password" on a role-assignment row. Calls back into
// AdminAssignmentsPanel so confirmation and busy/notice coordination stay in
// one place. Never logs or echoes submitted password values.
import { useState, type FormEvent } from "react";

import { MIN_NEW_PASSWORD_LENGTH } from "../LoginPasswordRotateForm";

export interface AdminPasswordResetFormProps {
  readonly targetLabel: string;
  readonly busy: boolean;
  readonly onCancel: () => void;
  readonly onSubmit: (password: string) => Promise<string | null>;
}

export function AdminPasswordResetForm({
  targetLabel,
  busy,
  onCancel,
  onSubmit,
}: AdminPasswordResetFormProps): React.JSX.Element {
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [error, setError] = useState<string | null>(null);

  async function handleSubmit(e: FormEvent<HTMLFormElement>): Promise<void> {
    e.preventDefault();
    if (password.length < MIN_NEW_PASSWORD_LENGTH) {
      setError(`New password must be at least ${MIN_NEW_PASSWORD_LENGTH} characters.`);
      return;
    }
    if (password !== confirmPassword) {
      setError("New password and confirmation do not match.");
      return;
    }
    setError(null);
    const err = await onSubmit(password);
    if (err !== null) {
      setError(err);
    }
  }

  return (
    <section className="admin-password-reset-card" aria-label={`Reset password for ${targetLabel}`}>
      <div className="admin-password-reset-header">
        <div>
          <strong>Reset password for {targetLabel}</strong>
          <p className="admin-password-reset-hint">
            Sets a new permanent password for this local account, clears any forced password-change
            requirement, and clears failed-login lockouts.
          </p>
        </div>
        <button type="button" className="btn-ghost" disabled={busy} onClick={onCancel}>
          Cancel
        </button>
      </div>
      <form
        className="admin-form"
        aria-label="Reset user password"
        onSubmit={(e) => void handleSubmit(e)}
      >
        <input
          type="password"
          aria-label="New password"
          placeholder={`New password (min ${MIN_NEW_PASSWORD_LENGTH} chars)`}
          autoComplete="new-password"
          value={password}
          disabled={busy}
          onChange={(e) => setPassword(e.target.value)}
        />
        <input
          type="password"
          aria-label="Confirm new password"
          placeholder="Confirm new password"
          autoComplete="new-password"
          value={confirmPassword}
          disabled={busy}
          onChange={(e) => setConfirmPassword(e.target.value)}
        />
        <button
          type="submit"
          className="btn-ghost"
          disabled={busy || password.length === 0 || confirmPassword.length === 0}
        >
          {busy ? "Working…" : "Save password"}
        </button>
      </form>
      {error ? (
        <p className="admin-password-reset-error" role="alert">
          {error}
        </p>
      ) : null}
    </section>
  );
}
