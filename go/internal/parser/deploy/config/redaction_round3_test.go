// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"fmt"
	"strings"
	"testing"
)

func TestRound3F1JDBCUnclosedAndMalformedTokensFailClosed(t *testing.T) {
	failClosedURLs := []struct {
		name string
		url  string
	}{
		{"unclosed_pg_query", "jdbc:postgresql://pg.internal:5432/mydb?x=${UNCLOSED_SECRET"},
		{"unclosed_oracle", "jdbc:oracle:thin:scott/LEAK@//db.internal:1521/orcl?x=${UNCLOSED_ORA"},
		{"unclosed_h2", "jdbc:h2:mem:mydb?x=${UNCLOSED_H2"},
		{"jinja_filter_pg", "jdbc:postgresql://pg.internal:5432/mydb?x={{ bad | default('LEAK_F1_J2') }}"},
		{"jinja_stmt_pg", "jdbc:postgresql://pg.internal:5432/mydb?x={% set a = 'LEAK_F1_STMT' %}"},
		{"jinja_comment_pg", "jdbc:postgresql://pg.internal:5432/mydb?x={# LEAK_F1_CMT #}"},
		{"malformed_eshu_prefix", "jdbc:postgresql://pg.internal:5432/mydb?x=__ESHU_REF_vault__bad__"},
		{"stray_brace_pg", "jdbc:postgresql://pg.internal:5432/mydb?x=abc}def"},
	}
	for _, tc := range failClosedURLs {
		t.Run(tc.name, func(t *testing.T) {
			got := parseConnectionURL(tc.url)
			if got != (urlParts{}) {
				t.Fatalf("parseConnectionURL(%q) = %+v, want zero urlParts{}", tc.url, got)
			}
		})
	}

	// Verify >26 masked tokens in a single URL unmask without colliding.
	var qParts []string
	for i := 0; i < 28; i++ {
		qParts = append(qParts, fmt.Sprintf("k%d=${V%d}", i, i))
	}
	manyURL := "jdbc:postgresql://${DB_HOST}:5432/${DB_NAME}?" + strings.Join(qParts, "&")
	gotMany := parseConnectionURL(manyURL)
	if gotMany.host != "${DB_HOST}" || gotMany.port != "5432" || gotMany.schema != "${DB_NAME}" {
		t.Fatalf("parseConnectionURL(>26 tokens) = %+v, want host=${DB_HOST} port=5432 schema=${DB_NAME}", gotMany)
	}

	props := "spring.datasource.f1.url=jdbc:postgresql://pg.internal:5432/f1db?x=${UNCLOSED_F1_LEAK\n"
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "UNCLOSED_F1_LEAK", "pg.internal", "5432", "f1db")
}

