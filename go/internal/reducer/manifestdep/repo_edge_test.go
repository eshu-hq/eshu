// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package manifestdep_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	parserjson "github.com/eshu-hq/eshu/go/internal/parser/json"
	"github.com/eshu-hq/eshu/go/internal/parser/maven"
	"github.com/eshu-hq/eshu/go/internal/parser/pythondep"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/manifestdep"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/sourcetool"
)

func parseManifestFileEnvelope(t *testing.T, repoID, relPath, body string) facts.Envelope {
	t.Helper()
	dir := t.TempDir()
	fullPath := filepath.Join(dir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o750); err != nil {
		t.Fatalf("MkdirAll(%q): %v", fullPath, err)
	}
	if err := os.WriteFile(fullPath, []byte(body), 0o600); err != nil {
		t.Fatalf("WriteFile(%q): %v", fullPath, err)
	}
	var (
		parsed map[string]any
		err    error
		lang   string
	)
	switch filepath.Base(relPath) {
	case "package.json", "composer.json":
		parsed, err = parserjson.Parse(fullPath, false, shared.Options{}, parserjson.Config{})
		lang = "json"
	case "pom.xml":
		parsed, err = maven.Parse(fullPath, false, shared.Options{})
		lang = "maven"
	case "pyproject.toml":
		parsed, err = pythondep.ParsePyProject(fullPath)
		lang = "python_toml"
	default:
		t.Fatalf("unsupported test manifest %q", relPath)
	}
	if err != nil {
		t.Fatalf("parse %s: %v", relPath, err)
	}
	return facts.Envelope{
		FactID:        "file:" + repoID + ":" + relPath,
		ScopeID:       "git:" + repoID,
		GenerationID:  "gen-1",
		FactKind:      factload.FactKindFile,
		StableFactKey: "file:" + repoID + ":" + relPath,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"repo_id":          repoID,
			"relative_path":    relPath,
			"language":         lang,
			"parsed_file_data": parsed,
		},
	}
}

func ownerDeclarationsFromEnvelopes(t *testing.T, envelopes []facts.Envelope) []manifestdep.OwnerDeclaration {
	t.Helper()
	var decls []manifestdep.OwnerDeclaration
	for _, env := range envelopes {
		repoID, _ := env.Payload["repo_id"].(string)
		relPath, _ := env.Payload["relative_path"].(string)
		parsed, _ := env.Payload["parsed_file_data"].(map[string]any)
		pm, ok := parsed["package_manifest"].(map[string]any)
		if !ok {
			continue
		}
		eco, _ := pm["ecosystem"].(string)
		name, _ := pm["name"].(string)
		decls = append(decls, manifestdep.OwnerDeclaration{
			RepoID:       repoID,
			Ecosystem:    eco,
			PackageName:  name,
			RelativePath: relPath,
		})
	}
	return decls
}

