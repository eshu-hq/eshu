// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type benchCorpusFile struct {
	path    string
	content []byte
}

// buildLargeLegacyJavaRepoCorpus constructs a deterministic 50-file (~500 KB)
// legacy Java deployment configuration corpus mixing web.xml, context.xml,
// components.xml, application.properties, application.properties.j2, and
// web.xml.j2 with realistic JDBC URLs, JNDI declarations, and secret patterns.
func buildLargeLegacyJavaRepoCorpus() ([]benchCorpusFile, int64) {
	const totalFiles = 50
	files := make([]benchCorpusFile, 0, totalFiles)
	var totalBytes int64

	for i := 0; i < totalFiles; i++ {
		var path string
		var content []byte
		switch i % 6 {
		case 0:
			path = fmt.Sprintf("services/svc-%02d/src/main/webapp/WEB-INF/web.xml", i)
			content = buildBenchWebXML(i)
		case 1:
			path = fmt.Sprintf("services/svc-%02d/META-INF/context.xml", i)
			content = buildBenchContextXML(i)
		case 2:
			path = fmt.Sprintf("services/svc-%02d/WEB-INF/components.xml", i)
			content = buildBenchComponentsXML(i)
		case 3:
			path = fmt.Sprintf("services/svc-%02d/src/main/resources/application.properties", i)
			content = buildBenchApplicationProperties(i)
		case 4:
			path = fmt.Sprintf("deploy/templates/svc-%02d/application.properties.j2", i)
			content = buildBenchPropertiesJ2(i)
		default:
			path = fmt.Sprintf("deploy/templates/svc-%02d/web.xml.j2", i)
			content = buildBenchWebXMLJ2(i)
		}
		files = append(files, benchCorpusFile{path: path, content: content})
		totalBytes += int64(len(content))
	}
	return files, totalBytes
}

func buildBenchWebXML(idx int) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n<web-app>\n")
	for s := 0; s < 16; s++ {
		fmt.Fprintf(&b, `  <servlet>
    <servlet-name>Orders%02dServlet%02d</servlet-name>
    <servlet-class>com.example.svc%02d.OrdersServlet%02d</servlet-class>
    <init-param>
      <param-name>apiSecret</param-name>
      <param-value>BENCH_SECRET_XML_INIT_%02d_%02d</param-value>
    </init-param>
    <init-param>
      <param-name>vaultToken</param-name>
      <param-value>${ENV_SVC%02d_TOKEN_%02d}</param-value>
    </init-param>
  </servlet>
  <servlet-mapping>
    <servlet-name>Orders%02dServlet%02d</servlet-name>
    <url-pattern>/api/v1/svc%02d/orders/%02d/*</url-pattern>
  </servlet-mapping>
  <resource-ref>
    <res-ref-name>jdbc/Orders%02dDB%02d</res-ref-name>
    <res-type>javax.sql.DataSource</res-type>
  </resource-ref>
`, idx, s, idx, s, idx, s, idx, s, idx, s, idx, s, idx, s)
	}
	b.WriteString("</web-app>\n")
	return b.Bytes()
}

func buildBenchContextXML(idx int) []byte {
	var b bytes.Buffer
	b.WriteString("<Context>\n")
	for r := 0; r < 24; r++ {
		fmt.Fprintf(&b, `  <Resource name="jdbc/Core%02dDS%02d" type="javax.sql.DataSource" driverClassName="org.postgresql.Driver"
    url="jdbc:postgresql://pguser:BENCH_SECRET_URL_PASS_%02d_%02d@pg-%02d.internal:5432/coredb_%02d?password=BENCH_SECRET_QP_%02d_%02d&amp;sslmode=require"
    username="app_ro_%02d" password="BENCH_SECRET_ATTR_%02d_%02d" />
  <Resource name="jms/Broker%02dCF%02d" type="javax.jms.ConnectionFactory"
    factory="org.apache.activemq.jndi.JNDIReferenceFactory"
    url="tcp://broker-%02d.internal:61616" username="broker_%02d" password="ENC(BENCH_SECRET_CIPHER_%02d_%02d)" />
`, idx, r, idx, r, idx, r, idx, r, idx, idx, r, idx, r, idx, idx, idx, r)
	}
	b.WriteString("</Context>\n")
	return b.Bytes()
}

func buildBenchComponentsXML(idx int) []byte {
	var b bytes.Buffer
	b.WriteString("<components>\n")
	for c := 0; c < 42; c++ {
		fmt.Fprintf(&b, `  <component name="svc%02dComponent%02d" class="com.example.svc%02d.Component%02d" jndi-name="java:comp/env/svc%02d/comp%02d">
    <property name="apiKey">BENCH_SECRET_SEAM_%02d_%02d</property>
    <property name="endpoint">https://internal-%02d.example.local/api/%02d</property>
  </component>
`, idx, c, idx, c, idx, c, idx, c, idx, c)
	}
	b.WriteString("</components>\n")
	return b.Bytes()
}

