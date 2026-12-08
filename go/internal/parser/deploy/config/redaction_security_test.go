// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"strings"
	"testing"
)

func TestParseBytesXMLJNDIPropertyRedaction(t *testing.T) {
	cases := []struct {
		name         string
		path         string
		xml          string
		forbidden    []string
		wantJNDIName string
	}{
		{
			name: "property_jndiPassword_element_never_becomes_jndi_name",
			path: "WEB-INF/components.xml",
			xml: `<components>
  <component name="authMgr" class="com.example.AuthMgr">
    <property name="jndiPassword">LEAK_JNDI_PASS_1</property>
  </component>
</components>`,
			forbidden: []string{"LEAK_JNDI_PASS_1"},
		},
		{
			name: "resource_property_jndiPassword_attr_never_overwrites_resource_name",
			path: "META-INF/context.xml",
			xml: `<Context>
  <Resource name="jdbc/app" type="javax.sql.DataSource" url="jdbc:postgresql://db.internal:5432/app">
    <property name="jndiPassword" value="LEAK_JNDI_PASS_2"/>
  </Resource>
</Context>`,
			forbidden:    []string{"LEAK_JNDI_PASS_2"},
			wantJNDIName: "jdbc/app",
		},
		{
			name: "property_jndiUser_colon_secret_never_becomes_jndi_name",
			path: "WEB-INF/components.xml",
			xml: `<components>
  <component name="authMgr" class="com.example.AuthMgr">
    <property name="jndiUser">svc:LEAK_JNDI_USER_3</property>
  </component>
</components>`,
			forbidden: []string{"LEAK_JNDI_USER_3", "svc:"},
		},
		{
			name: "valid_property_jndiName_populates_when_safe",
			path: "META-INF/context.xml",
			xml: `<Context>
  <Resource type="javax.sql.DataSource" url="jdbc:postgresql://db.internal:5432/app">
    <property name="jndiName" value="java:comp/env/jdbc/RealDS"/>
  </Resource>
</Context>`,
			wantJNDIName: "java:comp/env/jdbc/RealDS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := ParseBytes(tc.path, []byte(tc.xml), false)
			if err != nil {
				t.Fatalf("ParseBytes: %v", err)
			}
			assertContainsNone(t, payload, tc.forbidden...)
			rows := variablesFromPayload(t, payload)
			if tc.wantJNDIName != "" {
				var matched bool
				for _, r := range rows {
					if r["jndi_name"] == tc.wantJNDIName {
						matched = true
					}
				}
				if !matched {
					t.Fatalf("expected jndi_name %q in rows %v", tc.wantJNDIName, rows)
				}
			}
		})
	}
}

func TestParseBytesVaultAndJDBCURIAtAndQueryLeaks(t *testing.T) {
	props := `vault.ref=vault://role:p@SECRET_VAULT_AT_1@vault.internal/secret/data/app#key
spring.datasource.ora1.url=jdbc:oracle:thin:scott/p@SEED_ORACLE_AT@//db.internal:1521/orcl?pass=LEAK_ORACLE_QP
spring.datasource.ora2.url=jdbc:oracle:thin:scott/p@SEED_ORACLE_COLON@db.internal:1521:orcl;oracle.net.ssl=true
spring.datasource.pgslash.url=jdbc:postgresql://pguser:443/LEAK_SLASH_PASS@pg.internal:5432/mydb
spring.datasource.pgsemi.url=jdbc:postgresql://pguser:998877;rest_LEAK@pg.internal:5432/mydb
spring.datasource.h2mem.url=jdbc:h2:mem:testdb?pass=LEAK_H2_QP
spring.datasource.pgqp.url=jdbc:postgresql://pg.internal:5432/pgqpdb?pass=LEAK_PG_QP
spring.datasource.pgmail.url=jdbc:postgresql://pg.internal:5432/maildb?user=alice@corp.com
`
	payload, err := ParseBytes("src/main/resources/application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"SECRET_VAULT_AT_1",
		"role:",
		"p@",
		"scott",
		"SEED_ORACLE_AT",
		"SEED_ORACLE_COLON",
		"LEAK_ORACLE_QP",
		"pguser",
		"443",
		"LEAK_SLASH_PASS",
		"998877",
		"rest_LEAK",
		"LEAK_H2_QP",
		"LEAK_PG_QP",
		"alice",
		"corp.com",
		"maildb",
	)

	rows := variablesFromPayload(t, payload)
	byDS := map[string]map[string]any{}
	var vaultRow map[string]any
	for _, r := range rows {
		if r["config_kind"] == ConfigKindDatasource {
			dsName, _ := r["datasource_name"].(string)
			byDS[dsName] = r
		}
		if r["config_kind"] == ConfigKindSecretReference && r["provider"] == ProviderVault {
			vaultRow = r
		}
	}
	if vaultRow == nil || vaultRow["ref_path"] != "vault.internal/secret/data/app#key" || vaultRow["key_name"] != "key" {
		t.Fatalf("unexpected vault row: %v", vaultRow)
	}

	checks := []struct {
		ds, host, port, schema string
	}{
		{"ora1", "db.internal", "1521", "orcl"},
		{"ora2", "db.internal", "1521", "orcl"},
		{"pgslash", "pg.internal", "5432", "mydb"},
		{"pgsemi", "pg.internal", "5432", "mydb"},
		{"h2mem", "", "", "testdb"},
		{"pgqp", "pg.internal", "5432", "pgqpdb"},
		{"pgmail", "", "", ""},
	}
	for _, want := range checks {
		got := byDS[want.ds]
		if got == nil {
			t.Fatalf("missing datasource %q in %v", want.ds, rows)
		}
		if got["host"] != want.host || got["port"] != want.port || got["schema"] != want.schema {
			t.Errorf("datasource %q got (host=%v port=%v schema=%v), want (%q %q %q)",
				want.ds, got["host"], got["port"], got["schema"], want.host, want.port, want.schema)
		}
	}

	// ?pass=LEAK must classify as secret even on a non-secret key name.
	if _, isSec := inspectValue("custom.url", "jdbc:h2:mem:testdb?pass=LEAK_H2_QP", SourceFormatProperties); !isSec {
		t.Fatalf("expected inspectValue to flag ?pass=LEAK as secret")
	}
	if !isSecretKeyName("db.pass") {
		t.Fatalf("expected isSecretKeyName(db.pass) to be true")
	}
}