func TestBuildRepoDependencyIntentsPositiveAcrossAllFourEcosystems(t *testing.T) {
	t.Parallel()

	ownerEnvelopes := []facts.Envelope{
		parseManifestFileEnvelope(t, "repo-npm-sdk", "package.json", `{"name": "@acme/shared-sdk", "version": "1.0.0"}`),
		parseManifestFileEnvelope(t, "repo-maven-core", "pom.xml", `<project><parent><groupId>com.acme</groupId><artifactId>parent</artifactId></parent><artifactId>core-lib</artifactId></project>`),
		parseManifestFileEnvelope(t, "repo-php-sdk", "composer.json", `{"name": "acme/php-sdk"}`),
		parseManifestFileEnvelope(t, "repo-py-utils", "pyproject.toml", "[project]\nname = \"Acme_Core.Utils\"\n"),
		parseManifestFileEnvelope(t, "repo-py-poetry", "pyproject.toml", "[tool.poetry]\nname = \"Acme.Poetry_SDK\"\n"),
	}
	owners := manifestdep.BuildOwnerIndex(ownerDeclarationsFromEnvelopes(t, ownerEnvelopes))

	cases := []struct {
		name         string
		consumerRepo string
		relPath      string
		body         string
		wantTarget   string
		wantTool     string
		wantType     string
		wantKind     relationships.EvidenceKind
	}{
		{
			name:         "npm scoped package without source imports",
			consumerRepo: "repo-mobile-app",
			relPath:      "package.json",
			body: `{
  "name": "@acme/mobile-app",
  "dependencies": {"@acme/shared-sdk": "^2.0.0", "react": "^18.2.0"}
}`,
			wantTarget: "repo-npm-sdk",
			wantTool:   "npm",
			wantType:   "npm_manifest_dependency",
			wantKind:   relationships.EvidenceKindNpmManifestDependency,
		},
		{
			name:         "npm alias spec resolves target package",
			consumerRepo: "repo-web-app",
			relPath:      "package.json",
			body: `{
  "name": "@acme/web-app",
  "devDependencies": {"sdk-alias": "npm:@acme/shared-sdk@^2.0.0"}
}`,
			wantTarget: "repo-npm-sdk",
			wantTool:   "npm",
			wantType:   "npm_manifest_dependency",
			wantKind:   relationships.EvidenceKindNpmManifestDependency,
		},
		{
			name:         "maven parent-inherited groupId coordinate",
			consumerRepo: "repo-java-service",
			relPath:      "pom.xml",
			body: `<project>
  <groupId>com.acme</groupId>
  <artifactId>java-service</artifactId>
  <dependencies>
    <dependency><groupId>com.acme</groupId><artifactId>core-lib</artifactId><version>1.0.0</version></dependency>
    <dependency><groupId>org.slf4j</groupId><artifactId>slf4j-api</artifactId><version>2.0.0</version></dependency>
  </dependencies>
</project>`,
			wantTarget: "repo-maven-core",
			wantTool:   "maven",
			wantType:   "maven_manifest_dependency",
			wantKind:   relationships.EvidenceKindMavenManifestDependency,
		},
		{
			name:         "composer require and require-dev",
			consumerRepo: "repo-php-app",
			relPath:      "composer.json",
			body: `{
  "name": "acme/php-app",
  "require": {"php": ">=8.2", "symfony/console": "^7.0"},
  "require-dev": {"acme/php-sdk": "^1.0"}
}`,
			wantTarget: "repo-php-sdk",
			wantTool:   "composer",
			wantType:   "composer_manifest_dependency",
			wantKind:   relationships.EvidenceKindComposerManifestDependency,
		},
		{
			name:         "pyproject PEP 503 matches Acme_Core.Utils",
			consumerRepo: "repo-py-service",
			relPath:      "pyproject.toml",
			body: `
[project]
name = "acme-service"
dependencies = ["acme-core-utils>=1.0", "requests>=2.31"]
`,
			wantTarget: "repo-py-utils",
			wantTool:   "pip",
			wantType:   "pypi_manifest_dependency",
			wantKind:   relationships.EvidenceKindPyPIManifestDependency,
		},
		{
			name:         "pyproject poetry owner matches normalized dep",
			consumerRepo: "repo-py-worker",
			relPath:      "pyproject.toml",
			body: `
[tool.poetry]
name = "acme-worker"

[tool.poetry.dependencies]
python = "^3.12"
acme-poetry-sdk = "^0.5"
`,
			wantTarget: "repo-py-poetry",
			wantTool:   "pip",
			wantType:   "pypi_manifest_dependency",
			wantKind:   relationships.EvidenceKindPyPIManifestDependency,
		},
	}

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := parseManifestFileEnvelope(t, tc.consumerRepo, tc.relPath, tc.body)
			rows, counts := manifestdep.BuildRepoDependencyIntents(manifestdep.RepoDependencyInput{
				ScopeID:       "git:" + tc.consumerRepo,
				GenerationID:  "gen-1",
				SourceRunID:   manifestdep.SourceRunID("git:" + tc.consumerRepo),
				CreatedAt:     now,
				FileEnvelopes: []facts.Envelope{env},
				Owners:        owners,
			})
			if len(rows) != 1 {
				t.Fatalf("rows = %d (%+v), want 1; counts=%+v", len(rows), rows, counts)
			}
			p := rows[0].Payload
			if got := p["repo_id"]; got != tc.consumerRepo {
				t.Errorf("repo_id = %v, want %q", got, tc.consumerRepo)
			}
			if got := p["target_repo_id"]; got != tc.wantTarget {
				t.Errorf("target_repo_id = %v, want %q", got, tc.wantTarget)
			}
			if got := p["relationship_type"]; got != "DEPENDS_ON" {
				t.Errorf("relationship_type = %v, want DEPENDS_ON", got)
			}
			if got := p["evidence_source"]; got != manifestdep.EvidenceSource {
				t.Errorf("evidence_source = %v, want %q", got, manifestdep.EvidenceSource)
			}
			if got := p["source_tool"]; got != tc.wantTool {
				t.Errorf("source_tool = %v, want %q", got, tc.wantTool)
			}
			if !sourcetool.IsValid(tc.wantTool) {
				t.Errorf("source_tool %q is not in sourcetool.Canonical", tc.wantTool)
			}
			if got := p["evidence_type"]; got != tc.wantType {
				t.Errorf("evidence_type = %v, want %q", got, tc.wantType)
			}
			if got := p["evidence_kinds"]; !reflect.DeepEqual(got, []string{string(tc.wantKind)}) {
				t.Errorf("evidence_kinds = %#v, want [%q]", got, tc.wantKind)
			}
		})
	}
}

