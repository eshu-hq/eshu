// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/content/shape"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func assertNoDeployConfigSecretLeak(t *testing.T, snap RepositorySnapshot, envelopes []facts.Envelope, relativePath string, secrets ...string) {
	t.Helper()

	if got := contentFact(t, envelopes, relativePath).Payload["content_body"]; got != "" {
		t.Fatalf("%s: content_body = %#v, want empty", relativePath, got)
	}
	for _, secret := range secrets {
		assertNoSeedInAnyFact(t, envelopes, secret)
	}

	rawParsed, err := json.Marshal(snap.FileData)
	if err != nil {
		t.Fatalf("%s: marshal FileData: %v", relativePath, err)
	}
	parsedJSON := string(rawParsed)
	for _, secret := range secrets {
		if strings.Contains(parsedJSON, secret) {
			t.Fatalf("%s: FileData leaked %q in %s", relativePath, secret, parsedJSON)
		}
	}

	var cfBody, cfDigest, cfLang string
	var cfMatched bool
	for _, cf := range snap.ContentFiles {
		if cf.RelativePath == relativePath {
			cfMatched = true
			cfBody = cf.Body
			cfDigest = cf.Digest
			cfLang = cf.Language
			if cf.Body != "" {
				t.Fatalf("%s: ContentFiles.Body = %q, want empty", relativePath, cf.Body)
			}
		}
	}
	if !cfMatched {
		for _, meta := range snap.ContentFileMetas {
			if meta.RelativePath == relativePath {
				cfMatched = true
				cfDigest = meta.Digest
				cfLang = meta.Language
			}
		}
	}
	if !cfMatched {
		t.Fatalf("%s: file missing from both ContentFiles and ContentFileMetas", relativePath)
	}

	var shapeEntities []shape.Entity
	for _, ce := range snap.ContentEntities {
		if ce.RelativePath != relativePath {
			continue
		}
		if ce.SourceCache != "" {
			t.Fatalf("%s: snap ContentEntities SourceCache = %q, want empty", relativePath, ce.SourceCache)
		}
		shapeEntities = append(shapeEntities, shape.Entity{
			Name:       ce.EntityName,
			LineNumber: ce.StartLine,
			EndLine:    ce.EndLine,
			Language:   ce.Language,
			Metadata:   cloneAnyMap(ce.Metadata),
		})
	}

	for _, env := range envelopes {
		if env.FactKind != "content_entity" {
			continue
		}
		if env.Payload["relative_path"] != relativePath && env.Payload["content_path"] != relativePath {
			continue
		}
		if env.Payload["source_cache"] != "" {
			t.Fatalf("%s: content_entity source_cache = %#v, want empty", relativePath, env.Payload["source_cache"])
		}
	}

	mat, err := shape.Materialize(shape.Input{
		RepoID:       "repository:test-deploy",
		SourceSystem: "git",
		Files: []shape.File{{
			Path:          relativePath,
			Body:          cfBody,
			Digest:        cfDigest,
			Language:      cfLang,
			EntityBuckets: map[string][]shape.Entity{"variables": shapeEntities},
		}},
	})
	if err != nil {
		t.Fatalf("%s: shape.Materialize: %v", relativePath, err)
	}
	for _, rec := range mat.Records {
		if rec.Body != "" {
			t.Fatalf("%s: materialized Record.Body = %q, want empty", relativePath, rec.Body)
		}
	}
	for _, ent := range mat.Entities {
		if ent.SourceCache != "" {
			t.Fatalf("%s: materialized Entity.SourceCache = %q, want empty", relativePath, ent.SourceCache)
		}
		rawEnt, _ := json.Marshal(ent)
		for _, secret := range secrets {
			if strings.Contains(string(rawEnt), secret) {
				t.Fatalf("%s: materialized Entity leaked %q in %s", relativePath, secret, string(rawEnt))
			}
		}
	}
}