func TestParseBytesSpringAndPOSIXDefaultFallbacksNeverLeak(t *testing.T) {
	props := `p1.password=${DB_PASS-FALLBACK_DASH}
p2.password=${DB_PASS=FALLBACK_EQ}
p3.password=${DB_PASS:FALLBACK_COLON}
p4.password=${DB_PASS:-FALLBACK_CDASH}
spring.datasource.url=jdbc:postgresql://${DB_HOST:LEAK_HOST_DEF}:5432/${DB_NAME:LEAK_SCHEMA_DEF}
spring.datasource.username=${DB_USER:LEAK_USER_DEF}
spring.datasource.jndi-name=java:comp/env/jdbc/${JNDI_ENV:LEAK_JNDI_DEF}
spring.datasource.name=${DS_NAME:LEAK_DS_DEF}
spring.datasource.leakuser.url=jdbc:postgresql://db.internal:5432/app
spring.datasource.leakuser.username=${DB_PASS:LEAK_PASS_IN_USER}
vault.secret=${vault:secret/data/app#k:LEAK_VAULT_DEF}
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes properties: %v", err)
	}
	assertContainsNone(t, payload,
		"FALLBACK_DASH",
		"FALLBACK_EQ",
		"FALLBACK_COLON",
		"FALLBACK_CDASH",
		"LEAK_HOST_DEF",
		"LEAK_SCHEMA_DEF",
		"LEAK_USER_DEF",
		"LEAK_JNDI_DEF",
		"LEAK_DS_DEF",
		"LEAK_PASS_IN_USER",
		"LEAK_VAULT_DEF",
		"DB_PASS:LEAK",
	)

	rows := variablesFromPayload(t, payload)
	var defaultDS, leakUserDS map[string]any
	envKeys := map[string]string{}
	for _, r := range rows {
		if r["config_kind"] == ConfigKindDatasource {
			if r["datasource_name"] == "${DS_NAME}" {
				defaultDS = r
			}
			if r["datasource_name"] == "leakuser" {
				leakUserDS = r
			}
		}
		if r["config_kind"] == ConfigKindSecretReference && r["config_key"] != "" {
			cfgKey, _ := r["config_key"].(string)
			refPath, _ := r["ref_path"].(string)
			envKeys[cfgKey] = refPath
		}
	}
	if defaultDS == nil {
		t.Fatalf("expected datasource with sanitized datasource_name ${DS_NAME}, got %v", rows)
	}
	if defaultDS["host"] != "${DB_HOST}" || defaultDS["schema"] != "${DB_NAME}" ||
		defaultDS["username"] != "${DB_USER}" || defaultDS["jndi_name"] != "java:comp/env/jdbc/${JNDI_ENV}" {
		t.Fatalf("unexpected sanitized datasource fields: %v", defaultDS)
	}
	if leakUserDS == nil || leakUserDS["username"] != "" {
		t.Fatalf("expected empty username when ${DB_PASS:...} supplied, got %v", leakUserDS)
	}
	for _, k := range []string{"p1.password", "p2.password", "p3.password", "p4.password"} {
		if envKeys[k] != "env:DB_PASS" {
			t.Errorf("%s ref_path = %q, want env:DB_PASS", k, envKeys[k])
		}
	}
	if envKeys["vault.secret"] != "secret/data/app#k" {
		t.Errorf("vault.secret ref_path = %q, want secret/data/app#k", envKeys["vault.secret"])
	}

	// XML Resource with ${DB_PASS:LEAK} in username and ${DB_HOST:LEAK} in url.
	xmlSrc := `<Context>
  <Resource name="jdbc/${APP_ENV:LEAK_XML_JNDI}" type="javax.sql.DataSource"
    url="jdbc:postgresql://${DB_HOST:LEAK_XML_HOST}:5432/${DB_NAME:LEAK_XML_DB}"
    username="${DB_PASS:LEAK_XML_PASS_USER}" />
</Context>`
	xmlPayload, err := ParseBytes("META-INF/context.xml", []byte(xmlSrc), false)
	if err != nil {
		t.Fatalf("ParseBytes XML: %v", err)
	}
	assertContainsNone(t, xmlPayload,
		"LEAK_XML_JNDI",
		"LEAK_XML_HOST",
		"LEAK_XML_DB",
		"LEAK_XML_PASS_USER",
		"DB_PASS:LEAK",
	)
	xmlRows := variablesFromPayload(t, xmlPayload)
	for _, r := range xmlRows {
		if r["config_kind"] == ConfigKindDatasource {
			if r["username"] != "" {
				t.Fatalf("expected empty XML datasource username when ${DB_PASS:...} supplied, got %v", r["username"])
			}
			if r["host"] != "${DB_HOST}" || r["schema"] != "${DB_NAME}" || r["jndi_name"] != "jdbc/${APP_ENV}" {
				t.Fatalf("unexpected sanitized XML datasource fields: %v", r)
			}
		}
	}
}

func TestParseBytesJinjaLookupArgsAndApostropheComments(t *testing.T) {
	tmpl := `{# Don't touch this apostrophe #}
<Context>
  <Resource name="jdbc/AppAfterComment" type="javax.sql.DataSource"
    url="jdbc:postgresql://pg.internal:5432/appdb"
    v1="{{ lookup('hashi_vault', 'secret/data/app/db secret_id=LEAK_SECRET_ID') }}"
    v2="{{ lookup('hashi_vault', 'secret=secret/data/app/db:pw token = pw123') }}"
    v3="{{ lookup('hashi_vault', 'secret/data/app/db TOKEN=LEAK_UPPER_TOKEN') }}"
    s1="{{ lookup('aws_ssm', '/prod/app/token aws_secret_key=LEAK_AWS_KEY region=us-east-1') }}"
    s2="{{ lookup('aws_ssm', 'name=/prod/app/k2 token = LEAK_SSM_TOK') }}" />
</Context>`

	payload, err := ParseBytes("conf/context.xml.jinja", []byte(tmpl), false)
	if err != nil {
		t.Fatalf("ParseBytes context.xml.jinja: %v", err)
	}
	assertContainsNone(t, payload,
		"LEAK_SECRET_ID",
		"pw123",
		"LEAK_UPPER_TOKEN",
		"LEAK_AWS_KEY",
		"LEAK_SSM_TOK",
		"secret_id",
		"aws_secret_key",
		"region",
	)

	rows := variablesFromPayload(t, payload)
	var sawDS bool
	refPaths := map[string]bool{}
	for _, r := range rows {
		if r["source_format"] != SourceFormatJinja2XML {
			t.Errorf("source_format = %v, want %q", r["source_format"], SourceFormatJinja2XML)
		}
		if r["config_kind"] == ConfigKindDatasource && r["jndi_name"] == "jdbc/AppAfterComment" {
			sawDS = true
		}
		if r["config_kind"] == ConfigKindSecretReference {
			rp, _ := r["ref_path"].(string)
			refPaths[rp] = true
			if strings.Contains(rp, " ") || strings.Contains(rp, "=") {
				t.Errorf("ref_path %q retained extra option tokens", rp)
			}
		}
	}
	if !sawDS {
		t.Fatalf("comment with apostrophe truncated template; missing datasource jdbc/AppAfterComment in %v", rows)
	}
	for _, wantRef := range []string{
		"secret/data/app/db",
		"secret/data/app/db#pw",
		"/prod/app/token",
		"/prod/app/k2",
	} {
		if !refPaths[wantRef] {
			t.Errorf("missing expected ref_path %q in %v", wantRef, refPaths)
		}
	}

	propTmpl := "spring.datasource.url=jdbc:postgresql://pg.internal:5432/propdb\n"
	propPayload, err := ParseBytes("templates/application.properties.jinja", []byte(propTmpl), false)
	if err != nil {
		t.Fatalf("ParseBytes application.properties.jinja: %v", err)
	}
	propRows := variablesFromPayload(t, propPayload)
	if len(propRows) != 1 || propRows[0]["source_format"] != SourceFormatJinja2Properties {
		t.Fatalf("unexpected application.properties.jinja rows: %v", propRows)
	}
}