func TestBuildRepoDependencyIntentsNegativeAmbiguousSelfAndFixtures(t *testing.T) {
	t.Parallel()

	owners := manifestdep.BuildOwnerIndex([]manifestdep.OwnerDeclaration{
		// Ambiguous: two distinct repos declare @acme/dup-lib.
		{RepoID: "repo-dup-a", Ecosystem: "npm", PackageName: "@acme/dup-lib", RelativePath: "package.json"},
		{RepoID: "repo-dup-b", Ecosystem: "npm", PackageName: "@acme/dup-lib", RelativePath: "package.json"},
		// Unique self owner.
		{RepoID: "repo-self", Ecosystem: "npm", PackageName: "@acme/self-lib", RelativePath: "package.json"},
		// Same repo declaring the same package in two paths stays unique (idempotent).
		{RepoID: "repo-mono", Ecosystem: "npm", PackageName: "@acme/mono-pkg", RelativePath: "packages/a/package.json"},
		{RepoID: "repo-mono", Ecosystem: "npm", PackageName: "@acme/mono-pkg", RelativePath: "packages/b/package.json"},
		// Fixture / vendored manifests must be excluded from owner index.
		{RepoID: "repo-fixture", Ecosystem: "npm", PackageName: "@acme/fixture-only", RelativePath: "tests/fixtures/package.json"},
		{RepoID: "repo-vendored", Ecosystem: "npm", PackageName: "@acme/vendor-only", RelativePath: "node_modules/@acme/vendor-only/package.json"},
	})

	consumerEnv := parseManifestFileEnvelope(t, "repo-self", "package.json", `{
  "name": "@acme/self-lib",
  "dependencies": {
    "@acme/dup-lib": "^1.0.0",
    "@acme/self-lib": "^1.0.0",
    "@acme/fixture-only": "^1.0.0",
    "@acme/vendor-only": "^1.0.0",
    "react": "^18.0.0",
    "lodash": "^4.17.21"
  }
}`)
	rows, counts := manifestdep.BuildRepoDependencyIntents(manifestdep.RepoDependencyInput{
		ScopeID:       "git:repo-self",
		GenerationID:  "gen-1",
		SourceRunID:   manifestdep.SourceRunID("git:repo-self"),
		CreatedAt:     time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
		FileEnvelopes: []facts.Envelope{consumerEnv},
		Owners:        owners,
	})
	if len(rows) != 0 {
		t.Fatalf("got %d rows (%+v), want 0 (ambiguous, self, fixture, vendor, and external must all drop)", len(rows), rows)
	}
	if counts.SkippedAmbiguous != 1 {
		t.Errorf("SkippedAmbiguous = %d, want 1", counts.SkippedAmbiguous)
	}
	if counts.SkippedSelf != 1 {
		t.Errorf("SkippedSelf = %d, want 1", counts.SkippedSelf)
	}
	if counts.SkippedNoOwner != 4 {
		t.Errorf("SkippedNoOwner = %d, want 4 (fixture, vendor, react, lodash)", counts.SkippedNoOwner)
	}

	// Verify same-repo duplicate declaration stayed unique and resolves cleanly.
	monoConsumer := parseManifestFileEnvelope(t, "repo-app", "package.json", `{"dependencies": {"@acme/mono-pkg": "^1.0.0"}}`)
	monoRows, _ := manifestdep.BuildRepoDependencyIntents(manifestdep.RepoDependencyInput{
		ScopeID:       "git:repo-app",
		GenerationID:  "gen-1",
		SourceRunID:   manifestdep.SourceRunID("git:repo-app"),
		CreatedAt:     time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
		FileEnvelopes: []facts.Envelope{monoConsumer},
		Owners:        owners,
	})
	if len(monoRows) != 1 || monoRows[0].Payload["target_repo_id"] != "repo-mono" {
		t.Fatalf("monoRows = %+v, want 1 edge targeting repo-mono", monoRows)
	}
}

