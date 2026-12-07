// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustPayloadJSON(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal(payload): %v", err)
	}
	return string(raw)
}

func assertContainsNone(t *testing.T, payload map[string]any, secrets ...string) {
	t.Helper()
	serialized := mustPayloadJSON(t, payload)
	for _, secret := range secrets {
		if strings.Contains(serialized, secret) {
			t.Fatalf("payload leaked forbidden literal %q in JSON:\n%s", secret, serialized)
		}
	}
}

func variablesFromPayload(t *testing.T, payload map[string]any) []map[string]any {
	t.Helper()
	raw, ok := payload["variables"]
	if !ok {
		t.Fatalf("payload missing variables key: %v", payload)
	}
	rows, ok := raw.([]map[string]any)
	if !ok {
		t.Fatalf("payload[variables] has type %T, want []map[string]any", raw)
	}
	for i, row := range rows {
		if withheld, _ := row["source_cache_withheld"].(bool); !withheld {
			t.Errorf("row[%d] source_cache_withheld = %v, want true", i, row["source_cache_withheld"])
		}
		if src, hasSource := row["source"]; hasSource && src != "" {
			t.Errorf("row[%d] unexpectedly carries non-empty source %q", i, src)
		}
		if line, _ := row["line_number"].(int); line < 1 {
			t.Errorf("row[%d] line_number = %v, want >= 1", i, row["line_number"])
		}
		if name, _ := row["name"].(string); name == "" {
			t.Errorf("row[%d] empty name", i)
		}
	}
	return rows
}

func TestParseBytesWebXMLServletsFiltersListenersAndJNDI(t *testing.T) {
	src := `<?xml version="1.0" encoding="UTF-8"?>
<web-app>
  <servlet>
    <servlet-name>OrdersServlet</servlet-name>
    <servlet-class>com.example.OrdersServlet</servlet-class>
    <init-param>
      <param-name>apiSecret</param-name>
      <param-value>LITERAL_XML_INIT_SECRET_999</param-value>
    </init-param>
    <init-param>
      <param-name>vaultToken</param-name>
      <param-value>${ENV_ORDERS_TOKEN}</param-value>
    </init-param>
  </servlet>
  <servlet-mapping>
    <servlet-name>OrdersServlet</servlet-name>
    <url-pattern>/api/orders/*</url-pattern>
    <url-pattern>/v1/orders</url-pattern>
  </servlet-mapping>
  <filter>
    <filter-name>AuthFilter</filter-name>
    <filter-class>com.example.AuthFilter</filter-class>
  </filter>
  <filter-mapping>
    <filter-name>AuthFilter</filter-name>
    <url-pattern>/*</url-pattern>
  </filter-mapping>
  <listener>
    <listener-class>com.example.BootstrapListener</listener-class>
  </listener>
  <resource-ref>
    <res-ref-name>jdbc/OrdersDB</res-ref-name>
    <res-type>javax.sql.DataSource</res-type>
  </resource-ref>
  <resource-ref>
    <res-ref-name>mail/Session</res-ref-name>
    <res-type>javax.mail.Session</res-type>
  </resource-ref>
</web-app>`

	payload, err := ParseBytes("WEB-INF/web.xml", []byte(src), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "LITERAL_XML_INIT_SECRET_999")

	rows := variablesFromPayload(t, payload)
	seenKinds := map[string]int{}
	var foundOrders bool
	for _, r := range rows {
		seenKinds[r["config_kind"].(string)]++
		if r["name"] == "servlet_declaration:OrdersServlet" {
			foundOrders = true
			if r["declaration_kind"] != DeclarationKindServlet {
				t.Errorf("OrdersServlet declaration_kind = %v", r["declaration_kind"])
			}
			if r["class_name"] != "com.example.OrdersServlet" {
				t.Errorf("OrdersServlet class_name = %v", r["class_name"])
			}
			if r["url_pattern"] != "/api/orders/*" {
				t.Errorf("OrdersServlet url_pattern = %v", r["url_pattern"])
			}
		}
	}
	if !foundOrders {
		t.Fatalf("expected servlet_declaration:OrdersServlet in %v", rows)
	}
	if seenKinds[ConfigKindServletDeclaration] < 3 {
		t.Errorf("expected servlet + filter + listener, got %d", seenKinds[ConfigKindServletDeclaration])
	}
	if seenKinds[ConfigKindJNDIResource] < 2 {
		t.Errorf("expected 2 jndi_resource rows, got %d", seenKinds[ConfigKindJNDIResource])
	}
	if seenKinds[ConfigKindSecretReference] != 1 {
		t.Errorf("expected 1 secret_reference row (for ${ENV_ORDERS_TOKEN}), got %d: %v", seenKinds[ConfigKindSecretReference], rows)
	}
}

