// pages/admin/ProviderLoginPreview.tsx
// Live miniature Eshu Sign-In card preview used inside ProviderConfigDrawer
// and SignInPolicyPanel so operators immediately see how button labels, brand
// icons, draft/active status, and Require SSO policy changes affect the login
// page before saving.
import type {
  ProviderBrandPresetWrite,
  ProviderConfigFormKind,
} from "../../api/adminProviderConfig";
import { ProviderBrandIcon } from "../ProviderBrandIcon";
import { defaultDisplayLabelPlaceholder } from "./providerConfigForm";
import "./adminLoginPreview.css";

export interface ProviderPreviewButton {
  readonly label: string;
  readonly iconHint: string;
  readonly isDraft?: boolean;
  readonly highlight?: boolean;
}

export function ProviderLoginPreview({
  kind,
  displayLabel,
  brandPreset,
  status,
  requireSso = false,
  extraButtons = [],
  caption,
}: {
  readonly kind?: ProviderConfigFormKind;
  readonly displayLabel?: string;
  readonly brandPreset?: ProviderBrandPresetWrite;
  readonly status?: string;
  readonly requireSso?: boolean;
  readonly extraButtons?: readonly ProviderPreviewButton[];
  readonly caption?: string;
}): React.JSX.Element {
  const buttons: ProviderPreviewButton[] = [];
  if (kind) {
    const resolvedLabel =
      displayLabel && displayLabel.trim().length > 0
        ? displayLabel.trim()
        : defaultDisplayLabelPlaceholder(kind, brandPreset ?? "");
    const iconHint = brandPreset && brandPreset.length > 0 ? brandPreset : kind;
    buttons.push({
      label: `Continue with ${resolvedLabel}`,
      iconHint,
      isDraft: status !== "active",
      highlight: true,
    });
  }
  for (const extra of extraButtons) {
    buttons.push(extra);
  }

  return (
    <div className="admin-login-preview" aria-label="Live sign-in preview">
      <div className="admin-login-preview-head">
        <span>Live sign-in preview</span>
        <span className={`admin-preview-mode${requireSso ? " sso-only" : ""}`}>
          {requireSso ? "SSO only" : "Hybrid"}
        </span>
      </div>

      <div className="admin-login-card" aria-hidden="true">
        <div className="admin-login-logo">
          <span className="admin-status-dot ok" />
          <span>eshu</span>
        </div>
        <div className="admin-login-title">Sign in to Eshu</div>
        <div className="admin-login-sub">Code-to-cloud context graph</div>

        {buttons.length > 0 ? (
          <div className="admin-login-sso-stack">
            {buttons.map((b, idx) => (
              <div
                key={`${b.iconHint}-${idx}`}
                className={`admin-login-sso-btn${b.highlight ? " highlight" : ""}`}
              >
                <ProviderBrandIcon iconHint={b.iconHint} size={14} />
                <span className="admin-login-sso-label">{b.label}</span>
                {b.isDraft ? <span className="admin-login-draft-chip">Draft</span> : null}
              </div>
            ))}
          </div>
        ) : (
          <div className="admin-login-empty-sso">No SSO providers active yet</div>
        )}

        {requireSso ? (
          <div className="admin-login-breakglass">
            Local form hidden · break-glass at <span className="mono">/login?local=1</span>
          </div>
        ) : (
          <div className="admin-login-local">
            <div className="admin-login-divider">
              <span>or local sign-in</span>
            </div>
            <div className="admin-login-fake-input">you@company.com</div>
            <div className="admin-login-fake-input">••••••••••••</div>
            <div className="admin-login-fake-submit">Sign in</div>
          </div>
        )}
      </div>

      {caption ? <p className="admin-login-caption">{caption}</p> : null}
    </div>
  );
}
