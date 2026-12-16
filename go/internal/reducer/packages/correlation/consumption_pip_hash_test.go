// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

// TestExtractPackageManifestDependenciesSanitizesLegacyPipHashes proves #12883:
// already-ingested PyPI content_entity rows whose value/requested_range had
// `--hash=sha256:...` flags concatenated by earlier parser runs are sanitized
// back to the clean version specifier so observed_version, requested_range, and
// downstream finding keys stay accurate and bounded immediately on replay.
func TestExtractPackageManifestDependenciesSanitizesLegacyPipHashes(t *testing.T) {
	t.Parallel()

	legacyHashBlob := "==51.0.1" + strings.Repeat("--hash=sha256:0555f595f0c11827b2560d7f426cb8e7f149647fea4c51c459145864aca46d4c", 65)
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-pypi-hash",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"entity_type":   "Variable",
				"entity_name":   "cryptography",
				"repo_id":       "repository:r_2f8a1da2",
				"relative_path": "requirements.txt",
				"entity_metadata": map[string]any{
					"config_kind":     "dependency",
					"package_manager": "pypi",
					"section":         "requirements",
					"value":           legacyHashBlob,
				},
			},
		},
		{
			FactID:   "fact-pypi-resolved",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"entity_type":   "Variable",
				"entity_name":   "pyyaml",
				"repo_id":       "repository:r_2f8a1da2",
				"relative_path": "requirements.txt",
				"entity_metadata": map[string]any{
					"config_kind":      "dependency",
					"package_manager":  "pypi",
					"section":          "requirements",
					"resolved_version": "6.0.2--hash=sha256:deadbeef",
					"value":            "==6.0.2--global-option=--without-libyaml--hash=sha256:deadbeef",
				},
			},
		},
		{
			FactID:   "fact-pypi-space-and-short-c",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"entity_type":   "Variable",
				"entity_name":   "uvicorn",
				"repo_id":       "repository:r_2f8a1da2",
				"relative_path": "requirements.txt",
				"entity_metadata": map[string]any{
					"config_kind":     "dependency",
					"package_manager": "pypi",
					"section":         "requirements",
					"requested_range": "==0.34.0 -C --build-option=--pure",
					"value":           "==0.34.0 --hash sha256:deadbeef",
				},
			},
		},
		{
			FactID:   "fact-npm-untouched",
			FactKind: factload.FactKindContentEntity,
			Payload: map[string]any{
				"entity_type":   "Variable",
				"entity_name":   "example",
				"repo_id":       "repository:r_2f8a1da2",
				"relative_path": "package.json",
				"entity_metadata": map[string]any{
					"config_kind":     "dependency",
					"package_manager": "npm",
					"section":         "dependencies",
					"value":           "^1.2.3--hash=custom",
				},
			},
		},
	}

	deps := ExtractPackageManifestDependencies(envelopes)
	if len(deps) != 4 {
		t.Fatalf("len(deps) = %d, want 4", len(deps))
	}

	pypi := deps[0]
	if pypi.ObservedVersion != "" {
		t.Fatalf("pypi ObservedVersion = %q, want empty for == specifier", pypi.ObservedVersion)
	}
	if pypi.RequestedRange != "==51.0.1" {
		t.Fatalf("pypi RequestedRange = %q, want ==51.0.1", pypi.RequestedRange)
	}
	if pypi.DependencyRange != "==51.0.1" {
		t.Fatalf("pypi DependencyRange = %q, want ==51.0.1", pypi.DependencyRange)
	}

	pyyaml := deps[1]
	if pyyaml.ObservedVersion != "6.0.2" {
		t.Fatalf("pyyaml ObservedVersion = %q, want 6.0.2", pyyaml.ObservedVersion)
	}
	if pyyaml.RequestedRange != "==6.0.2" || pyyaml.DependencyRange != "==6.0.2" {
		t.Fatalf("pyyaml ranges = (%q, %q), want (==6.0.2, ==6.0.2)", pyyaml.RequestedRange, pyyaml.DependencyRange)
	}

	uvicorn := deps[2]
	if uvicorn.RequestedRange != "==0.34.0" || uvicorn.DependencyRange != "==0.34.0" {
		t.Fatalf("uvicorn ranges = (%q, %q), want (==0.34.0, ==0.34.0)", uvicorn.RequestedRange, uvicorn.DependencyRange)
	}

	npm := deps[3]
	if npm.RequestedRange != "^1.2.3--hash=custom" || npm.DependencyRange != "^1.2.3--hash=custom" {
		t.Fatalf("non-PyPI dependency should stay untouched, got requested=%q dep=%q", npm.RequestedRange, npm.DependencyRange)
	}
}
