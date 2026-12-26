// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producerstore

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/eshu-hq/eshu-sdk/parsercontract/manifest/composer"
	"github.com/eshu-hq/eshu-sdk/parsercontract/manifest/maven"
	pymanifest "github.com/eshu-hq/eshu-sdk/parsercontract/manifest/python"
	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
)

// InTreePackageManifestsQuery reads every active, generation-tagged in-tree
// package manifest (package.json, pom.xml, composer.json, pyproject.toml)
// across repository scopes for the manifest-dependency owner index (issue
// #12707). It mirrors PackageManifestsQuery and ComposerManifestsQuery: a
// MATERIALIZED CTE over content_files excluding node_modules*, vendor/, and
// fixture-style directories (shared.FixtureDirPattern), joined to
// ingestion_scopes and active scope_generations, keeping only rows whose
// writing generation actually activated.
const InTreePackageManifestsQuery = `
WITH manifest AS MATERIALIZED (
    SELECT repo_id, relative_path, content, generation_id
    FROM content_files
    WHERE (
        relative_path = 'package.json' OR relative_path LIKE '%/package.json'
        OR relative_path = 'pom.xml' OR relative_path LIKE '%/pom.xml'
        OR relative_path = 'composer.json' OR relative_path LIKE '%/composer.json'
        OR relative_path = 'pyproject.toml' OR relative_path LIKE '%/pyproject.toml'
    )
      AND relative_path !~* '(^|/)node_modules[^/]*/'
      AND relative_path !~ '(^|/)vendor/'
      AND relative_path !~ '` + pathrule.FixtureDirPattern + `'
),
tagged AS (
    SELECT manifest.repo_id, manifest.relative_path, manifest.content,
           tag.activated_at AS tag_activated_at
    FROM manifest
    LEFT JOIN scope_generations AS tag ON tag.generation_id = manifest.generation_id
)
SELECT
    tagged.repo_id,
    tagged.relative_path,
    tagged.content
FROM tagged
JOIN ingestion_scopes AS scope
  ON scope.source_key = tagged.repo_id
 AND scope.scope_kind = 'repository'
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
 AND generation.status = 'active'
WHERE tagged.tag_activated_at IS NOT NULL
ORDER BY tagged.repo_id ASC, tagged.relative_path ASC
`

// ManifestOwnerRow is one repository's declared package ownership parsed from
// an active in-tree manifest file stored in content_files.
type ManifestOwnerRow struct {
	RepoID       string
	Ecosystem    string
	PackageName  string
	RelativePath string
}

// ListActiveManifestOwnerDeclarations reads active in-tree package manifests
// from content_files and extracts each manifest's normalized owner coordinate
// using the ecosystem's canonical parser helper. Manifests that are malformed
// or declare no usable package name are silently skipped.
func (s Store) ListActiveManifestOwnerDeclarations(ctx context.Context) ([]ManifestOwnerRow, error) {
	if s.database == nil {
		return nil, fmt.Errorf("producer store database is required")
	}
	rows, err := s.database.QueryContext(ctx, InTreePackageManifestsQuery)
	if err != nil {
		return nil, fmt.Errorf("list active in-tree package manifests: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ManifestOwnerRow, 0)
	for rows.Next() {
		var repoID, relativePath, content string
		if err := rows.Scan(&repoID, &relativePath, &content); err != nil {
			return nil, fmt.Errorf("scan active in-tree package manifest: %w", err)
		}
		repoID = strings.TrimSpace(repoID)
		relativePath = strings.TrimSpace(relativePath)
		if repoID == "" || relativePath == "" {
			continue
		}
		ecosystem, packageName := extractInTreeManifestOwner(relativePath, content)
		if ecosystem == "" || packageName == "" {
			continue
		}
		out = append(out, ManifestOwnerRow{
			RepoID:       repoID,
			Ecosystem:    ecosystem,
			PackageName:  packageName,
			RelativePath: relativePath,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active in-tree package manifests: %w", err)
	}
	return out, nil
}

func extractInTreeManifestOwner(relativePath, content string) (string, string) {
	base := strings.ToLower(path.Base(strings.ReplaceAll(relativePath, "\\", "/")))
	switch base {
	case "package.json":
		name := strings.ToLower(strings.TrimSpace(PackageManifestName(content)))
		if name == "" {
			return "", ""
		}
		return "npm", name
	case "pom.xml":
		coord := maven.ExtractPackageCoordinate([]byte(content))
		if coord == "" {
			return "", ""
		}
		return "maven", coord
	case "composer.json":
		name := extractNormalizedComposerName(content)
		if name == "" {
			return "", ""
		}
		return "composer", name
	case "pyproject.toml":
		name := pymanifest.ExtractPyProjectPackageName([]byte(content))
		if name == "" {
			return "", ""
		}
		return "pypi", name
	default:
		return "", ""
	}
}

func extractNormalizedComposerName(content string) string {
	if name := ComposerManifestName(content); name != "" {
		return name
	}
	var doc struct {
		Name any `json:"name"`
	}
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return ""
	}
	raw, _ := doc.Name.(string)
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if !composer.ValidPackageName(normalized) {
		return ""
	}
	return normalized
}
