# parser/deploy/config

`config` (`parser/deploy/config`) implements metadata-only structural extraction for `deploy_config`
files under the metadata-only content-store policy:

- Deployment XML: WEB-INF/web.xml, WEB-INF/web-*.xml, `components.xml`,
  `pages.xml`, `context.xml`, `server.xml`
- Java `.properties`: Spring/Seam/JDBC/Hibernate/Catalina/log4j properties and
  `.properties` files under `config/`, `conf/`, `src/main/resources/`,
  `web-inf/`, or `meta-inf/`
- Jinja2 server configuration templates: `*.xml.j2`, `*.xml.jinja`, `*.xml.jinja2`,
  `*.properties.j2`, `*.properties.jinja`, `*.properties.jinja2` (excluding `phpunit.xml.*` and
  `settings.xml.*`)

## Output and redaction contract

`Parse` and `ParseBytes` return a standard parser payload containing only
non-secret structural metadata inside `payload["variables"]` (`entity_type = "Variable"`),
each marked with `"source_cache_withheld": true` and deterministic
`(line_number, name)` disambiguation:

- `datasource`: `datasource:<id>`
- `jndi_resource`: `jndi_resource:<jndi>`
- `servlet_declaration`: `servlet_declaration:<name>`
- `secret_reference`: `secret_reference:<provider>:<key>` (`vault`,
  `ansible_vault`, `ssm`, `env`, `jasypt`, `placeholder`,
  `properties_placeholder`)

Literal secret values (passwords, API keys/tokens, Jasypt ENC(...) ciphertext,
`$ANSIBLE_VAULT` blobs, JDBC URL `user:pass@` userinfo or password parameters,
and Jinja `default('...')` / `{% set ... %}` literals) are stripped and never
emitted. Malformed XML and oversized inputs (> `MaxBytesPerFile`) fail safe with empty
entities and zero raw-source fallback.