func TestParseBytesContextAndServerXMLRedactsPasswordsAndUserinfo(t *testing.T) {
	src := `<Server port="8005" shutdown="SHUTDOWN_SEED_TOKEN">
  <GlobalNamingResources>
    <Resource name="jdbc/CoreDB" type="javax.sql.DataSource" driverClassName="org.postgresql.Driver"
      url="jdbc:postgresql://pguser:TOPSECRET_URL_PASS_888@pg-primary.internal:5432/coredb?password=QUERY_PASS_777&amp;sslmode=require"
      username="app_ro" password="ATTR_LITERAL_PASS_666" />
    <Resource name="jms/EventsBroker" type="javax.jms.ConnectionFactory"
      factory="org.apache.activemq.jndi.JNDIReferenceFactory"
      url="tcp://broker.internal:61616" username="broker_app" password="ENC(CIPHER_PAYLOAD_555)" />
  </GlobalNamingResources>
</Server>`

	payload, err := ParseBytes("conf/server.xml", []byte(src), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"SHUTDOWN_SEED_TOKEN",
		"TOPSECRET_URL_PASS_888",
		"QUERY_PASS_777",
		"ATTR_LITERAL_PASS_666",
		"CIPHER_PAYLOAD_555",
		"pguser",
	)

	rows := variablesFromPayload(t, payload)
	var ds, jms, jasypt map[string]any
	for _, r := range rows {
		switch r["config_kind"] {
		case ConfigKindDatasource:
			ds = r
		case ConfigKindJNDIResource:
			jms = r
		case ConfigKindSecretReference:
			if r["provider"] == ProviderJasypt {
				jasypt = r
			}
		}
	}
	if ds == nil {
		t.Fatalf("expected datasource row, got %v", rows)
	}
	if ds["host"] != "pg-primary.internal" || ds["port"] != "5432" || ds["schema"] != "coredb" || ds["username"] != "app_ro" {
		t.Errorf("unexpected datasource fields: %v", ds)
	}
	if ds["jndi_name"] != "jdbc/CoreDB" || ds["driver"] != "org.postgresql.Driver" {
		t.Errorf("unexpected datasource jndi/driver: %v", ds)
	}
	if jms == nil || jms["factory"] != "org.apache.activemq.jndi.JNDIReferenceFactory" || jms["host"] != "broker.internal" {
		t.Errorf("unexpected jndi_resource: %v", jms)
	}
	if jasypt == nil || strings.Contains(mustPayloadJSON(t, payload), "CIPHER_PAYLOAD") {
		t.Errorf("expected jasypt secret_reference without ciphertext, got %v", jasypt)
	}
}

func TestParseBytesPropertiesAndAllSecretProviders(t *testing.T) {
	src := `# Spring application config
spring.datasource.url=jdbc:mysql://secretuser:RAW_JDBC_PASS_111@mysql.prod.local:3306/billing?password=QP_SECRET_222
spring.datasource.driver-class-name=com.mysql.cj.jdbc.Driver
spring.datasource.username=billing_svc
spring.datasource.password=RAW_PROP_PASS_333
spring.datasource.read.jndi-name=java:comp/env/jdbc/BillingRead
spring.datasource.read.password=${BILLING_READ_PASSWORD}
spring.mvc.servlet.path=/billing-api
vault.db.password=vault://secret/data/billing/db#password
aws.api.token=ssm:/prod/billing/api_token
jasypt.key=ENC(SECRET_CIPHERTEXT_444)
ansible.secret=$ANSIBLE_VAULT;1.1;AES256;DEADBEEF_CIPHER_HEX_555
oauth.client_secret=${oauth.secret.key:DEFAULT_FALLBACK_LITERAL_666}
`
	payload, err := ParseBytes("src/main/resources/application.properties", []byte(src), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"RAW_JDBC_PASS_111",
		"QP_SECRET_222",
		"RAW_PROP_PASS_333",
		"SECRET_CIPHERTEXT_444",
		"DEADBEEF_CIPHER_HEX_555",
		"DEFAULT_FALLBACK_LITERAL_666",
		"secretuser",
	)

	rows := variablesFromPayload(t, payload)
	providers := map[string]bool{}
	var hasBillingDS, hasServlet bool
	for _, r := range rows {
		switch r["config_kind"] {
		case ConfigKindDatasource:
			if r["host"] == "mysql.prod.local" {
				if r["port"] != "3306" || r["schema"] != "billing" || r["username"] != "billing_svc" {
					t.Errorf("unexpected datasource fields: %v", r)
				}
				hasBillingDS = true
			}
		case ConfigKindServletDeclaration:
			hasServlet = true
			if r["url_pattern"] != "/billing-api" || r["declaration_kind"] != DeclarationKindFramework {
				t.Errorf("unexpected servlet framework row: %v", r)
			}
		case ConfigKindSecretReference:
			p, _ := r["provider"].(string)
			providers[p] = true
		}
	}
	if !hasBillingDS || !hasServlet {
		t.Fatalf("expected mysql billing datasource and framework servlet rows, got %v", rows)
	}
	for _, wantProvider := range []string{
		ProviderEnv,
		ProviderVault,
		ProviderSSM,
		ProviderJasypt,
		ProviderAnsibleVault,
		ProviderPropertiesPlaceholder,
	} {
		if !providers[wantProvider] {
			t.Errorf("missing secret_reference provider %q; got %v", wantProvider, providers)
		}
	}
}

