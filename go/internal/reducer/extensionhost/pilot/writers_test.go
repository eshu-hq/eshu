// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pilot

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
)

// canAssumeLiteralSites is every non-test core Go file that holds a string
// literal naming CAN_ASSUME, with why it is not an unkeyed writer. The pilot
// is granted core CAN_ASSUME only because every core writer of that type keys
// its MERGE on writer_key; a new site here must be reviewed against that rule
// before it joins the list.
var canAssumeLiteralSites = map[string]string{
	"go/internal/correlation/exposure/sink_catalog.go":                     "reader: exposure sink description, writes nothing",
	"go/internal/storage/cypher/retractable_pack_surfaces.generated.go":    "generated retract vocabulary from the bundled packs",
	"go/internal/storage/cypher/edge/materialized/single_type_families.go": "family registry; cites the keyed pack MERGE",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	return filepath.Clean(filepath.Join(pilotDir(t), "..", "..", ".."))
}

// TestCoreCanAssumeWritersAreKeyed is the grant condition for the pilot's
// CAN_ASSUME edge grant. Two halves: no Go code outside the reviewed list
// names CAN_ASSUME (so no bespoke Cypher writer exists), and every bundled
// pack output that writes CAN_ASSUME keys its MERGE on writer_key with a
// literal outside the host's "reducer/plugin/" writer-key namespace.
func TestCoreCanAssumeWritersAreKeyed(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	found := map[string]bool{}
	for _, dir := range []string{"go/internal", "go/cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !strings.Contains(string(src), "CAN_ASSUME") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				if v, err := strconv.Unquote(lit.Value); err == nil && strings.Contains(v, "CAN_ASSUME") {
					found[filepath.ToSlash(rel)] = true
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for site := range found {
		if _, ok := canAssumeLiteralSites[site]; !ok {
			t.Errorf("%s names CAN_ASSUME in a string literal and is not reviewed: an unkeyed writer there would merge onto plugin edges", site)
		}
	}
	for site := range canAssumeLiteralSites {
		if !found[site] {
			t.Errorf("%s no longer names CAN_ASSUME; drop it from canAssumeLiteralSites", site)
		}
	}

	writers := 0
	err := fs.WalkDir(bundled.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") || path == "manifest.yaml" {
			return err
		}
		raw, err := fs.ReadFile(bundled.FS, path)
		if err != nil {
			return err
		}
		var p struct {
			Outputs []struct {
				Name             string                    `yaml:"name"`
				Kind             string                    `yaml:"kind"`
				Label            string                    `yaml:"label"`
				EdgeIdentityKeys []string                  `yaml:"edge_identity_keys"`
				Properties       map[string]map[string]any `yaml:"properties"`
			} `yaml:"outputs"`
		}
		if err := yaml.Unmarshal(raw, &p); err != nil {
			return err
		}
		for _, out := range p.Outputs {
			if out.Kind != "edge" || out.Label != "CAN_ASSUME" {
				continue
			}
			writers++
			key, _ := out.Properties["writer_key"]["literal"].(string)
			if !slices.Equal(out.EdgeIdentityKeys, []string{"writer_key"}) || key == "" {
				t.Errorf("%s output %s writes CAN_ASSUME without a literal writer_key identity (keys %v, writer_key %q)",
					path, out.Name, out.EdgeIdentityKeys, key)
			}
			if strings.HasPrefix(key, "reducer/plugin/") {
				t.Errorf("%s output %s writer_key %q is in the extension host's plugin namespace", path, out.Name, key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if writers == 0 {
		t.Fatal("no bundled pack writes CAN_ASSUME; the census is reading the wrong tree")
	}
}