func TestRound3F2SQLServerSemicolonVsAtFailClosed(t *testing.T) {
	failURLs := []string{
		"jdbc:sqlserver://user.name:LEAK_F2_PASS;param=1@evil.host:1433;databaseName=evil",
		"jdbc:sqlserver://alice:LEAK_F2_PASS;encrypt=true@evil.host",
		"jdbc:sqlserver://mssql.prod:1433;databaseName=ledger;user=alice@corp.com",
		"jdbc:postgresql://pg.internal:5432;evil=LEAK_F2_NONSEMI/mydb",
	}
	for _, u := range failURLs {
		if got := parseConnectionURL(u); got != (urlParts{}) {
			t.Errorf("parseConnectionURL(%q) = %+v, want zero urlParts{}", u, got)
		}
	}

	// Standard SQL Server URL without '@' and URL with '@' before ';' remain functional.
	okNoAt := parseConnectionURL("jdbc:sqlserver://mssql.prod:1433;databaseName=ledger;password=LEAK_F2_OK")
	if okNoAt.driver != "sqlserver" || okNoAt.host != "mssql.prod" || okNoAt.port != "1433" || okNoAt.schema != "ledger" {
		t.Errorf("sqlserver without '@' = %+v", okNoAt)
	}
	okAtBeforeSemi := parseConnectionURL("jdbc:sqlserver://sa:LEAK_F2_USERPASS@mssql.prod:1433;databaseName=ledger")
	if okAtBeforeSemi.driver != "sqlserver" || okAtBeforeSemi.host != "mssql.prod" || okAtBeforeSemi.port != "1433" || okAtBeforeSemi.schema != "ledger" {
		t.Errorf("sqlserver '@' before ';' = %+v", okAtBeforeSemi)
	}

	props := `spring.datasource.s1.url=jdbc:sqlserver://user.name:LEAK_F2_PROP;param=1@evil.host:1433;databaseName=evil_db
spring.datasource.s2.url=jdbc:sqlserver://sa:LEAK_F2_AT@mssql.prod:1433;databaseName=safe_ledger
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "LEAK_F2_PROP", "user.name", "evil.host", "evil_db", "LEAK_F2_AT")
}

func TestRound3F3QueryOrFragmentBeforeBareAtHostFailClosed(t *testing.T) {
	failInputs := []string{
		"jdbc:postgresql://u:LEAK_F3_Q?a=1@pg.internal/mydb",
		"jdbc:postgresql://u:LEAK_F3_H#a=1@pg.internal",
		"https://u:LEAK_F3_HTTP?a=1@api.internal/v1",
		"https://u:LEAK_F3_HTTP2#a=1@api.internal",
	}
	for _, raw := range failInputs {
		if strings.HasPrefix(raw, "jdbc:") {
			if got := parseConnectionURL(raw); got != (urlParts{}) {
				t.Errorf("parseConnectionURL(%q) = %+v, want zero urlParts{}", raw, got)
			}
		}
		if !hasSecretToken(raw) {
			t.Errorf("hasSecretToken(%q) = false, want true", raw)
		}
		if got := sanitizeStructuralField(raw); got != "" {
			t.Errorf("sanitizeStructuralField(%q) = %q, want empty", raw, got)
		}
	}

	props := "spring.mvc.servlet.path=https://u:LEAK_F3_PROP?a=1@api.internal\n"
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "LEAK_F3_PROP", "api.internal")
	if rows := variablesFromPayload(t, payload); len(rows) != 0 {
		t.Fatalf("expected 0 rows for failed servlet path, got %v", rows)
	}
}

func TestRound3F4SlashUserinfoWithPortPathFailClosed(t *testing.T) {
	for _, secretURL := range []string{
		"https://u:8443/LEAK_F4/@host.internal/path",
		"https://u:8443/LEAK_F4/@host.internal",
	} {
		if !hasSecretToken(secretURL) {
			t.Errorf("hasSecretToken(%q) = false, want true", secretURL)
		}
		if got := sanitizeStructuralField(secretURL); got != "" {
			t.Errorf("sanitizeStructuralField(%q) = %q, want empty", secretURL, got)
		}
	}
	if hasSecretToken("https://registry.npmjs.org:8443/@scope/pkg") {
		t.Errorf("hasSecretToken falsely flagged scoped npm registry URL")
	}

	props := "spring.mvc.servlet.path=https://u:8443/LEAK_F4_PROP/@host.internal\n"
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "LEAK_F4_PROP", "host.internal")
}

func TestRound3F5JinjaCommaAppendedSecretsFailClosed(t *testing.T) {
	tmpl := `v_bad={{ lookup('hashi_vault', 'token=tok1,LEAK_F5_VAULT') }}
s_bad={{ lookup('aws_ssm', 'aws_secret_key=LEAK_F5_KEY,LEAK_F5_SSM') }}
e_ok={{ lookup('env', 'DB_PASS,LEAK_F5_ENV') }}
e_bad={{ lookup('env', 'token=t1,LEAK_F5_ENV2') }}
v_exp={{ lookup('hashi_vault', 'token=t1,path=secret/data/app_f5,extra=LEAK_F5_EXTRA') }}
v_brace={{ lookup('hashi_vault', 'path=secret/data/app{LEAK_F5_BRACE}') }}
`
	payload, err := ParseBytes("templates/application.properties.j2", []byte(tmpl), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"tok1",
		"LEAK_F5_VAULT",
		"LEAK_F5_KEY",
		"LEAK_F5_SSM",
		"LEAK_F5_ENV",
		"LEAK_F5_ENV2",
		"LEAK_F5_EXTRA",
		"LEAK_F5_BRACE",
	)
	rows := variablesFromPayload(t, payload)
	refPaths := map[string]bool{}
	for _, r := range rows {
		if r["config_kind"] == ConfigKindSecretReference {
			rp, _ := r["ref_path"].(string)
			refPaths[rp] = true
		}
	}
	if !refPaths["env:DB_PASS"] {
		t.Errorf("expected env:DB_PASS ref in %v", rows)
	}
	if !refPaths["secret/data/app_f5"] {
		t.Errorf("expected explicit secret/data/app_f5 ref in %v", rows)
	}
	if len(refPaths) != 2 {
		t.Errorf("expected exactly 2 secret_references, got %v", refPaths)
	}
}

func TestRound3F6PlainFilesRejectResidualJinjaAndMalformedEL(t *testing.T) {
	plainProps := `spring.datasource.ds1.name={{ db_password | default('LEAK_F6_PROP_NAME') }}
spring.mvc.servlet.path=/{{ path_var | default('LEAK_F6_PROP_PATH') }}
spring.datasource.ds2.url=jdbc:postgresql://{{ db_host | default('LEAK_F6_PROP_URL') }}:5432/appdb
spring.datasource.ds3.name={% set x = 'LEAK_F6_STMT' %}
spring.datasource.ds4.name={# LEAK_F6_CMT #}
spring.datasource.ds5.name={{ unclosed_LEAK_F6
`
	payload, err := ParseBytes("application.properties", []byte(plainProps), false)
	if err != nil {
		t.Fatalf("ParseBytes plain props: %v", err)
	}
	assertContainsNone(t, payload,
		"LEAK_F6_PROP_NAME",
		"LEAK_F6_PROP_PATH",
		"LEAK_F6_PROP_URL",
		"LEAK_F6_STMT",
		"LEAK_F6_CMT",
		"unclosed_LEAK_F6",
	)
	if got := sanitizeField("{{ db_password | default('LEAK_F6_DIRECT') }}"); got != "" {
		t.Errorf("sanitizeField allowed filter expression: %q", got)
	}
	if _, isSec := inspectValue("plain.key", "{{ db_password | default('LEAK_F6_DIRECT') }}", SourceFormatProperties); !isSec {
		t.Errorf("inspectValue failed to mark residual Jinja filter as secret")
	}

	plainWebXML := `<web-app>
  <servlet>
    <servlet-name>S1</servlet-name>
    <servlet-class>com.example.S1</servlet-class>
  </servlet>
  <servlet-mapping>
    <servlet-name>S1</servlet-name>
    <url-pattern>/admin/{{ secret_path | default('LEAK_F6_XML_URL') }}</url-pattern>
  </servlet-mapping>
</web-app>`
	webPayload, err := ParseBytes("WEB-INF/web.xml", []byte(plainWebXML), false)
	if err != nil {
		t.Fatalf("ParseBytes plain web.xml: %v", err)
	}
	assertContainsNone(t, webPayload, "LEAK_F6_XML_URL")

	pagesXML := `<pages>
  <page view-id="/bad.xhtml" action="#{bean.run('LEAK_F6_EL')}"/>
  <page view-id="/good.xhtml" action="#{checkoutBean.begin}"/>
</pages>`
	pagesPayload, err := ParseBytes("WEB-INF/pages.xml", []byte(pagesXML), false)
	if err != nil {
		t.Fatalf("ParseBytes pages.xml: %v", err)
	}
	assertContainsNone(t, pagesPayload, "LEAK_F6_EL")
	var sawGoodEL bool
	for _, r := range variablesFromPayload(t, pagesPayload) {
		if r["url_pattern"] == "/good.xhtml" && r["class_name"] == "#{checkoutBean.begin}" {
			sawGoodEL = true
		}
	}
	if !sawGoodEL {
		t.Errorf("expected valid Seam EL #{checkoutBean.begin} to remain preserved")
	}
}

func TestRound3F7SSMUserinfoSchemelessVaultAndOracleTNS(t *testing.T) {
	props := `aws.s1=ssm://user:LEAK_F7_SSM1@myparam
aws.s2=ssm:user:LEAK_F7_SSM2@myparam
aws.s3=arn:aws:ssm:us-east-1:123456789012:parameter/u:LEAK_F7_ARN@param
vault.bad=vault:role:LEAK_F7_VAULT/secret/path
spring.datasource.tns1.name=scott/LEAK_F7_TNS@(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db.internal)(PORT=1521)))
spring.datasource.tns2.name=jdbc:oracle:thin:scott/LEAK_F7_TNS2@(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db.internal)(PORT=1521)))
spring.datasource.tns3.name=scott:LEAK_F7_TNS3@orcl_alias
spring.datasource.custom.name=jdbc:custom:scott:LEAK_F7_CUSTOM@dbhost
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"LEAK_F7_SSM1",
		"LEAK_F7_SSM2",
		"LEAK_F7_ARN",
		"LEAK_F7_VAULT",
		"LEAK_F7_TNS",
		"LEAK_F7_TNS2",
		"LEAK_F7_TNS3",
		"LEAK_F7_CUSTOM",
	)
	if _, ok := parseSSMURI("ssm://user:LEAK@myparam", "k"); ok {
		t.Errorf("parseSSMURI accepted ssm:// with userinfo")
	}
	if _, ok := parseSSMURI("ssm:user:LEAK@myparam", "k"); ok {
		t.Errorf("parseSSMURI accepted ssm: with userinfo")
	}
	if _, ok := parseVaultURI("vault:role:LEAK/secret/path", "k"); ok {
		t.Errorf("parseVaultURI accepted schemeless vault: with non-port colon")
	}
	if hasSecretToken("alice@corp.com") {
		t.Errorf("hasSecretToken falsely flagged plain email")
	}
	if hasSecretToken("jdbc:oracle:thin:@(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db.internal)(PORT=1521)))") {
		t.Errorf("hasSecretToken falsely flagged Oracle wallet TNS auth")
	}
}

