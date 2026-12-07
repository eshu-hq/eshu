// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"bytes"
	"strings"
	"testing"
)

func TestRound4POSIXQuestionPlusOperatorsAndStrictPlaceholderAllowlist(t *testing.T) {
	props := `p_q.password=${DB_PASS?Hunter2Pass}
p_plus.password=${DB_PASS+Hunter2!}
p_cq.password=${DB_PASS:?Hunter2CQ}
p_cplus.password=${DB_PASS:+Hunter2CP}
p_quote.password=${'Hunter2!'}
spring.datasource.url=jdbc:postgresql://${DB_HOST?Hunter2Host}:5432/app
spring.datasource.username=${DB_USER?Hunter2User}
spring.mvc.servlet.path=/app/${ROUTE?Hunter2!}
aws.ssm.ref=${ssm:/prod/db/pass?Hunter2!}
vault.ref=${vault:secret/data/app#key?Hunter2!}
spring.datasource.name=${'Hunter2!'}
p_nested_quote.password=${DS_${'Hunter2!'}}
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes properties: %v", err)
	}
	assertContainsNone(t, payload,
		"Hunter2Pass",
		"Hunter2!",
		"Hunter2CQ",
		"Hunter2CP",
		"Hunter2Host",
		"Hunter2User",
	)

	rows := variablesFromPayload(t, payload)
	refsByKey := map[string]map[string]any{}
	var defaultDS, badNameDS, servlet map[string]any
	for _, r := range rows {
		switch r["config_kind"] {
		case ConfigKindSecretReference:
			cfgKey, _ := r["config_key"].(string)
			refsByKey[cfgKey] = r
		case ConfigKindDatasource:
			if r["host"] == "${DB_HOST}" {
				defaultDS = r
			} else {
				badNameDS = r
			}
		case ConfigKindServletDeclaration:
			if r["servlet_name"] == "spring.mvc.servlet.path" {
				servlet = r
			}
		}
	}

	if defaultDS == nil || defaultDS["host"] != "${DB_HOST}" || defaultDS["port"] != "5432" ||
		defaultDS["schema"] != "app" || defaultDS["username"] != "${DB_USER}" || defaultDS["datasource_name"] != "" {
		t.Fatalf("unexpected default datasource: %v", defaultDS)
	}
	if badNameDS != nil {
		t.Fatalf("expected no extra datasource row, got: %v", badNameDS)
	}
	if servlet == nil || servlet["url_pattern"] != "/app/${ROUTE}" {
		t.Fatalf("unexpected servlet row: %v", servlet)
	}
	if refsByKey["p_quote.password"] != nil {
		t.Fatalf("expected fail-closed nil ref for ${'Hunter2!'}, got: %v", refsByKey["p_quote.password"])
	}
	if refsByKey["p_nested_quote.password"] != nil {
		t.Fatalf("expected fail-closed nil ref for ${DS_${'Hunter2!'}}, got: %v", refsByKey["p_nested_quote.password"])
	}
	for _, cfgKey := range []string{"p_q.password", "p_plus.password", "p_cq.password", "p_cplus.password"} {
		ref := refsByKey[cfgKey]
		if ref == nil || ref["provider"] != ProviderEnv || ref["key_name"] != "DB_PASS" || ref["ref_path"] != "env:DB_PASS" {
			t.Fatalf("%s ref = %v, want env:DB_PASS", cfgKey, ref)
		}
	}
	if ref := refsByKey["aws.ssm.ref"]; ref == nil || ref["provider"] != ProviderSSM || ref["ref_path"] != "/prod/db/pass" || ref["key_name"] != "pass" {
		t.Fatalf("aws.ssm.ref = %v, want ssm /prod/db/pass", ref)
	}
	if ref := refsByKey["vault.ref"]; ref == nil || ref["provider"] != ProviderVault || ref["ref_path"] != "secret/data/app#key" || ref["key_name"] != "key" {
		t.Fatalf("vault.ref = %v, want vault secret/data/app#key", ref)
	}

	webXML := `<web-app>
  <servlet>
    <servlet-name>PayServlet</servlet-name>
    <servlet-class>com.example.PayServlet</servlet-class>
    <init-param><param-name>apiSecret</param-name><param-value>${API_SEC?XML_Q_SECRET}</param-value></init-param>
  </servlet>
</web-app>`
	webPayload, err := ParseBytes("WEB-INF/web.xml", []byte(webXML), false)
	if err != nil {
		t.Fatalf("ParseBytes web.xml: %v", err)
	}
	assertContainsNone(t, webPayload, "XML_Q_SECRET")
	var sawAPI bool
	for _, r := range variablesFromPayload(t, webPayload) {
		if r["config_kind"] == ConfigKindSecretReference && r["config_key"] == "apiSecret" &&
			r["ref_path"] == "env:API_SEC" && r["key_name"] == "API_SEC" {
			sawAPI = true
		}
	}
	if !sawAPI {
		t.Fatalf("expected env:API_SEC secret_reference in web.xml, got %v", webPayload)
	}

	compXML := `<components>
  <component name="c" class="x.C">
    <property name="jndiName">${JNDI_NAME?Hunter2!}</property>
  </component>
</components>`
	compPayload, err := ParseBytes("WEB-INF/components.xml", []byte(compXML), false)
	if err != nil {
		t.Fatalf("ParseBytes components.xml: %v", err)
	}
	assertContainsNone(t, compPayload, "Hunter2!")
	var sawJNDI bool
	for _, r := range variablesFromPayload(t, compPayload) {
		if r["config_kind"] == ConfigKindJNDIResource && r["jndi_name"] == "${JNDI_NAME}" {
			sawJNDI = true
		}
	}
	if !sawJNDI {
		t.Fatalf("expected sanitized jndi_name ${JNDI_NAME} in components.xml, got %v", compPayload)
	}
}

func TestRound4UserinfoSlashAtBypassFailClosed(t *testing.T) {
	props := `spring.mvc.servlet.path=https://alice:1234/@evil.internal/api
spring.datasource.url=jdbc:postgresql://pg.internal:5432/app
spring.datasource.name=https://alice:1234/@evil.internal/api
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload, "alice:1234", "1234", "alice", "evil.internal")

	rows := variablesFromPayload(t, payload)
	var sawDS bool
	for _, r := range rows {
		if r["config_kind"] == ConfigKindServletDeclaration {
			t.Fatalf("unexpected servlet row for userinfo URL: %v", r)
		}
		if r["config_kind"] == ConfigKindDatasource {
			sawDS = true
			if r["host"] != "pg.internal" || r["port"] != "5432" || r["schema"] != "app" {
				t.Fatalf("unexpected datasource fields: %v", r)
			}
			if r["datasource_name"] != "" {
				t.Fatalf("datasource_name leaked %q", r["datasource_name"])
			}
		}
	}
	if !sawDS {
		t.Fatalf("expected datasource row for pg.internal, got %v", rows)
	}
	if !hasSecretToken("https://alice:1234/@evil.internal/api") {
		t.Fatalf("hasSecretToken must reject scheme://user:1234/@host")
	}
	if got := sanitizeStructuralField("https://alice:1234/@evil.internal/api"); got != "" {
		t.Fatalf("sanitizeStructuralField = %q, want empty", got)
	}
}

