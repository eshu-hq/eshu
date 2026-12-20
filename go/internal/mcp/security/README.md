# MCP Security Tools (`go/internal/mcp/security`)

Defines security posture MCP tools (`Tools`) and their verbatim query mapping
(`Route`):

- `list_toxic_exposure_combinations` -> `GET /api/v0/security/toxic-combinations`
- `count_compute_posture` -> `GET /api/v0/security/compute-posture/summary`
- `list_compute_posture` -> `GET /api/v0/security/compute-posture`
- `get_security_remediation_progress` -> `GET /api/v0/security/remediation/progress`
- `count_trusted_advisor_checks` -> `GET /api/v0/security/trusted-advisor/checks/summary`
- `list_trusted_advisor_checks` -> `GET /api/v0/security/trusted-advisor/checks`
- `list_trusted_advisor_resources` -> `GET /api/v0/security/trusted-advisor/resources`
- `list_security_group_rules` -> `GET /api/v0/cloud/security-groups/rules`

## Contract

- Optional query parameters are forwarded verbatim when non-nil so invalid
  bounds or types fail cleanly at the HTTP handler (`400 Bad Request`).
- `nil` optional arguments are skipped.
- Keeps `internal/mcp` free of handler or graph dependencies.