func deployConfigMatrixCases() []struct {
	name         string
	path         string
	body         string
	seeds        []string
	wantEntities bool
} {
	return []struct {
		name         string
		path         string
		body         string
		seeds        []string
		wantEntities bool
	}{
		{
			name: "web_xml_literal_password",
			path: "WEB-INF/web.xml",
			body: `<web-app>
  <servlet><servlet-name>PayServlet</servlet-name><servlet-class>com.acme.PayServlet</servlet-class>
    <init-param><param-name>apiSecret</param-name><param-value>SEED_WEB_XML_SECRET_001</param-value></init-param>
    <init-param><param-name>vaultKey</param-name><param-value>${ENV_PAY_TOKEN}</param-value></init-param>
  </servlet>
  <servlet-mapping><servlet-name>PayServlet</servlet-name><url-pattern>/pay/*</url-pattern></servlet-mapping>
  <env-entry><env-entry-name>dbPassword</env-entry-name><env-entry-value>SEED_ENV_ENTRY_002</env-entry-value></env-entry>
</web-app>`,
			seeds:        []string{"SEED_WEB_XML_SECRET_001", "SEED_ENV_ENTRY_002"},
			wantEntities: true,
		},
		{
			name: "context_xml_jdbc_userinfo_and_jasypt",
			path: "META-INF/context.xml",
			body: `<Context>
  <Resource name="jdbc/AppDS" type="javax.sql.DataSource" driverClassName="org.postgresql.Driver"
    url="jdbc:postgresql://seeduser:SEED_CTX_URL_PASS_003@db.internal:5432/app?password=SEED_CTX_QP_004"
    username="app_ro" password="SEED_CTX_ATTR_005" />
  <Resource name="jms/Queue" type="javax.jms.ConnectionFactory"
    factory="org.apache.activemq.jndi.JNDIReferenceFactory"
    password="ENC(SEED_JASYPT_CIPHER_006)" />
</Context>`,
			seeds:        []string{"seeduser", "SEED_CTX_URL_PASS_003", "SEED_CTX_QP_004", "SEED_CTX_ATTR_005", "SEED_JASYPT_CIPHER_006"},
			wantEntities: true,
		},
		{
			name: "server_xml_global_naming_resources",
			path: "conf/server.xml",
			body: `<Server port="8005" shutdown="SEED_SHUTDOWN_007">
  <GlobalNamingResources>
    <Resource name="jdbc/Shared" type="javax.sql.DataSource" url="jdbc:mysql://u:SEED_SRV_URL_008@mysql.local:3306/shared" username="ro" password="SEED_SRV_ATTR_009" />
  </GlobalNamingResources>
</Server>`,
			seeds:        []string{"SEED_SHUTDOWN_007", "SEED_SRV_URL_008", "SEED_SRV_ATTR_009"},
			wantEntities: true,
		},
		{
			name: "components_and_pages_xml",
			path: "WEB-INF/components.xml",
			body: `<components>
  <component name="authMgr" class="com.acme.AuthMgr" jndi-name="java:comp/AuthMgr">
    <property name="signingSecret">SEED_SEAM_SECRET_010</property>
  </component>
</components>`,
			seeds:        []string{"SEED_SEAM_SECRET_010"},
			wantEntities: true,
		},
		{
			name:         "pages_xml_navigation",
			path:         "WEB-INF/pages.xml",
			body:         `<pages><page view-id="/admin.xhtml" action="#{adminAction.open}"><param name="token" value="SEED_PAGES_VAL_011"/></page></pages>`,
			seeds:        []string{"SEED_PAGES_VAL_011"},
			wantEntities: true,
		},
		{
			name: "properties_all_secret_patterns",
			path: "src/main/resources/application.properties",
			body: `spring.datasource.url=jdbc:postgresql://propuser:SEED_PROP_URL_012@pg.prod:5432/orders?password=SEED_PROP_QP_013
spring.datasource.username=orders_app
spring.datasource.password=SEED_PROP_PASS_014
vault.token=vault://secret/data/orders/api#key
ssm.key=ssm:/prod/orders/secret_key
jasypt.secret=ENC(SEED_PROP_ENC_015)
ansible.secret=$ANSIBLE_VAULT;1.1;AES256;SEED_ANSIBLE_CIPHER_016
oauth.client_secret=${oauth.secret:SEED_PROP_FALLBACK_017}
`,
			seeds:        []string{"propuser", "SEED_PROP_URL_012", "SEED_PROP_QP_013", "SEED_PROP_PASS_014", "SEED_PROP_ENC_015", "SEED_ANSIBLE_CIPHER_016", "SEED_PROP_FALLBACK_017"},
			wantEntities: true,
		},
		{
			name:         "config_dir_properties",
			path:         "config/hibernate.properties",
			body:         "hibernate.connection.url=jdbc:postgresql://huser:SEED_HIB_018@hib.local:5432/app\nhibernate.connection.password=SEED_HIB_PASS_019\n",
			seeds:        []string{"huser", "SEED_HIB_018", "SEED_HIB_PASS_019"},
			wantEntities: true,
		},
		{
			name: "jinja2_xml_default_fallback_and_set",
			path: "templates/context.xml.j2",
			body: `{% set hardcoded = "SEED_J2_SET_020" %}
<Context>
  <Resource name="jdbc/Templated" type="javax.sql.DataSource"
    url="jdbc:postgresql://{{ db_host }}:5432/orders"
    username="tmpl_ro"
    password="{{ db_password | default('SEED_J2_DEFAULT_021') }}"
    ssmKey="{{ lookup('aws_ssm', '/prod/tmpl/secret') }}" />
</Context>`,
			seeds:        []string{"SEED_J2_SET_020", "SEED_J2_DEFAULT_021"},
			wantEntities: true,
		},
		{
			name: "jinja2_properties_default_fallback_and_set",
			path: "templates/application.properties.jinja2",
			body: `{% set secret = "SEED_J2_PROP_SET_022" %}
spring.datasource.url=jdbc:postgresql://{{ db_host }}:5432/billing
spring.datasource.password={{ billing_secret | default('SEED_J2_PROP_DEF_023') }}
`,
			seeds:        []string{"SEED_J2_PROP_SET_022", "SEED_J2_PROP_DEF_023"},
			wantEntities: true,
		},
		{
			name:         "malformed_xml_fails_safe_zero_raw_source",
			path:         "WEB-INF/web.xml",
			body:         `<web-app><servlet><servlet-name>Ok</servlet-name></servlet><unclosed SEED_MALFORMED_024="abc"`,
			seeds:        []string{"SEED_MALFORMED_024", "Ok"},
			wantEntities: false,
		},
		{
			name:         "oversized_xml_fails_safe_zero_raw_source",
			path:         "context.xml",
			body:         `<Context><Resource name="jdbc/Big" password="SEED_OVERSIZED_025" ` + strings.Repeat("a", (1<<20)+128) + `/></Context>`,
			seeds:        []string{"SEED_OVERSIZED_025", "jdbc/Big"},
			wantEntities: false,
		},
		{
			name: "xml_jndi_property_secret_and_colon_rejected",
			path: "WEB-INF/components.xml",
			body: `<components>
  <component name="authMgr" class="com.acme.AuthMgr">
    <property name="jndiPassword">SEED_JNDI_PASS_026</property>
    <property name="jndiUser">svc:SEED_JNDI_USER_027</property>
  </component>
</components>`,
			seeds:        []string{"SEED_JNDI_PASS_026", "SEED_JNDI_USER_027"},
			wantEntities: true,
		},
		{
			name: "resource_jndi_property_secret_does_not_leak",
			path: "META-INF/context.xml",
			body: `<Context>
  <Resource name="jdbc/app" type="javax.sql.DataSource" url="jdbc:postgresql://db.internal:5432/app">
    <property name="jndiPassword" value="SEED_RES_JNDI_PASS_028"/>
  </Resource>
</Context>`,
			seeds:        []string{"SEED_RES_JNDI_PASS_028"},
			wantEntities: true,
		},
		{
			name: "vault_and_jdbc_at_slash_semi_query_leaks_blocked",
			path: "src/main/resources/application.properties",
			body: `vault.ref=vault://role:p@SEED_VAULT_AT_029@vault.internal/secret/data/app#key
spring.datasource.ora.url=jdbc:oracle:thin:scott/p@SEED_ORA_AT_030@//db.internal:1521/orcl?pass=SEED_ORA_QP_031
spring.datasource.pg1.url=jdbc:postgresql://pguser:443/SEED_PG_SLASH_032@pg.internal:5432/mydb
spring.datasource.pg2.url=jdbc:postgresql://pguser:998877;SEED_PG_SEMI_033@pg.internal:5432/mydb
spring.datasource.h2.url=jdbc:h2:mem:testdb?pass=SEED_H2_QP_034
`,
			seeds:        []string{"SEED_VAULT_AT_029", "SEED_ORA_AT_030", "SEED_ORA_QP_031", "pguser", "SEED_PG_SLASH_032", "SEED_PG_SEMI_033", "SEED_H2_QP_034"},
			wantEntities: true,
		},
		{
			name: "spring_and_posix_default_fallbacks_blocked",
			path: "config/application.properties",
			body: `p1.password=${DB_PASS-SEED_FALLBACK_035}
p2.password=${DB_PASS=SEED_FALLBACK_036}
p3.password=${DB_PASS:SEED_FALLBACK_037}
p4.password=${DB_PASS:-SEED_FALLBACK_038}
spring.datasource.url=jdbc:postgresql://${DB_HOST:SEED_HOST_039}:5432/${DB_NAME:SEED_DB_040}
spring.datasource.username=${DB_PASS:SEED_USER_PASS_041}
spring.datasource.jndi-name=java:comp/env/jdbc/${JNDI_ENV:SEED_JNDI_DEF_042}
spring.datasource.name=${DS_NAME:SEED_DS_DEF_043}
`,
			seeds:        []string{"SEED_FALLBACK_035", "SEED_FALLBACK_036", "SEED_FALLBACK_037", "SEED_FALLBACK_038", "SEED_HOST_039", "SEED_DB_040", "SEED_USER_PASS_041", "SEED_JNDI_DEF_042", "SEED_DS_DEF_043"},
			wantEntities: true,
		},
		{
			name: "jinja_lookup_args_apostrophe_and_jinja_extension",
			path: "templates/application.properties.jinja",
			body: `{# Don't expose anything here #}
spring.datasource.url=jdbc:postgresql://pg.internal:5432/appdb
spring.datasource.password={{ lookup('hashi_vault', 'secret/data/app/db secret_id=SEED_J2_SID_044 token = SEED_J2_TOK_045 TOKEN=SEED_J2_UP_046') }}
aws.ssm.secret={{ lookup('aws_ssm', '/prod/app/key aws_secret_key=SEED_J2_AWS_047') }}
`,
			seeds:        []string{"SEED_J2_SID_044", "SEED_J2_TOK_045", "SEED_J2_UP_046", "SEED_J2_AWS_047"},
			wantEntities: true,
		},
		{
			name: "context_xml_jinja_apostrophe_comment",
			path: "conf/context.xml.jinja",
			body: `{# Don't truncate template #}
<Context>
  <Resource name="jdbc/AppDS" type="javax.sql.DataSource" url="jdbc:postgresql://pg.internal:5432/appdb" password="{{ lookup('hashi_vault', 'secret=secret/data/app:pw token = SEED_XML_J2_TOK_048') }}" />
</Context>`,
			seeds:        []string{"SEED_XML_J2_TOK_048"},
			wantEntities: true,
		},
	}
}

