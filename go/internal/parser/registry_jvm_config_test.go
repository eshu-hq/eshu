// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parser

import "testing"

func TestDeployConfigPathAdmissionAndPrecedence(t *testing.T) {
	registry := DefaultRegistry()

	positive := []string{
		"WEB-INF/web.xml",
		"WEB-INF/web.xml/.",
		"src/main/webapp/WEB-INF/web.xml",
		"src/main/webapp/WEB-INF/web-prod.xml",
		"app/web-inf/web-local.xml",
		"components.xml",
		"WEB-INF/components.xml",
		"pages.xml",
		"context.xml",
		"META-INF/context.xml",
		"conf/server.xml",
		"server.xml",
		"application.properties",
		"src/main/resources/application-prod.properties",
		"hibernate.properties",
		"jdbc.properties",
		"database.properties",
		"datasource.properties",
		"seam.properties",
		"catalina.properties",
		"log4j.properties",
		"log4j2.properties",
		"config/custom.properties",
		"conf/env.properties",
		"src/main/resources/messages.properties",
		"services/orders/src/main/resources/db.properties",
		"WEB-INF/local.properties",
		"META-INF/persistence.properties",
		"conf/server.xml.j2",
		"conf/context.xml.jinja",
		"templates/application.properties.j2",
		"templates/application.properties.jinja",
		"deploy/context.xml.jinja2",
		"ansible/db.properties.jinja2",
		"WEB-INF/WEB.XML",
		"APPLICATION.PROPERTIES",
		"CONF/SERVER.XML.J2",
		"TEMPLATES/APPLICATION.PROPERTIES.JINJA",
		"DEPLOY/CONTEXT.XML.JINJA2",
	}

	for _, path := range positive {
		def, ok := registry.LookupByPath(path)
		if !ok {
			t.Errorf("expected deploy_config admission for %q, got false", path)
			continue
		}
		if def.ParserKey != "deploy_config" {
			t.Errorf("LookupByPath(%q) ParserKey = %q, want %q", path, def.ParserKey, "deploy_config")
		}
		if def.ContentStore.Policy != ContentStoreMetadata {
			t.Errorf("LookupByPath(%q) ContentStore.Policy = %q, want %q", path, def.ContentStore.Policy, ContentStoreMetadata)
		}
	}

	mustNotShadow := []struct {
		path      string
		parserKey string
	}{
		{"pom.xml", "maven"},
		{"services/orders/pom.xml", "maven"},
		{"gradle/wrapper/gradle-wrapper.properties", "gradle_wrapper"},
		{"config/gradle-wrapper.properties", "gradle_wrapper"},
		{"project/build.properties", "sbt_properties"},
		{".mvn/extensions.xml", "raw_text"},
		{"templates/config.cfg.j2", "raw_text"},
		{"templates/config.cfg.jinja", "raw_text"},
		{"nginx.j2", "raw_text"},
		{"settings.xml.j2", "raw_text"},
		{"settings.xml.jinja", "raw_text"},
		{"settings.xml.jinja2", "raw_text"},
		{"phpunit.xml.j2", "raw_text"},
		{"phpunit.xml.jinja", "raw_text"},
		{"phpunit.xml.jinja2", "raw_text"},
	}

	for _, tc := range mustNotShadow {
		def, ok := registry.LookupByPath(tc.path)
		if !ok {
			t.Errorf("expected %q to stay admitted as %q, got false", tc.path, tc.parserKey)
			continue
		}
		if def.ParserKey != tc.parserKey {
			t.Errorf("LookupByPath(%q) ParserKey = %q, want %q", tc.path, def.ParserKey, tc.parserKey)
		}
	}

	negative := []string{
		"other.xml",
		"config/other.xml",
		"web.xml",
		"config/web.xml",
		"my-web-inf/web.xml",
		"settings.xml",
		".mvn/settings.xml",
		"phpunit.xml",
		"phpunit.xml.dist",
		"other.properties",
		"src/test/other.properties",
	}

	for _, path := range negative {
		if def, ok := registry.LookupByPath(path); ok {
			t.Errorf("LookupByPath(%q) unexpectedly admitted as %q", path, def.ParserKey)
		}
	}
}

// BenchmarkRegistryLookupNonDeployConfig measures LookupByPath cost for common
// non-deploy-config source and config paths so deploy_config dispatch stays O(1)
// with zero regression on unrelated files.
func BenchmarkRegistryLookupNonDeployConfig(b *testing.B) {
	registry := DefaultRegistry()
	cases := []struct {
		name      string
		path      string
		parserKey string
	}{
		{name: "go_source", path: "go/internal/parser/engine.go", parserKey: "go"},
		{name: "java_source", path: "src/main/java/com/example/orders/OrderService.java", parserKey: "java"},
		{name: "yaml_config", path: "deploy/helm/eshu/values.yaml", parserKey: "yaml"},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			def, ok := registry.LookupByPath(tc.path)
			if !ok || def.ParserKey != tc.parserKey {
				b.Fatalf("LookupByPath(%q) = %q (ok=%v), want %q", tc.path, def.ParserKey, ok, tc.parserKey)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				got, found := registry.LookupByPath(tc.path)
				if !found || got.ParserKey != tc.parserKey {
					b.Fatalf("LookupByPath(%q) = %q (ok=%v)", tc.path, got.ParserKey, found)
				}
			}
		})
	}
}
