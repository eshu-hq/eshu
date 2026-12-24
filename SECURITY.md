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

We aim to acknowledge reports promptly and coordinate disclosure after a
fix is available.

## Disclosure Guidelines

- Do not publicly disclose an issue before a fix is released.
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