func buildBenchApplicationProperties(idx int) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# Service %02d deployment properties\n", idx)
	for p := 0; p < 22; p++ {
		fmt.Fprintf(&b, `spring.datasource.ds%02d.url=jdbc:mysql://dbuser:BENCH_SECRET_JDBC_%02d_%02d@mysql-%02d.prod.local:3306/billing_%02d?password=BENCH_SECRET_MYSQL_%02d_%02d
spring.datasource.ds%02d.driver-class-name=com.mysql.cj.jdbc.Driver
spring.datasource.ds%02d.username=billing_svc_%02d
spring.datasource.ds%02d.password=BENCH_SECRET_PROP_%02d_%02d
vault.ds%02d.password=vault://secret/data/svc%02d/ds%02d#password
aws.ds%02d.token=ssm:/prod/svc%02d/api_token_%02d
jasypt.ds%02d.key=ENC(BENCH_SECRET_JASYPT_%02d_%02d)
oauth.ds%02d.secret=${oauth.svc%02d.key_%02d:BENCH_SECRET_DEFAULT_%02d_%02d}
app.feature.flag_%02d=true
`, p, idx, p, idx, p, idx, p, p, p, idx, p, idx, p, p, idx, p, p, idx, p, p, idx, p, p, idx, p, idx, p, p)
	}
	return b.Bytes()
}

func buildBenchPropertiesJ2(idx int) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "{%% set bench_secret = \"BENCH_SECRET_J2_SET_%02d\" %%}\n", idx)
	fmt.Fprintf(&b, "{# Template comment for svc-%02d #}\n", idx)
	for p := 0; p < 25; p++ {
		fmt.Fprintf(&b, `hibernate.ds%02d.url=jdbc:oracle:thin:orauser/BENCH_SECRET_ORA_%02d_%02d@//ora-%02d.prod:1521/ordersvc_%02d
hibernate.ds%02d.password={{ ora_pass_%02d | default('BENCH_SECRET_J2_DEF_%02d_%02d') }}
aws.ssm.ds%02d={{ lookup('aws_ssm', '/prod/svc%02d/token_%02d') }}
vault.ds%02d={{ lookup('hashi_vault', 'secret=secret/data/svc%02d/db_%02d:key') }}
service.pool.%02d.max=64
`, p, idx, p, idx, p, p, p, idx, p, p, idx, p, p, idx, p, p)
	}
	return b.Bytes()
}

func buildBenchWebXMLJ2(idx int) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "{%% set xml_secret = \"BENCH_SECRET_XMLJ2_SET_%02d\" %%}\n", idx)
	b.WriteString("<web-app>\n")
	for s := 0; s < 16; s++ {
		fmt.Fprintf(&b, `  <servlet>
    <servlet-name>Tmpl%02dServlet%02d</servlet-name>
    <servlet-class>com.example.tmpl%02d.Servlet%02d</servlet-class>
    <init-param>
      <param-name>dbPassword</param-name>
      <param-value>{{ db_pass_%02d | default('BENCH_SECRET_XMLJ2_DEF_%02d_%02d') }}</param-value>
    </init-param>
    <init-param>
      <param-name>ssmKey</param-name>
      <param-value>{{ lookup('aws_ssm', '/prod/tmpl%02d/key_%02d') }}</param-value>
    </init-param>
  </servlet>
  <servlet-mapping>
    <servlet-name>Tmpl%02dServlet%02d</servlet-name>
    <url-pattern>/tmpl/%02d/endpoint/%02d/*</url-pattern>
  </servlet-mapping>
  <resource-ref>
    <res-ref-name>jdbc/Tmpl%02dDS%02d</res-ref-name>
    <res-type>javax.sql.DataSource</res-type>
  </resource-ref>
`, idx, s, idx, s, s, idx, s, idx, s, idx, s, idx, s, idx, s)
	}
	b.WriteString("</web-app>\n")
	return b.Bytes()
}

// BenchmarkDeployConfigLargeRepoIngest measures ParseBytes throughput and
// allocation cost across a 50-file (~500 KB) legacy Java deployment config
// corpus mixing XML, properties, and Jinja2 templates.
// Budget: >= 10 MB/s throughput and < 50 ms/op per 50-file repo.
func BenchmarkDeployConfigLargeRepoIngest(b *testing.B) {
	corpus, totalBytes := buildLargeLegacyJavaRepoCorpus()

	// Sanity-check outside the timed loop: every file parses cleanly, emits
	// entities, and never leaks any embedded secret literal.
	var totalEntities int
	for _, f := range corpus {
		payload, err := ParseBytes(f.path, f.content, false)
		if err != nil {
			b.Fatalf("ParseBytes(%s): %v", f.path, err)
		}
		rows, ok := payload["variables"].([]map[string]any)
		if !ok || len(rows) == 0 {
			b.Fatalf("ParseBytes(%s) emitted 0 variables", f.path)
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			b.Fatalf("marshal payload(%s): %v", f.path, err)
		}
		if strings.Contains(string(raw), "BENCH_SECRET_") {
			b.Fatalf("ParseBytes(%s) leaked secret marker", f.path)
		}
		totalEntities += len(rows)
	}

	b.SetBytes(totalBytes)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, f := range corpus {
			if _, err := ParseBytes(f.path, f.content, false); err != nil {
				b.Fatalf("ParseBytes(%s): %v", f.path, err)
			}
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(len(corpus)), "files/op")
	b.ReportMetric(float64(totalEntities), "entities/op")
}
