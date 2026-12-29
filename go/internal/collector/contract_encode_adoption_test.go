// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"testing"
)

func TestContractEncodeAdoptionRatchet(t *testing.T) {
	targets := []struct {
		path  string
		calls []string
	}{
		// The Grafana and Prometheus-Mimir emitters moved to the extracted
		// satellites (eshu-hq/eshu-collector-grafana cutover #8857,
		// eshu-hq/eshu-collector-prometheus-mimir cutover #8864), which own
		// their encoder adoption; no observability/grafana or
		// observability/prometheus adoption target remains in-tree.
		// The OCI-registry and package-registry emitters moved to the
		// extracted satellites (eshu-hq/eshu#10620), which own their encoder
		// adoption; no registry/oci or registry/package adoption target
		// remains in-tree.
		// The Terraform-state emitters moved to the extracted satellite
		// (eshu-hq/eshu-collector-terraform-state, #13256), and the Git
		// repository collector (including tfstate_candidate emission) moved to
		// the extracted satellite (eshu-hq/eshu-collector-git, #13355), which
		// own their encoder adoption; no terraformstate or repo/git adoption
		// target remains in-tree.
		// The SBOM attestation emitter moved to the extracted satellite
		// (eshu-hq/eshu#10450), which owns its encoder adoption; no
		// sbom/document or sbom/runtime adoption target remains in-tree.
		// The CI/CD run emitter moved to the extracted satellite
		// (eshu-hq/eshu-collector-cicd-run, eshu-hq/eshu#13257), which owns
		// its encoder adoption; no cicdrun adoption target remains in-tree.
		// The security-alerts emitter moved to the extracted satellite
		// (eshu-hq/eshu#10620), which owns its encoder adoption; no
		// securityalerts adoption target remains in-tree.
		// The PagerDuty emitter moved to the extracted satellite
		// (eshu-hq/eshu-collector-pagerduty, cutover #8863), which owns its
		// encoder adoption; no pagerduty adoption target remains in-tree.
		// document/export was an unimported dormant package and was retired.
		// semanticdocs was an unimported dormant package and was retired.
		// The document OCR and media transcript emitters moved to the
		// extracted satellites (eshu-hq/eshu-collector-document-import and
		// eshu-hq/eshu-collector-media-import), which own their encoder
		// adoption; no document/ocr or document/media adoption target
		// remains in-tree.
		{
			path: "../../tools/internal/doctruth/extractor.go",
			calls: []string{
				"EncodeClaimCandidate",
				"EncodeEntityMention",
			},
		},
		{
			path: "../../tools/internal/doctruth/verifier.go",
			calls: []string{
				"EncodeEvidencePacket",
				"EncodeFinding",
			},
		},
	}

	for _, target := range targets {
		t.Run(target.path, func(t *testing.T) {
			calls := selectorCalls(t, target.path)
			var missing []string
			for _, call := range target.calls {
				if !calls[call] {
					missing = append(missing, call)
				}
			}
			if len(missing) > 0 {
				sort.Strings(missing)
				t.Fatalf("missing factschema encoder call(s): %s", strings.Join(missing, ", "))
			}
		})
	}
}

func selectorCalls(t *testing.T, path string) map[string]bool {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	calls := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		calls[selector.Sel.Name] = true
		return true
	})
	return calls
}