func TestParseBytesJinja2TemplatesRedactsDefaultFallbacksAndSetBlocks(t *testing.T) {
	xmlTemplate := `{% set hardcoded = "JINJA_SET_SECRET_ALPHA" %}
{# Comment holding JINJA_COMMENT_SECRET #}
<Context>
  <Resource name="jdbc/{{ app_ds_name }}" type="javax.sql.DataSource"
    url="jdbc:postgresql://{{ db_host }}:5432/{{ db_schema | default('prod_db') }}"
    username="{{ db_user | default('LITERAL_USER_BETA') }}"
    password="{{ db_password | default('LITERAL_PASS_GAMMA') }}"
    apiToken="{{ lookup('aws_ssm', '/prod/app/api_token') }}"
    vaultKey="{{ lookup('hashi_vault', 'secret=secret/data/app/db:key') }}" />
</Context>`

	payload, err := ParseBytes("deploy/context.xml.j2", []byte(xmlTemplate), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"JINJA_SET_SECRET_ALPHA",
		"LITERAL_USER_BETA",
		"LITERAL_PASS_GAMMA",
	)

	rows := variablesFromPayload(t, payload)
	providers := map[string]bool{}
	var dsCount int
	for _, r := range rows {
		if r["source_format"] != SourceFormatJinja2XML {
			t.Errorf("source_format = %v, want %q", r["source_format"], SourceFormatJinja2XML)
		}
		if r["config_kind"] == ConfigKindDatasource {
			dsCount++
		}
		if r["config_kind"] == ConfigKindSecretReference {
			providers[r["provider"].(string)] = true
		}
	}
	if dsCount == 0 {
		t.Fatalf("expected datasource extracted from context.xml.j2")
	}
	if !providers[ProviderPlaceholder] || !providers[ProviderSSM] || !providers[ProviderVault] {
		t.Errorf("expected %s, %s, %s providers; got %v", ProviderPlaceholder, ProviderSSM, ProviderVault, providers)
	}
}

func TestParseBytesSameLineDisambiguationAndMalformedOrOversizedFailSafe(t *testing.T) {
	sameLineXML := `<web-app><listener><listener-class>a.Same</listener-class></listener><listener><listener-class>a.Same</listener-class></listener></web-app>`
	payload, err := ParseBytes("WEB-INF/web.xml", []byte(sameLineXML), false)
	if err != nil {
		t.Fatalf("ParseBytes same-line: %v", err)
	}
	rows := variablesFromPayload(t, payload)
	if len(rows) != 2 {
		t.Fatalf("expected 2 same-line rows, got %d: %v", len(rows), rows)
	}
	if rows[0]["name"] == rows[1]["name"] {
		t.Fatalf("same-line declarations collided on name %q", rows[0]["name"])
	}

	malformed := `<web-app><servlet><servlet-name>Ok</servlet-name></servlet><unclosed SECRET_TOKEN_LEAK="abc"`
	badPayload, err := ParseBytes("WEB-INF/web.xml", []byte(malformed), false)
	if err != nil {
		t.Fatalf("ParseBytes malformed should fail safe without error, got %v", err)
	}
	assertContainsNone(t, badPayload, "SECRET_TOKEN_LEAK", "unclosed", "Ok")
	if got := variablesFromPayload(t, badPayload); len(got) != 0 {
		t.Fatalf("malformed XML emitted partial rows: %v", got)
	}

	oversized := append([]byte("<Context><Resource name=\"jdbc/Huge\" password=\"HUGE_SECRET_000\" "), make([]byte, MaxBytesPerFile+10)...)
	overPayload, err := ParseBytes("context.xml", oversized, false)
	if err != nil {
		t.Fatalf("ParseBytes oversized should fail safe, got %v", err)
	}
	assertContainsNone(t, overPayload, "HUGE_SECRET_000", "jdbc/Huge")
	if got := variablesFromPayload(t, overPayload); len(got) != 0 {
		t.Fatalf("oversized input emitted rows: %v", got)
	}
}

