// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parser

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contentpolicy"
)

// TestContentStorePathPatternMatchesGovernedPaths pins the path predicate the
// eshu_dp_content_policy_raw_rows gauge runs in SQL (#8833): it matches a path
// exactly when ContentStoreForPath binds a non-store policy, case-insensitively,
// as LookupByPath does.
func TestContentStorePathPatternMatchesGovernedPaths(t *testing.T) {
	t.Parallel()

	registry := DefaultRegistry()
	pattern := registry.ContentStorePathPattern()
	if pattern == "" {
		t.Fatal("the default registry binds tfvars and yarnrc, so the pattern must not be empty")
	}
	re := regexp.MustCompile("(?i)" + pattern)
	for _, path := range []string{
		"terraform.tfvars", "env/prod.auto.tfvars", "infra/terraform.tfvars.json", "ENV/STAGE.TFVARS",
		".yarnrc.yml", "packages/web/.yarnrc.yml", ".YARNRC.YML",
		"WEB-INF/web.xml", "WEB-INF/sub/web.xml",
		"src/main/webapp/WEB-INF/web-prod.xml", "src/main/webapp/WEB-INF/nested/web-prod.xml",
		"application-prod.properties", "src/main/resources/db.properties",
		"conf/context.xml.jinja", "templates/application.properties.jinja",
		"main.tf", "live/terragrunt.hcl", "config.yml", "app.yaml", "yarnrc.yml", "x.yarnrc.yml",
		"a.tfvars.bak", "tfvars", "notes/tfvars.md", "src/main.go",
		"other.xml", "other.properties", "web.xml", "my-web-inf/web.xml",
	} {
		governed := registry.ContentStoreForPath(path).Policy != ContentStoreStore
		if got := re.MatchString(path); got != governed {
			t.Errorf("pattern matches %q = %v, ContentStoreForPath governed = %v", path, got, governed)
		}
	}
	if got := contentStoreRegistry(t, ContentStore{}).ContentStorePathPattern(); got != "" {
		t.Errorf("an all-store registry pattern = %q, want empty", got)
	}
}

func TestDefaultContentStorePathPatternMatchesGenerated(t *testing.T) {
	t.Parallel()

	want := DefaultRegistry().ContentStorePathPattern()
	if contentpolicy.DefaultContentStorePathPattern != want {
		sum := sha256.Sum256([]byte(want))
		t.Fatalf(
			"contentpolicy.DefaultContentStorePathPattern drifted from parser.DefaultRegistry().ContentStorePathPattern()\ngot:    %q\nwant:   %q\ndigest: %q",
			contentpolicy.DefaultContentStorePathPattern,
			want,
			hex.EncodeToString(sum[:]),
		)
	}
	sum := sha256.Sum256([]byte(want))
	wantDigest := hex.EncodeToString(sum[:])
	if contentpolicy.DefaultContentStorePathPatternDigest != wantDigest {
		t.Fatalf(
			"contentpolicy.DefaultContentStorePathPatternDigest = %q, want %q",
			contentpolicy.DefaultContentStorePathPatternDigest,
			wantDigest,
		)
	}
}
