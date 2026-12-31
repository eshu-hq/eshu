# Security Policy

## Supported Versions

Security fixes target the latest release only.

| Version | Supported |
| ------- | --------- |
| Latest  | Yes       |
| Older   | No        |

## Reporting a Vulnerability

Do not open a public GitHub issue for security problems.

Report privately through [GitHub Private Vulnerability Reporting for
`eshu-hq/eshu`](https://github.com/eshu-hq/eshu/security/advisories/new).
That is the canonical private disclosure channel for this repository, and
it matches the organization-wide policy in
[`eshu-hq/.github`](https://github.com/eshu-hq/.github/blob/main/SECURITY.md).

Include the impact, reproduction steps, affected components, and any
suggested mitigation. If the report concerns a different `eshu-hq`
repository, use that repository's Security tab when private reporting is
enabled there, or the `eshu-hq/eshu` channel above and name the affected
repository.

## Response SLAs

We track every private vulnerability report against the following target
response times:

| Milestone | Target SLA |
| --- | --- |
| Initial acknowledgement | Within 2 business days |
| Triage and initial severity assessment | Within 5 business days |
| Status updates while remediation is active | At least every 7 business days |

Remediation and coordinated disclosure timelines depend on severity and
complexity:

- **Critical and High severity:** Prioritized for an expedited patch release
  (target within 14-30 calendar days of triage confirmation).
- **Moderate and Low severity:** Scheduled for the next regular release cycle
  (target within 60-90 calendar days of triage confirmation).
- **Coordinated disclosure:** Public advisories are published once a fix is
  released, or after a default 90-calendar-day disclosure window counted from
  initial report receipt (unless the reporter and maintainers mutually agree to
  an extension).

## Disclosure Guidelines

- Do not publicly disclose an issue before a fix is released or the default
  90-calendar-day disclosure window (or any mutually agreed extension) expires.
- Avoid testing in ways that could harm users, systems, or data.
- Report in good faith with enough detail to reproduce the issue.

## Operational Notes

When running Eshu in production:

- Keep dependencies up to date.
- Restrict network exposure of HTTP endpoints — the API is designed for internal use.
- Avoid committing credentials or `.env` files.
- Review graph data sources and access boundaries, especially when indexing repos from multiple orgs.

## Maintainer

Eshu is maintained by Allen Sanabria. GitHub: [@linuxdynasty](https://github.com/linuxdynasty)
