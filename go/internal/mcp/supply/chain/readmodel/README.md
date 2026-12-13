# Supply-Chain Read-Model & Advisory Parity MCP Tools

Defines the MCP tool schemas (`Tools()`) and internal HTTP request selectors
(`Route(toolName, args)`) for:

- `list_advisories` -> `GET /api/v0/supply-chain/advisories`
- `get_vulnerability_detail` -> `GET /api/v0/supply-chain/vulnerabilities/{advisory_id}`
- `list_sbom_components` -> `GET /api/v0/supply-chain/sbom-components`
- `list_code_scanning_alerts` -> `GET /api/v0/supply-chain/code-scanning/alerts`
- `list_secret_scanning_alerts` -> `GET /api/v0/supply-chain/secret-scanning/alerts`

`list_secret_scanning_alerts` is strictly metadata-only and never returns raw
secrets, matched snippets, SARIF messages, or free-text dismissal comments.
