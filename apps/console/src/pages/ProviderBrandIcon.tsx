// ProviderBrandIcon.tsx — lightweight inline SVG brand icons for login SSO
// buttons, the first-run setup wizard, and the admin providers table (#12778).
// Kept dependency-free (zero external icon-pack or asset imports) so the
// console bundle budget stays well within limits.

export type ProviderBrandHint = "oidc" | "saml" | "github" | "okta";

// formatSSOButtonLabel composes the login-page button label from a provider's
// validated display_label. If the operator already phrased it with "Continue
// with …" or "Sign in with …", keep it verbatim instead of doubling the prefix.
export function formatSSOButtonLabel(displayLabel: string): string {
  const trimmed = displayLabel.trim();
  if (trimmed.length === 0) {
    return "Continue with SSO";
  }
  if (/^(continue|sign in)\s+with\b/i.test(trimmed)) {
    return trimmed;
  }
  return `Continue with ${trimmed}`;
}

export function ProviderBrandIcon({
  iconHint,
  size = 18,
}: {
  readonly iconHint?: string;
  readonly size?: number;
}): React.JSX.Element {
  const normalized = (iconHint ?? "").trim().toLowerCase();

  if (normalized === "github") {
    return (
      <svg
        className="sso-brand-icon"
        data-brand-icon="github"
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="currentColor"
        aria-hidden="true"
      >
        <path d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.53 1.032 1.53 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0 1 12 6.844a9.59 9.59 0 0 1 2.504.337c1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.02 10.02 0 0 0 22 12.017C22 6.484 17.522 2 12 2Z" />
      </svg>
    );
  }

  if (normalized === "okta") {
    return (
      <svg
        className="sso-brand-icon"
        data-brand-icon="okta"
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="none"
        aria-hidden="true"
      >
        <circle cx="12" cy="12" r="8" stroke="currentColor" strokeWidth="4" />
      </svg>
    );
  }

  if (normalized === "saml") {
    return (
      <svg
        className="sso-brand-icon"
        data-brand-icon="saml"
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M12 3 4 7v5c0 5 3.5 8.5 8 9 4.5-.5 8-4 8-9V7l-8-4Z" />
        <path d="M9.5 12.5 11.2 14.2 14.8 10.6" />
      </svg>
    );
  }

  return (
    <svg
      className="sso-brand-icon"
      data-brand-icon="oidc"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="8" cy="12" r="4" />
      <path d="M12 12h9" />
      <path d="M18 12v3" />
      <path d="M15 12v2" />
    </svg>
  );
}
