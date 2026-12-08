// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"slices"
	"strings"
	"testing"
)

func TestParseBytesNestedDefaultsUnbalancedBracesAndLowercasePOSIX(t *testing.T) {
	props := `spring.datasource.nestedds.name=${DS_${ENV_NAME:LEAK_NESTED_DS}}
spring.datasource.url=jdbc:postgresql://pg.internal:5432/${DB_${ENV_NAME:LEAK_NESTED_DB}}
spring.datasource.jndi-name=jdbc/${APP_${ENV_NAME:LEAK_NESTED_JNDI}}
spring.datasource.host.name=${app.name-${ENV_VAR:LEAK_DOTTED_NESTED}}
spring.datasource.h2.url=jdbc:h2:mem:${DB_${ENV:LEAK_NESTED_H2}}
spring.datasource.nestedhost.url=jdbc:postgresql://${DB_HOST_${ENV:LEAK_URL_HOST}}:5432/appdb
spring.datasource.username=${dbuser-mysecret123}
p1.password=${dbuser-mysecret123}
p2.password=${env:dbpass-mysecret456}
p3.password=${DB_PASS-pw{LEAK_UNMATCHED_DASH}
spring.datasource.badhost.url=jdbc:postgresql://${DB_HOST:host{LEAK_UNMATCHED_HOST}:5432/appdb
spring.datasource.splitbrace.name=${A:LEAK_BRACE_1{1}-${B:LEAK_BRACE_2}
spring.datasource.unclosed1.name=${DB_HOST:LEAK_UNCLOSED_COLON
spring.datasource.unclosed2.name=${DB_PASS-LEAK_UNCLOSED_DASH
spring.datasource.unclosed3.name=${A:LEAK_UNC_1-${B:LEAK_UNC_2}
spring.datasource.unclosed4.url=jdbc:postgresql://pg.internal:5432/${DB_${ENV:LEAK_UNC_URL}
spring.datasource.bareopen.name=${DB_PASS{LEAK_BARE_OPEN}
p4.password=${env:${SECRET_ENV_NAME:LEAK_REF_ENV}}
p5.password=${ssm:${SECRET_SSM_NAME:LEAK_REF_SSM}}
p6.password=${vault:${SECRET_VAULT:LEAK_REF_VAULT}}
vault.hyphen=${vault:my-app/db#key}
ssm.hyphen=${ssm:my-app/db}
`

	payload, err := ParseBytes("src/main/resources/application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}

	assertContainsNone(t, payload,
		"LEAK_NESTED_DS",
		"LEAK_NESTED_DB",
		"LEAK_NESTED_JNDI",
		"LEAK_DOTTED_NESTED",
		"LEAK_NESTED_H2",
		"LEAK_URL_HOST",
		"mysecret123",
		"mysecret456",
		"LEAK_UNMATCHED_DASH",
		"LEAK_UNMATCHED_HOST",
		"LEAK_BRACE_1",
		"LEAK_BRACE_2",
		"LEAK_UNCLOSED_COLON",
		"LEAK_UNCLOSED_DASH",
		"LEAK_UNC_1",
		"LEAK_UNC_2",
		"LEAK_UNC_URL",
		"LEAK_BARE_OPEN",
		"LEAK_REF_ENV",
		"LEAK_REF_SSM",
		"LEAK_REF_VAULT",
	)

	rows := variablesFromPayload(t, payload)
	byDS := map[string]map[string]any{}
	refsByConfigKey := map[string]map[string]any{}
	for _, r := range rows {
		if r["config_kind"] == ConfigKindDatasource {
			dsName, _ := r["datasource_name"].(string)
			byDS[dsName] = r
		}
		if r["config_kind"] == ConfigKindSecretReference {
			cfgKey, _ := r["config_key"].(string)
			refsByConfigKey[cfgKey] = r
		}
	}

	if got := stripPlaceholderDefaults("${DS_${ENV_NAME:LEAK}}"); got != "${DS_${ENV_NAME}}" {
		t.Errorf("nested DS strip = %q, want ${DS_${ENV_NAME}}", got)
	}
	if got := stripPlaceholderDefaults("${app.name-${ENV_VAR:LEAK}}"); got != "${app.name-${ENV_VAR}}" {
		t.Errorf("dotted nested strip = %q, want ${app.name-${ENV_VAR}}", got)
	}
	if got := stripPlaceholderDefaults("${A:LEAK1{1}-${B:LEAK2}"); got != "" {
		t.Errorf("unmatched brace multi strip = %q, want empty fail-closed", got)
	}
	if got := stripPlaceholderDefaults("${dbuser-mysecret123}"); got != "${dbuser}" {
		t.Errorf("lowercase posix strip = %q, want ${dbuser}", got)
	}

	if ds := byDS["${DS_${ENV_NAME}}"]; ds == nil {
		t.Fatalf("unexpected nestedds datasource fields: %v", byDS)
	}
	if ds := byDS["jdbc/${APP_${ENV_NAME}}"]; ds == nil || ds["schema"] != "${DB_${ENV_NAME}}" ||
		ds["jndi_name"] != "jdbc/${APP_${ENV_NAME}}" || ds["username"] != "${dbuser}" {
		t.Fatalf("unexpected default datasource fields: %v", ds)
	}
	if ds := byDS["h2"]; ds == nil || ds["schema"] != "${DB_${ENV}}" {
		t.Fatalf("unexpected h2 datasource fields: %v", ds)
	}
	if ds := byDS["nestedhost"]; ds == nil || ds["host"] != "${DB_HOST_${ENV}}" {
		t.Fatalf("unexpected nestedhost datasource fields: %v", ds)
	}
	if ds := byDS["badhost"]; ds == nil || ds["host"] != "" || ds["port"] != "" || ds["schema"] != "" || ds["driver"] != "" {
		t.Fatalf("expected fail-closed empty badhost datasource fields, got: %v", ds)
	}
	if byDS["${A}-${B}"] != nil {
		t.Fatalf("expected fail-closed splitbrace datasource name, got: %v", byDS["${A}-${B}"])
	}
	if ds := byDS["splitbrace"]; ds == nil || ds["datasource_name"] != "splitbrace" {
		t.Fatalf("unexpected splitbrace datasource fields: %v", ds)
	}
	if got := refsByConfigKey["p3.password"]; got != nil {
		t.Fatalf("expected fail-closed nil ref for unbalanced p3.password, got: %v", got)
	}

	wantRefs := []struct {
		cfgKey   string
		provider string
		keyName  string
		refPath  string
	}{
		{"p1.password", ProviderProperties, "dbuser", "${dbuser}"},
		{"p2.password", ProviderEnv, "dbpass", "env:dbpass"},
		{"p4.password", ProviderEnv, "${SECRET_ENV_NAME}", "env:${SECRET_ENV_NAME}"},
		{"p5.password", ProviderSSM, "${SECRET_SSM_NAME}", "${SECRET_SSM_NAME}"},
		{"p6.password", ProviderVault, "${SECRET_VAULT}", "${SECRET_VAULT}"},
		{"vault.hyphen", ProviderVault, "key", "my-app/db#key"},
		{"ssm.hyphen", ProviderSSM, "db", "my-app/db"},
	}
	for _, want := range wantRefs {
		got := refsByConfigKey[want.cfgKey]
		if got == nil {
			t.Fatalf("missing secret_reference for %q in %v", want.cfgKey, rows)
		}
		if got["provider"] != want.provider || got["key_name"] != want.keyName || got["ref_path"] != want.refPath {
			t.Errorf("%s got (provider=%v key_name=%v ref_path=%v), want (%q %q %q)",
				want.cfgKey, got["provider"], got["key_name"], got["ref_path"],
				want.provider, want.keyName, want.refPath)
		}
	}
}

const ProviderProperties = ProviderPropertiesPlaceholder

func TestParseBytesJDBCSQLServerParamsQueryAtAndMultiHost(t *testing.T) {
	props := `spring.datasource.sql1.url=jdbc:sqlserver://mssql.prod:1433;databaseName=ledger;password=p1@TAIL_SQL1;trustStore=file:/opt/ts.jks
spring.datasource.sql2.url=jdbc:sqlserver://mssql.prod:1433;databaseName=ledger;password=p1@TAIL_SQL2:8443
spring.datasource.sql3.url=jdbc:sqlserver://mssql.prod:1433;user=alice@corp.com;password=p1:p2/p3
spring.datasource.sql4.url=jdbc:sqlserver://mssql.prod;databaseName=ledger;password=p1@TAIL_SQL4
spring.datasource.sqlevil.url=jdbc:sqlserver://LEAK_SQL_USER:5432;pass=LEAK_SQL_PASS@evil.host
spring.datasource.pgq.url=jdbc:postgresql://pguser_q:8443?a=1@pg.internal:5432/mydb
spring.datasource.pghash.url=jdbc:postgresql://pguser_h:8443#a=1@pg.internal:5432/mydb
spring.datasource.pgslashq.url=jdbc:postgresql://pguser_sq:443/LEAK_SQ?a=1@pg.internal:5432/mydb
spring.datasource.multihost.url=jdbc:mysql://u:LEAK_MH_PASS@h1:3306,h2:3306/db
spring.datasource.multi6.url=jdbc:mysql://u:LEAK_MH6_PASS@[::1]:3306,[::2]:3307/db6
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"TAIL_SQL1",
		"TAIL_SQL2",
		"TAIL_SQL4",
		"trustStore",
		"alice",
		"corp.com",
		"LEAK_SQL_USER",
		"LEAK_SQL_PASS",
		"evil.host",
		"pguser_q",
		"pguser_h",
		"pguser_sq",
		"LEAK_SQ",
		"LEAK_MH_PASS",
		"LEAK_MH6_PASS",
		"8443",
	)

	rows := variablesFromPayload(t, payload)
	byDS := map[string]map[string]any{}
	for _, r := range rows {
		if r["config_kind"] == ConfigKindDatasource {
			dsName, _ := r["datasource_name"].(string)
			byDS[dsName] = r
		}
	}

	checks := []struct {
		ds, host, port, schema string
	}{
		{"sql1", "", "", ""},
		{"sql2", "", "", ""},
		{"sql3", "", "", ""},
		{"sql4", "", "", ""},
		{"sqlevil", "", "", ""},
		{"pgq", "", "", ""},
		{"pghash", "", "", ""},
		{"pgslashq", "", "", ""},
		{"multihost", "h1", "3306", "db"},
		{"multi6", "::1", "3306", "db6"},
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
}

func TestParseBytesInlineCredsSlashUserinfoVaultWithoutAtAndURLPatterns(t *testing.T) {
	for _, secretVal := range []string{
		"https://api.internal?client_secret=s123",
		"https://api.internal#auth_token=tok12",
		"https://api.internal?passphrase=LEAK",
		"https://api.internal?access_key=ak12",
		"https://api.internal?secret_key=sk12",
		"https://u:LEAK_SLASH/p2@evil.internal",
		"https://registry.npmjs.org:8443/@scope/pkg",
		"user/LEAK_ORA@//db:1521/orcl",
		"jdbc:oracle:thin:scott/LEAK_ORA2@//db:1521/orcl",
	} {
		if got := sanitizeStructuralField(secretVal); got != "" {
			t.Errorf("sanitizeStructuralField(%q) = %q, want empty", secretVal, got)
		}
		if !hasSecretToken(secretVal) {
			t.Errorf("hasSecretToken(%q) = false, want true", secretVal)
		}
	}

	for _, safeVal := range []string{
		"https://api.internal?bypass=true&sslmode=require",
		"jdbc:oracle:thin:@//db:1521/orcl",
	} {
		if hasSecretToken(safeVal) {
			t.Errorf("hasSecretToken(%q) = true, want false", safeVal)
		}
	}

	props := `vault.bad=vault://role:SECRET_NO_AT/path
vault.good=vault://vault.internal:8200/secret/data/app#key
spring.datasource.badname.name=user/LEAK_ORA_PROP@//db:1521/orcl
spring.datasource.badurl.name=https://u:LEAK_SLASH_PROP/p2@evil.internal
`
	propPayload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes vault props: %v", err)
	}
	assertContainsNone(t, propPayload, "SECRET_NO_AT", "role:", "LEAK_ORA_PROP", "LEAK_SLASH_PROP")
	propRows := variablesFromPayload(t, propPayload)
	var sawGoodVault bool
	for _, r := range propRows {
		if r["config_kind"] == ConfigKindSecretReference && r["config_key"] == "vault.good" {
			sawGoodVault = r["ref_path"] == "vault.internal:8200/secret/data/app#key" && r["key_name"] == "key"
		}
	}
	if !sawGoodVault {
		t.Fatalf("expected valid vault://host:8200 ref in %v", propRows)
	}

	webXML := `<web-app>
  <servlet>
    <servlet-name>AdminServlet</servlet-name>
    <servlet-class>com.example.AdminServlet</servlet-class>
  </servlet>
  <servlet-mapping>
    <servlet-name>AdminServlet</servlet-name>
    <url-pattern>/admin/${ssm:/prod/secret}</url-pattern>
    <url-pattern>/admin/${DB_PASS}</url-pattern>
    <url-pattern>/public/*</url-pattern>
  </servlet-mapping>
</web-app>`
	webPayload, err := ParseBytes("WEB-INF/web.xml", []byte(webXML), false)
	if err != nil {
		t.Fatalf("ParseBytes web.xml: %v", err)
	}
	assertContainsNone(t, webPayload, "ssm:/prod/secret", "DB_PASS")
	webRows := variablesFromPayload(t, webPayload)
	if len(webRows) != 1 || webRows[0]["url_pattern"] != "/public/*" {
		t.Fatalf("unexpected servlet rows: %v", webRows)
	}
	patterns, _ := webRows[0]["url_patterns"].([]string)
	if !slices.Equal(patterns, []string{"/public/*"}) {
		t.Fatalf("url_patterns = %v, want [/public/*]", webRows[0]["url_patterns"])
	}
}

func TestParseBytesXMLResourceChildPasswordAndNoAttrDuplicate(t *testing.T) {
	ctxXML := `<Context>
  <Resource name="jdbc/ChildPass" type="javax.sql.DataSource" url="jdbc:postgresql://pg.internal:5432/app">
    <password>${RES_CHILD_PASS}</password>
  </Resource>
  <Resource name="jdbc/AttrPass" type="javax.sql.DataSource" url="jdbc:postgresql://pg.internal:5432/app" password="${ATTR_PASS}" />
  <ResourceLink name="jdbc/LinkPass" type="javax.sql.DataSource">
    <password>${LINK_CHILD_PASS}</password>
  </ResourceLink>
</Context>`
	payload, err := ParseBytes("META-INF/context.xml", []byte(ctxXML), false)
	if err != nil {
		t.Fatalf("ParseBytes context.xml: %v", err)
	}
	rows := variablesFromPayload(t, payload)

	var childCount, attrCount, linkCount int
	for _, r := range rows {
		if r["config_kind"] != ConfigKindSecretReference {
			continue
		}
		switch r["key_name"] {
		case "RES_CHILD_PASS":
			childCount++
		case "ATTR_PASS":
			attrCount++
		case "LINK_CHILD_PASS":
			linkCount++
		}
	}
	if childCount != 1 {
		t.Errorf("RES_CHILD_PASS secret_reference count = %d, want 1; rows=%v", childCount, rows)
	}
	if attrCount != 1 {
		t.Errorf("ATTR_PASS secret_reference count = %d, want 1 (no duplicate); rows=%v", attrCount, rows)
	}
	if linkCount != 1 {
		t.Errorf("LINK_CHILD_PASS secret_reference count = %d, want 1; rows=%v", linkCount, rows)
	}
}

func TestParseBytesJinjaLookupCommaSeparatedOptions(t *testing.T) {
	tmpl := `v1={{ lookup('hashi_vault', 'token=t1,LEAK_COMMA_1 path=secret/data/app1') }}
v2={{ lookup('hashi_vault', 'token=tok1,LEAK_COMMA_2 secret/data/app2') }}
v2_explicit={{ lookup('hashi_vault', 'token=tok2,LEAK_COMMA_2B path=secret/data/app2_explicit') }}
v3={{ lookup('hashi_vault', 'token=tok_only,LEAK_COMMA_3') }}
`
	payload, err := ParseBytes("templates/application.properties.jinja", []byte(tmpl), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "LEAK_COMMA_1", "LEAK_COMMA_2", "LEAK_COMMA_2B", "LEAK_COMMA_3", "tok_only")

	rows := variablesFromPayload(t, payload)
	refPaths := map[string]bool{}
	for _, r := range rows {
		if r["config_kind"] == ConfigKindSecretReference {
			rp, _ := r["ref_path"].(string)
			refPaths[rp] = true
			if strings.Contains(rp, ",") {
				t.Errorf("ref_path %q retained comma-separated option", rp)
			}
		}
	}
	if refPaths["secret/data/app2"] {
		t.Errorf("unexpected positional extraction of secret/data/app2 after key=val in %v", refPaths)
	}
	if !refPaths["secret/data/app2_explicit"] {
		t.Errorf("missing expected explicit path= ref_path secret/data/app2_explicit in %v", refPaths)
	}
	if !refPaths["secret/data/app1"] {
		t.Errorf("missing expected ref_path secret/data/app1 in %v", refPaths)
	}
}
