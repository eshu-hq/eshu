# Security OpenAPI Paths

OpenAPI 3.0 path fragments for security posture endpoints:

- `toxic_combinations.go` — `Routes`: `GET /api/v0/security/toxic-combinations` (concatenates all security fragments).
- `findings.go` — `securityFindingsRoutes`: `GET /api/v0/security/findings`.
- `findings_summary.go` — `securityFindingsSummaryRoutes`: `GET /api/v0/security/findings/summary`.
- `findings_coverage.go` — `securityFindingsCoverageRoutes`: `GET /api/v0/security/findings/coverage`.
- `cve_correlation.go` — `securityCVECorrelationRoutes`: `GET /api/v0/security/cve/{cve_id}/correlation`.
- `posture.go` — `securityPostureRoutes`: `GET /api/v0/security/posture`.
- `remediation.go` — `securityRemediationRoutes`: `GET /api/v0/security/remediation/top-actions`.
- `remediation_resources.go` — `remediationResourcesRoutes`: `GET /api/v0/security/remediation/resources`.
- `network_groups.go` — `networkGroupsRoutes`: `GET /api/v0/security/network/security-groups`.
- `sg_rules.go` — `sgRulesRoutes`: `GET /api/v0/cloud/security-groups/rules`.
- `edge_cloudflare.go` — `edgeCloudflareRoutes`: `GET /api/v0/security/edge/cloudflare`.
- `cloudtrail_activity.go` — `securityCloudTrailActivityRoutes`: `GET /api/v0/security/cloudtrail/activity`.
- `compute_posture.go` — `securityComputePostureRoutes`: `GET /api/v0/security/compute-posture` and `GET /api/v0/security/compute-posture/summary`.
- `remediation_progress.go` — `securityRemediationProgressRoutes`: `GET /api/v0/security/remediation/progress`.
- `trusted_advisor.go` — `securityTrustedAdvisorRoutes`: `GET /api/v0/security/trusted-advisor/checks/summary`, `/checks`, and `/resources`.

Concatenated by `go/internal/query/openapi/spec.go`.
