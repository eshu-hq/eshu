// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maven

import (
	"testing"

	mavencontract "github.com/eshu-hq/eshu-sdk/parsercontract/manifest/maven"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func TestParseEmitsManifestOwnerCoordinateDirectAndParentFallback(t *testing.T) {
	t.Parallel()

	directPath := writeFixture(t, "pom.xml", `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>Com.Acme</groupId>
  <artifactId>Core-Lib</artifactId>
  <version>1.2.0</version>
</project>`)
	payload, err := Parse(directPath, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse(direct) error = %v", err)
	}
	manifest, ok := payload["package_manifest"].(map[string]any)
	if !ok {
		t.Fatalf("package_manifest = %#v, want map[string]any", payload["package_manifest"])
	}
	if got, want := manifest["ecosystem"], "maven"; got != want {
		t.Fatalf("ecosystem = %#v, want %q", got, want)
	}
	if got, want := manifest["name"], "com.acme:core-lib"; got != want {
		t.Fatalf("name = %#v, want %q", got, want)
	}
	if got, want := manifest["raw_name"], "Com.Acme:Core-Lib"; got != want {
		t.Fatalf("raw_name = %#v, want %q", got, want)
	}

	inheritedPOM := `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <parent>
    <groupId>com.acme</groupId>
    <artifactId>acme-parent</artifactId>
    <version>1.0.0</version>
  </parent>
  <artifactId>shared-sdk</artifactId>
</project>`
	inheritedPath := writeFixture(t, "pom.xml", inheritedPOM)
	inheritedPayload, err := Parse(inheritedPath, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse(inherited) error = %v", err)
	}
	inheritedManifest, ok := inheritedPayload["package_manifest"].(map[string]any)
	if !ok {
		t.Fatalf("inherited package_manifest = %#v, want map[string]any", inheritedPayload["package_manifest"])
	}
	if got, want := inheritedManifest["name"], "com.acme:shared-sdk"; got != want {
		t.Fatalf("inherited name = %#v, want %q", got, want)
	}
	if got, want := mavencontract.ExtractPackageCoordinate([]byte(inheritedPOM)), "com.acme:shared-sdk"; got != want {
		t.Fatalf("ExtractPackageCoordinate(inherited) = %q, want %q", got, want)
	}
}

func TestParseManifestOwnerFailsClosedOnUnresolvedOrMissingCoordinate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
	}{
		{
			name: "missing groupId and parent groupId",
			body: `<project><artifactId>orphan-lib</artifactId></project>`,
		},
		{
			name: "missing artifactId",
			body: `<project><groupId>com.acme</groupId></project>`,
		},
		{
			name: "unresolved property in groupId",
			body: `<project><groupId>${external.group}</groupId><artifactId>core-lib</artifactId></project>`,
		},
		{
			name: "invalid xml",
			body: `<project><groupId>com.acme`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := mavencontract.ExtractPackageCoordinate([]byte(tc.body)); got != "" {
				t.Fatalf("ExtractPackageCoordinate() = %q, want empty", got)
			}
		})
	}
}
