// console/identityFormat.ts
// Shared identity formatting helpers so every console surface consistently
// renders human-readable names alongside canonical IDs (AWS account names
// alongside 12-digit account IDs, instance/profile names alongside EC2
// instance IDs, and never duplicating the raw ID on two lines).

export interface FormattedIdentity {
  readonly primary: string;
  readonly secondary: string | null;
  readonly combined: string;
}

// formatAccountDisplay always pairs account name with account ID when a name
// is observed (e.g. "demo-prod (111122223333)"). When no name is observed yet,
// returns the account ID once without repeating it.
export function formatAccountDisplay(
  accountId?: string | null,
  accountName?: string | null,
): FormattedIdentity {
  const id = (accountId ?? "").trim();
  const name = (accountName ?? "").trim();
  if (name && id && name !== id) {
    return { primary: name, secondary: id, combined: `${name} (${id})` };
  }
  const value = name || id || "—";
  return { primary: value, secondary: null, combined: value };
}

// shortInstanceProfileName extracts the readable profile name from an AWS IAM
// instance profile ARN (e.g. "arn:aws:iam::123456789012:instance-profile/web"
// -> "web").
export function shortInstanceProfileName(arn?: string | null): string | null {
  const raw = (arn ?? "").trim();
  if (!raw) return null;
  const slashIdx = raw.lastIndexOf("/");
  const short = slashIdx >= 0 ? raw.slice(slashIdx + 1).trim() : raw;
  return short.length > 0 ? short : null;
}

// formatResourceIdentity ensures a resource name (or instance profile fallback)
// is shown side-by-side with its canonical resource ID without duplicating the
// ID when name === id.
export function formatResourceIdentity(input: {
  readonly name?: string | null;
  readonly id?: string | null;
  readonly instanceProfile?: string | null;
}): FormattedIdentity {
  const id = (input.id ?? "").trim();
  const rawName = (input.name ?? "").trim();
  const profileName = shortInstanceProfileName(input.instanceProfile);
  const humanName =
    rawName && rawName !== id ? rawName : profileName && profileName !== id ? profileName : "";

  if (humanName && id) {
    return { primary: humanName, secondary: id, combined: `${humanName} (${id})` };
  }
  const single = humanName || id || "—";
  return { primary: single, secondary: null, combined: single };
}