func TestParseBytesSeamXMLOracleSQLServerAndPropertiesJinja2(t *testing.T) {
	componentsXML := `<components>
  <component name="ordersAuthenticator" class="com.example.OrdersAuth" jndi-name="java:comp/OrdersAuth">
    <property name="apiKey">SEAM_LITERAL_SECRET_111</property>
  </component>
</components>`
	compPayload, err := ParseBytes("WEB-INF/components.xml", []byte(componentsXML), false)
	if err != nil {
		t.Fatalf("ParseBytes components.xml: %v", err)
	}
	assertContainsNone(t, compPayload, "SEAM_LITERAL_SECRET_111")
	compRows := variablesFromPayload(t, compPayload)
	if len(compRows) < 2 {
		t.Fatalf("expected framework + jndi_resource from components.xml, got %v", compRows)
	}

	pagesXML := `<pages><page view-id="/checkout.xhtml" action="#{checkoutBean.begin}"/></pages>`
	pagePayload, err := ParseBytes("WEB-INF/pages.xml", []byte(pagesXML), false)
	if err != nil {
		t.Fatalf("ParseBytes pages.xml: %v", err)
	}
	pageRows := variablesFromPayload(t, pagePayload)
	if len(pageRows) != 1 || pageRows[0]["framework"] != "seam" || pageRows[0]["url_pattern"] != "/checkout.xhtml" {
		t.Fatalf("unexpected pages.xml rows: %v", pageRows)
	}

	propJ2 := `{% set leaked = "SET_PROP_SECRET_222" %}
hibernate.connection.url=jdbc:oracle:thin:orauser/ORA_PASS_333@//ora.prod:1521/ordersvc
hibernate.connection.password={{ ora_pass | default('ORA_DEFAULT_PASS_444') }}
database.url=jdbc:sqlserver://mssql.prod:1433;databaseName=ledger;password=MSSQL_PASS_555
`
	pjPayload, err := ParseBytes("templates/hibernate.properties.j2", []byte(propJ2), false)
	if err != nil {
		t.Fatalf("ParseBytes properties.j2: %v", err)
	}
	assertContainsNone(t, pjPayload,
		"SET_PROP_SECRET_222",
		"orauser",
		"ORA_PASS_333",
		"ORA_DEFAULT_PASS_444",
		"MSSQL_PASS_555",
	)
	pjRows := variablesFromPayload(t, pjPayload)
	var sawOracle, sawMSSQL, sawPlaceholder bool
	for _, r := range pjRows {
		if r["source_format"] != SourceFormatJinja2Properties {
			t.Errorf("source_format = %v, want %q", r["source_format"], SourceFormatJinja2Properties)
		}
		if r["config_kind"] == ConfigKindDatasource {
			if r["host"] == "ora.prod" && r["port"] == "1521" && r["schema"] == "ordersvc" {
				sawOracle = true
			}
			if r["host"] == "mssql.prod" && r["port"] == "1433" && r["schema"] == "ledger" {
				sawMSSQL = true
			}
		}
		if r["config_kind"] == ConfigKindSecretReference && r["provider"] == ProviderPlaceholder {
			sawPlaceholder = true
		}
	}
	if !sawOracle || !sawMSSQL || !sawPlaceholder {
		t.Fatalf("missing expected rows (oracle=%v mssql=%v placeholder=%v): %v", sawOracle, sawMSSQL, sawPlaceholder, pjRows)
	}
}