func TestBuildRepoEdgeRefreshIntentsRetractsRemovedOrAmbiguousDependency(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	uniqueOwners := manifestdep.BuildOwnerIndex([]manifestdep.OwnerDeclaration{
		{RepoID: "repo-sdk", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
	})

	// Generation 1: dependency present -> upsert emitted, no retract emitted.
	gen1Env := parseManifestFileEnvelope(t, "repo-app", "package.json", `{"dependencies": {"@acme/shared-sdk": "^1.0.0"}}`)
	gen1Input := manifestdep.RepoDependencyInput{
		ScopeID:       "git:repo-app",
		GenerationID:  "gen-1",
		SourceRunID:   manifestdep.SourceRunID("git:repo-app"),
		CreatedAt:     now,
		FileEnvelopes: []facts.Envelope{gen1Env},
		Owners:        uniqueOwners,
	}
	gen1Upserts, _ := manifestdep.BuildRepoDependencyIntents(gen1Input)
	gen1Retracts, _ := manifestdep.BuildRepoEdgeRefreshIntents(gen1Input)
	if len(gen1Upserts) != 1 || len(gen1Retracts) != 0 {
		t.Fatalf("gen-1 upserts=%d retracts=%d, want 1 and 0", len(gen1Upserts), len(gen1Retracts))
	}

	// Generation 2: dependency removed -> 0 upserts, 1 retract with matching source-run identity.
	gen2Env := parseManifestFileEnvelope(t, "repo-app", "package.json", `{"dependencies": {"react": "^18.0.0"}}`)
	gen2Input := manifestdep.RepoDependencyInput{
		ScopeID:       "git:repo-app",
		GenerationID:  "gen-2",
		SourceRunID:   manifestdep.SourceRunID("git:repo-app"),
		CreatedAt:     now.Add(time.Minute),
		FileEnvelopes: []facts.Envelope{gen2Env},
		Owners:        uniqueOwners,
	}
	gen2Upserts, _ := manifestdep.BuildRepoDependencyIntents(gen2Input)
	gen2Retracts, _ := manifestdep.BuildRepoEdgeRefreshIntents(gen2Input)
	if len(gen2Upserts) != 0 || len(gen2Retracts) != 1 {
		t.Fatalf("gen-2 upserts=%d retracts=%d, want 0 and 1", len(gen2Upserts), len(gen2Retracts))
	}
	retract := gen2Retracts[0]
	if got := retract.Payload["action"]; got != "retract" {
		t.Errorf("retract action = %v, want retract", got)
	}
	if got := retract.Payload["evidence_source"]; got != manifestdep.EvidenceSource {
		t.Errorf("retract evidence_source = %v, want %q", got, manifestdep.EvidenceSource)
	}
	if got := retract.SourceRunID; got != gen1Upserts[0].SourceRunID {
		t.Errorf("retract SourceRunID = %q, want %q (must match upsert acceptance key)", got, gen1Upserts[0].SourceRunID)
	}

	// Generation 3: owner becomes ambiguous -> 0 upserts, 1 retract.
	ambiguousOwners := manifestdep.BuildOwnerIndex([]manifestdep.OwnerDeclaration{
		{RepoID: "repo-sdk-a", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
		{RepoID: "repo-sdk-b", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
	})
	gen3Input := gen1Input
	gen3Input.GenerationID = "gen-3"
	gen3Input.Owners = ambiguousOwners
	gen3Upserts, gen3Counts := manifestdep.BuildRepoDependencyIntents(gen3Input)
	gen3Retracts, _ := manifestdep.BuildRepoEdgeRefreshIntents(gen3Input)
	if len(gen3Upserts) != 0 || len(gen3Retracts) != 1 || gen3Counts.SkippedAmbiguous != 1 {
		t.Fatalf("gen-3 upserts=%d retracts=%d ambiguous=%d, want 0, 1, 1", len(gen3Upserts), len(gen3Retracts), gen3Counts.SkippedAmbiguous)
	}
}

func TestBuildRepoDependencyIntentsSkipsMavenDependencyManagement(t *testing.T) {
	t.Parallel()

	ownerEnvelopes := []facts.Envelope{
		parseManifestFileEnvelope(t, "repo-maven-core", "pom.xml", `<project><groupId>com.acme</groupId><artifactId>core-lib</artifactId></project>`),
		parseManifestFileEnvelope(t, "repo-maven-bom", "pom.xml", `<project><groupId>com.acme</groupId><artifactId>platform-bom</artifactId></project>`),
	}
	owners := manifestdep.BuildOwnerIndex(ownerDeclarationsFromEnvelopes(t, ownerEnvelopes))
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	t.Run("dependencyManagement only emits zero edges and retracts", func(t *testing.T) {
		t.Parallel()
		bomEnv := parseManifestFileEnvelope(t, "repo-parent-pom", "pom.xml", `<project>
  <groupId>com.acme</groupId>
  <artifactId>parent-pom</artifactId>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>com.acme</groupId>
        <artifactId>core-lib</artifactId>
        <version>1.2.3</version>
      </dependency>
      <dependency>
        <groupId>com.acme</groupId>
        <artifactId>platform-bom</artifactId>
        <version>2.0.0</version>
        <type>pom</type>
        <scope>import</scope>
      </dependency>
    </dependencies>
  </dependencyManagement>
</project>`)
		input := manifestdep.RepoDependencyInput{
			ScopeID:       "git:repo-parent-pom",
			GenerationID:  "gen-1",
			SourceRunID:   manifestdep.SourceRunID("git:repo-parent-pom"),
			CreatedAt:     now,
			FileEnvelopes: []facts.Envelope{bomEnv},
			Owners:        owners,
		}
		rows, counts := manifestdep.BuildRepoDependencyIntents(input)
		if len(rows) != 0 {
			t.Fatalf("got %d rows (%+v), want 0 (dependencyManagement pins must not emit DEPENDS_ON edges)", len(rows), rows)
		}
		if counts.Considered != 0 {
			t.Errorf("Considered = %d, want 0", counts.Considered)
		}
		retracts, _ := manifestdep.BuildRepoEdgeRefreshIntents(input)
		if len(retracts) != 1 {
			t.Fatalf("retracts = %d (%+v), want 1", len(retracts), retracts)
		}
	})

	t.Run("dependencies entry still emits edge while dependencyManagement pin is ignored", func(t *testing.T) {
		t.Parallel()
		serviceEnv := parseManifestFileEnvelope(t, "repo-java-service", "pom.xml", `<project>
  <groupId>com.acme</groupId>
  <artifactId>java-service</artifactId>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>com.acme</groupId>
        <artifactId>platform-bom</artifactId>
        <version>2.0.0</version>
        <type>pom</type>
        <scope>import</scope>
      </dependency>
    </dependencies>
  </dependencyManagement>
  <dependencies>
    <dependency>
      <groupId>com.acme</groupId>
      <artifactId>core-lib</artifactId>
      <version>1.2.3</version>
    </dependency>
  </dependencies>
</project>`)
		input := manifestdep.RepoDependencyInput{
			ScopeID:       "git:repo-java-service",
			GenerationID:  "gen-1",
			SourceRunID:   manifestdep.SourceRunID("git:repo-java-service"),
			CreatedAt:     now,
			FileEnvelopes: []facts.Envelope{serviceEnv},
			Owners:        owners,
		}
		rows, counts := manifestdep.BuildRepoDependencyIntents(input)
		if len(rows) != 1 {
			t.Fatalf("got %d rows (%+v), want 1; counts=%+v", len(rows), rows, counts)
		}
		if got := rows[0].Payload["target_repo_id"]; got != "repo-maven-core" {
			t.Errorf("target_repo_id = %v, want %q", got, "repo-maven-core")
		}
		if counts.Considered != 1 || counts.Written != 1 {
			t.Errorf("counts = %+v, want Considered=1 Written=1", counts)
		}
		retracts, _ := manifestdep.BuildRepoEdgeRefreshIntents(input)
		if len(retracts) != 0 {
			t.Fatalf("retracts = %d (%+v), want 0", len(retracts), retracts)
		}
	})
}

func TestBuildRepoEdgeRefreshIntentsCountsMalformedFileEnvelopes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	input := manifestdep.RepoDependencyInput{
		ScopeID:      "git:repo-app",
		GenerationID: "gen-1",
		SourceRunID:  manifestdep.SourceRunID("git:repo-app"),
		CreatedAt:    now,
		FileEnvelopes: []facts.Envelope{
			{
				FactID:   "file:bad-parsed",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":          "repo-app",
					"relative_path":    "package.json",
					"parsed_file_data": "not-an-object",
				},
			},
			{
				FactID:   "file:missing-repo",
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":          "",
					"relative_path":    "package.json",
					"parsed_file_data": map[string]any{},
				},
			},
		},
	}

	retracts, counts := manifestdep.BuildRepoEdgeRefreshIntents(input)
	if len(retracts) != 0 {
		t.Fatalf("retracts = %+v, want empty", retracts)
	}
	if got, want := counts.SkippedMalformedFile, 2; got != want {
		t.Fatalf("counts.SkippedMalformedFile = %d, want %d", got, want)
	}
}