func TestDeployConfigNegativeSecretMatrixAcrossFormats(t *testing.T) {
	t.Parallel()

	for _, tc := range deployConfigMatrixCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			snap, envelopes := snapshotWithPolicy(t, parser.DefaultRegistry(), tc.path, tc.body)
			assertNoDeployConfigSecretLeak(t, snap, envelopes, tc.path, tc.seeds...)

			var entityCount int
			for _, env := range envelopes {
				if env.FactKind == "content_entity" && (env.Payload["relative_path"] == tc.path || env.Payload["content_path"] == tc.path) {
					entityCount++
				}
			}
			if tc.wantEntities && entityCount == 0 {
				t.Fatalf("%s: expected content_entity facts for valid metadata file, got 0", tc.path)
			}
			if !tc.wantEntities && entityCount != 0 {
				t.Fatalf("%s: fail-safe input emitted %d content_entity facts, want 0", tc.path, entityCount)
			}
		})
	}
}

func TestDeployConfigLogsEmitZeroRawSecret(t *testing.T) {
	buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
	})

	registry := parser.DefaultRegistry()
	engine, err := parser.NewEngine(registry, parser.NewRuntime())
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	observedAt, _ := time.Parse(time.RFC3339, policyObservedAt)
	snapshotter := NativeRepositorySnapshotter{Engine: engine, Registry: registry, Logger: slog.Default()}
	source := &GitSource{Logger: slog.Default()}

	for _, tc := range deployConfigMatrixCases() {
		buf.Reset()
		repoRoot := t.TempDir()
		writeCollectorTestFile(t, filepath.Join(repoRoot, ".git", "HEAD"), "ref: refs/heads/main\n")
		writeCollectorTestFile(t, filepath.Join(repoRoot, filepath.FromSlash(tc.path)), tc.body)
		resolved, evalErr := filepath.EvalSymlinks(repoRoot)
		if evalErr != nil {
			resolved = repoRoot
		}
		snapshot, snapErr := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{RepoPath: resolved})
		if snapErr != nil {
			t.Fatalf("%s: SnapshotRepository: %v", tc.path, snapErr)
		}
		ctx := source.withStreamDropRecorder(context.Background())
		collected := buildStreamingGenerationWithContext(
			ctx, resolved,
			repositoryidentity.Metadata{ID: "repo://example/policy", Name: "policy"},
			"run", observedAt, snapshot, false, "",
		)
		_ = drainFactChannel(collected.Facts)

		logged := buf.String()
		if !strings.Contains(logged, "collector snapshot stage completed") {
			t.Fatalf("%s: expected collector snapshot stage completed log line, got:\n%s", tc.path, logged)
		}
		if !strings.Contains(logged, "git content store policy applied") {
			t.Fatalf("%s: expected git content store policy applied log line, got:\n%s", tc.path, logged)
		}
		for _, secret := range tc.seeds {
			if strings.Contains(logged, secret) {
				t.Fatalf("%s: structured logs leaked %q:\n%s", tc.path, secret, logged)
			}
		}
	}
}