func TestRound4VaultSSMEqualsSemicolonQueryAndPWToken(t *testing.T) {
	props := `vault.ref=vault://vault.internal/secret/data/app#key=Hunter2Vault
aws.ssm_arn=arn:aws:ssm:us-east-1:123456789012:parameter/prod/key?pw=Hunter2SSM
aws.ssm_semi=ssm:/prod/key;pw=Hunter2!
aws.ssm_url=ssm://ssm.internal/prod/urlkey;pw=Hunter2URL
vault.quoted=vault://vault.internal/secret/data/app "Hunter2Quote"
spring.datasource.name=vault://vault.internal/secret/data/app#key=Hunter2Vault
hibernate.connection.name=ssm:/prod/key=Hunter2SSMName
`
	payload, err := ParseBytes("application.properties", []byte(props), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	assertContainsNone(t, payload,
		"Hunter2Vault",
		"Hunter2SSM",
		"Hunter2!",
		"Hunter2URL",
		"Hunter2Quote",
		"Hunter2SSMName",
	)

	rows := variablesFromPayload(t, payload)
	refsByKey := map[string]map[string]any{}
	for _, r := range rows {
		if r["config_kind"] == ConfigKindSecretReference {
			cfgKey, _ := r["config_key"].(string)
			refsByKey[cfgKey] = r
		}
		if r["config_kind"] == ConfigKindDatasource {
			t.Fatalf("unexpected datasource row from rejected secret scheme URI: %v", r)
		}
	}
	if ref := refsByKey["aws.ssm_arn"]; ref == nil || ref["provider"] != ProviderSSM ||
		ref["ref_path"] != "arn:aws:ssm:us-east-1:123456789012:parameter/prod/key" || ref["key_name"] != "key" {
		t.Fatalf("aws.ssm_arn = %v, want clean ARN without ?pw=", ref)
	}
	if ref := refsByKey["aws.ssm_semi"]; ref == nil || ref["provider"] != ProviderSSM ||
		ref["ref_path"] != "/prod/key" || ref["key_name"] != "key" {
		t.Fatalf("aws.ssm_semi = %v, want clean /prod/key without ;pw=", ref)
	}
	if ref := refsByKey["aws.ssm_url"]; ref == nil || ref["provider"] != ProviderSSM ||
		ref["ref_path"] != "ssm.internal/prod/urlkey" || ref["key_name"] != "urlkey" {
		t.Fatalf("aws.ssm_url = %v, want clean ssm.internal/prod/urlkey", ref)
	}

	if !hasSecretToken("https://api.internal?pw=Hunter2") {
		t.Errorf("hasSecretToken must detect ?pw= query parameter")
	}
	if !hasSecretToken("https://api.internal;pw=Hunter2") {
		t.Errorf("hasSecretToken must detect ;pw= inline parameter")
	}
	if !isSecretKeyName("db.pw") {
		t.Errorf("isSecretKeyName(db.pw) = false, want true")
	}
	if isSecretKeyName("app_owner") {
		t.Errorf("isSecretKeyName(app_owner) = true, want false")
	}
}

func TestRound4UnclosedJinjaTagsFailClosed(t *testing.T) {
	propExpr := "spring.datasource.password={{ unclosed_LEAK | default('SECRET')\n"
	propStmt := "spring.datasource.url=jdbc:postgresql://pg.internal:5432/app\n{% set x = lookup('hashi_vault', 'secret/data/SECRET')\n"
	for _, src := range []string{propExpr, propStmt} {
		payload, err := ParseBytes("templates/application.properties.j2", []byte(src), false)
		if err != nil {
			t.Fatalf("ParseBytes properties.j2: %v", err)
		}
		assertContainsNone(t, payload, "unclosed_LEAK", "SECRET")
		for _, r := range variablesFromPayload(t, payload) {
			if r["config_kind"] == ConfigKindSecretReference {
				if rp, _ := r["ref_path"].(string); strings.Contains(rp, "unclosed_LEAK") || strings.Contains(rp, "SECRET") {
					t.Fatalf("unclosed Jinja tag emitted ref_path %q", rp)
				}
			}
		}
	}

	xmlExpr := `<web-app>
  <context-param>
    <param-name>apiSecret</param-name>
    <param-value>{{ unclosed_LEAK | default('SECRET')`
	xmlStmt := `<web-app>
  <context-param>
    <param-name>vaultKey</param-name>
    <param-value>{{ lookup('hashi_vault', 'secret/data/good#k') }}</param-value>
  </context-param>
</web-app>
{% set x = lookup('hashi_vault', 'secret/data/SECRET')`

	xmlPayload1, err := ParseBytes("WEB-INF/web.xml.j2", []byte(xmlExpr), false)
	if err != nil {
		t.Fatalf("ParseBytes web.xml.j2 unclosed expr: %v", err)
	}
	assertContainsNone(t, xmlPayload1, "unclosed_LEAK", "SECRET")

	xmlPayload2, err := ParseBytes("WEB-INF/web.xml.j2", []byte(xmlStmt), false)
	if err != nil {
		t.Fatalf("ParseBytes web.xml.j2 unclosed stmt: %v", err)
	}
	assertContainsNone(t, xmlPayload2, "unclosed_LEAK", "SECRET")
	var sawGood bool
	for _, r := range variablesFromPayload(t, xmlPayload2) {
		if r["config_kind"] == ConfigKindSecretReference && r["ref_path"] == "secret/data/good#k" {
			sawGood = true
		}
	}
	if !sawGood {
		t.Fatalf("expected closed lookup secret/data/good#k to remain emitted, got %v", xmlPayload2)
	}

	multiline := "a=1\n{{ unclosed_LEAK |\ndefault('SECRET')\n"
	sanitized, refs := preprocessJinja([]byte(multiline))
	if len(refs) != 0 {
		t.Fatalf("expected 0 refs for unclosed multiline Jinja expr, got %v", refs)
	}
	if bytes.Count(sanitized, []byte("\n")) != strings.Count(multiline, "\n") {
		t.Fatalf("newline count changed: got %d, want %d", bytes.Count(sanitized, []byte("\n")), strings.Count(multiline, "\n"))
	}
	if strings.Contains(string(sanitized), "unclosed_LEAK") || strings.Contains(string(sanitized), "SECRET") {
		t.Fatalf("sanitized buffer leaked unclosed content: %q", string(sanitized))
	}
	if _, ok := findClosingTag("unclosed", 0, "}}"); ok {
		t.Fatalf("findClosingTag reported ok=true for unclosed tag")
	}
	if end, ok := findClosingTag("ok }}", 0, "}}"); !ok || end != 5 {
		t.Fatalf("findClosingTag = (%d, %v), want (5, true)", end, ok)
	}
}

func TestRound4XMLPropertyEnvironmentParameterNoDuplicates(t *testing.T) {
	ctxXML := `<Context>
  <Resource name="jdbc/App" type="javax.sql.DataSource" url="jdbc:postgresql://pg.internal:5432/app">
    <property name="db.password" value="${DB_PASS}"/>
  </Resource>
  <Environment name="db.password" value="${DB_PASS}" type="java.lang.String"/>
  <Parameter value="${DB_PASS}" name="db.password"/>
  <property value="${ORPHAN_PASS}"/>
</Context>`
	payload, err := ParseBytes("META-INF/context.xml", []byte(ctxXML), false)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	rows := variablesFromPayload(t, payload)

	byLine := map[int][]map[string]any{}
	for _, r := range rows {
		if r["config_kind"] == ConfigKindSecretReference {
			ln, _ := r["line_number"].(int)
			byLine[ln] = append(byLine[ln], r)
			if name, _ := r["name"].(string); strings.Contains(name, "#2") {
				t.Fatalf("unexpected duplicate #2 secret_reference entity: %v", r)
			}
		}
	}

	for _, tc := range []struct {
		line    int
		cfgKey  string
		keyName string
	}{
		{line: 3, cfgKey: "db.password", keyName: "DB_PASS"},
		{line: 5, cfgKey: "db.password", keyName: "DB_PASS"},
		{line: 6, cfgKey: "db.password", keyName: "DB_PASS"},
		{line: 7, cfgKey: "property.value", keyName: "ORPHAN_PASS"},
	} {
		got := byLine[tc.line]
		if len(got) != 1 {
			t.Fatalf("line %d secret_reference count = %d, want 1; got=%v (all rows=%v)", tc.line, len(got), got, rows)
		}
		if got[0]["config_key"] != tc.cfgKey || got[0]["key_name"] != tc.keyName {
			t.Fatalf("line %d secret_reference = %v, want config_key=%q key_name=%q", tc.line, got[0], tc.cfgKey, tc.keyName)
		}
	}
}

func TestRound4PrefilterDetectSpansAndCaseInsensitiveGuards(t *testing.T) {
	// Synthesize detector tokens via concatenation so static secret scanners do
	// not flag test fixtures while still exercising detect.Spans + prefilters.
	cases := []struct {
		name string
		val  string
	}{
		{name: "aws_access_key", val: "AKIA" + "0000111122223333"},
		{name: "stripe_live_key", val: "sk_" + "live_" + "0123456789abcdef01234567"},
		{name: "slack_bot_token", val: "xox" + "b-1234567890-abcdefghij"},
		{name: "pem_private_key_lower", val: "-----begin rsa " + "private key-----"},
		{name: "colon_password", val: "password: " + "Hunter2ColonPass"},
		{name: "jasypt_lowercase", val: "enc(CipherText123456)"},
		{name: "ansible_vault_lowercase", val: "$ansible_vault;1.1;aes256"},
		{name: "ansible_vault_tag_lowercase", val: "!vault |"},
	}

	for _, tc := range cases {
		if !hasSecretToken(tc.val) {
			t.Errorf("hasSecretToken(%s) = false, want true", tc.name)
		}
	}

	// Non-ASCII bytes must always pass mayMatchDetectSpans fail-open.
	for _, nonASCII := range []string{"\u017f", "\u212a"} {
		if !mayMatchDetectSpans(nonASCII) {
			t.Errorf("mayMatchDetectSpans(%q) = false, want true", nonASCII)
		}
	}
}