func TestRound3F8NestedBracesAndMultiMarkerPerLine(t *testing.T) {
	props := `spring.datasource.name=${DS_NAME:{k}LEAK_F8_BRACE}
p.password=${DB_PASS:{k}LEAK_F8_PASS}
spring.datasource.bad.name=${DS_NAME{k}LEAK_F8_NODEF}
spring.datasource.bad2.name=${DS_NAME}LEAK_F8_TRAIL}
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "LEAK_F8_BRACE", "LEAK_F8_PASS", "LEAK_F8_NODEF", "LEAK_F8_TRAIL")

	rows := variablesFromPayload(t, payload)
	var sawDS, sawPassRef bool
	for _, r := range rows {
		if r["config_kind"] == ConfigKindDatasource && r["datasource_name"] == "${DS_NAME}" {
			sawDS = true
		}
		if r["config_kind"] == ConfigKindSecretReference && r["config_key"] == "p.password" && r["ref_path"] == "env:DB_PASS" {
			sawPassRef = true
		}
	}
	if !sawDS {
		t.Errorf("expected datasource_name ${DS_NAME} for balanced nested brace default, got %v", rows)
	}
	if !sawPassRef {
		t.Errorf("expected env:DB_PASS ref for balanced nested brace default, got %v", rows)
	}
	if got := sanitizeField("${DS_NAME{k}LEAK_F8_NODEF}"); got != "" {
		t.Errorf("sanitizeField(${DS_NAME{k}LEAK_F8_NODEF}) = %q, want empty", got)
	}

	tmpl := `combined={{ lookup('hashi_vault', 'secret/data/app1') }}-{{ lookup('aws_ssm', '/prod/app2') }}
adj={{ lookup('hashi_vault', 'secret/data/app3') }}{{ lookup('aws_ssm', '/prod/app4') }}
`
	j2Payload, err := ParseBytes("templates/application.properties.j2", []byte(tmpl), false)
	if err != nil {
		t.Fatalf("ParseBytes j2: %v", err)
	}
	j2Rows := variablesFromPayload(t, j2Payload)
	gotRefs := map[string]bool{}
	for _, r := range j2Rows {
		if r["config_kind"] == ConfigKindSecretReference {
			rp, _ := r["ref_path"].(string)
			if strings.Contains(rp, "__ESHU_REF_") || strings.Contains(rp, "~__") {
				t.Errorf("ref_path %q leaked internal marker delimiter", rp)
			}
			gotRefs[rp] = true
		}
	}
	for _, want := range []string{"secret/data/app1", "/prod/app2", "secret/data/app3", "/prod/app4"} {
		if !gotRefs[want] {
			t.Errorf("missing expected ref_path %q in %v", want, gotRefs)
		}
	}

	xmlTmpl := `<Context>
  <Resource name="jdbc/Dual" type="javax.sql.DataSource" url="jdbc:postgresql://pg.internal:5432/app" extra="{{ lookup('hashi_vault', 'secret/data/v1') }}-{{ lookup('aws_ssm', '/prod/s1') }}" />
</Context>`
	xmlPayload, err := ParseBytes("conf/context.xml.j2", []byte(xmlTmpl), false)
	if err != nil {
		t.Fatalf("ParseBytes xml j2: %v", err)
	}
	xmlRefs := map[string]bool{}
	for _, r := range variablesFromPayload(t, xmlPayload) {
		if r["config_kind"] == ConfigKindSecretReference {
			rp, _ := r["ref_path"].(string)
			if strings.Contains(rp, "__ESHU_REF_") || strings.Contains(rp, "~__") {
				t.Errorf("xml ref_path %q leaked internal marker delimiter", rp)
			}
			xmlRefs[rp] = true
		}
	}
	if !xmlRefs["secret/data/v1"] || !xmlRefs["/prod/s1"] {
		t.Errorf("expected both secret/data/v1 and /prod/s1 in %v", xmlRefs)
	}
}
