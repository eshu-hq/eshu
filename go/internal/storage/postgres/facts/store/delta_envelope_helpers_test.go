// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

// Test-only envelope builders for Postgres delta-overlay storage regressions.
// Narrowed scope: these helpers construct minimal facts.Envelope fixtures for
// canonical relative paths and do not replicate the retired in-tree collector's
// full FileFactEnvelope normalization (fingerprint wall-clock collapse,
// PayloadString language fallback, symlink canonicalization, isDependency, or
// optional content/entity metadata fields). Full collector envelope behavior is
// owned and tested by eshu-hq/eshu-collector-git.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

type pgTestContentFile struct {
	relativePath string
	body         string
	digest       string
	language     string
	commitSHA    string
}

type pgTestContentEntity struct {
	entityID     string
	relativePath string
	entityType   string
	entityName   string
	startLine    int
	endLine      int
	language     string
	sourceCache  string
	indexedAt    time.Time
}

func pgTestFactEnvelope(
	factKind, scopeID, generationID string,
	observedAt time.Time,
	factKey string,
	payload map[string]any,
	sourceURI string,
) facts.Envelope {
	return facts.Envelope{
		FactID: facts.StableID(
			"GoGitCollectorFact",
			map[string]any{
				"fact_key":      factKey,
				"fact_kind":     factKind,
				"generation_id": generationID,
				"scope_id":      scopeID,
			},
		),
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         factKind,
		StableFactKey:    factKey,
		CollectorKind:    "git",
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       observedAt,
		Payload:          payload,
		SourceRef: facts.Ref{
			SourceSystem:   "git",
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        factKey,
			SourceURI:      sourceURI,
			SourceRecordID: factKey,
		},
	}
}

func pgTestRepositoryFactEnvelope(
	repoPath string,
	repo repositoryidentity.Metadata,
	sourceRunID, scopeID, generationID string,
	observedAt time.Time,
	parsedFileCount int,
	defaultBranch string,
	delta bool,
	deltaRelativePaths, deltaDeletedRelativePaths []string,
) facts.Envelope {
	payload := map[string]any{
		"graph_id":          repo.ID,
		"graph_kind":        "repository",
		"name":              repo.Name,
		"repo_id":           repo.ID,
		"parsed_file_count": fmt.Sprintf("%d", parsedFileCount),
		"is_dependency":     false,
	}
	if repo.RepoSlug != "" {
		payload["repo_slug"] = repo.RepoSlug
	}
	if repo.RemoteURL != "" {
		payload["remote_url"] = repo.RemoteURL
	}
	if repo.LocalPath != "" {
		payload["local_path"] = repo.LocalPath
	}
	if defaultBranch != "" {
		payload["default_branch"] = defaultBranch
	}
	if delta {
		payload["delta_generation"] = true
		payload["delta_relative_paths"] = append([]string(nil), deltaRelativePaths...)
		payload["delta_deleted_relative_paths"] = append([]string(nil), deltaDeletedRelativePaths...)
	}
	if strings.TrimSpace(sourceRunID) != "" {
		payload["source_run_id"] = sourceRunID
	}
	return pgTestFactEnvelope("repository", scopeID, generationID, observedAt, "repository:"+repo.ID, payload, repoPath)
}

func pgTestFileFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	fileData map[string]any,
) facts.Envelope {
	filePath, _ := fileData["path"].(string)
	relativePath := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(filePath, repoPath)), "/")
	payload := map[string]any{
		"graph_id":         repoID + ":" + relativePath,
		"graph_kind":       "file",
		"repo_id":          repoID,
		"relative_path":    relativePath,
		"parsed_file_data": fileData,
		"is_dependency":    false,
	}
	if lang, _ := fileData["language"].(string); lang != "" {
		payload["language"] = lang
	}
	return pgTestFactEnvelope("file", scopeID, generationID, observedAt, "file:"+repoID+":"+relativePath, payload, filePath)
}

func pgTestContentFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	snap pgTestContentFile,
) facts.Envelope {
	payload := map[string]any{
		"content_path":   snap.relativePath,
		"content_body":   snap.body,
		"content_digest": snap.digest,
		"repo_id":        repoID,
	}
	if snap.language != "" {
		payload["language"] = snap.language
	}
	if snap.commitSHA != "" {
		payload["commit_sha"] = snap.commitSHA
	}
	return pgTestFactEnvelope(
		"content",
		scopeID,
		generationID,
		observedAt,
		"content:"+repoID+":"+snap.relativePath,
		payload,
		filepath.Join(repoPath, filepath.FromSlash(snap.relativePath)),
	)
}

func pgTestContentEntityFactEnvelope(
	repoPath, repoID, scopeID, generationID string,
	observedAt time.Time,
	snap pgTestContentEntity,
) facts.Envelope {
	payload := map[string]any{
		"graph_id":      snap.entityID,
		"graph_kind":    "content_entity",
		"entity_id":     snap.entityID,
		"repo_id":       repoID,
		"relative_path": snap.relativePath,
		"entity_type":   snap.entityType,
		"entity_name":   snap.entityName,
		"start_line":    snap.startLine,
		"end_line":      snap.endLine,
		"language":      snap.language,
		"source_cache":  snap.sourceCache,
		"indexed_at":    snap.indexedAt.UTC().Format(time.RFC3339Nano),
	}
	return pgTestFactEnvelope(
		"content_entity",
		scopeID,
		generationID,
		observedAt,
		"content_entity:"+snap.entityID,
		payload,
		filepath.Join(repoPath, filepath.FromSlash(snap.relativePath)),
	)
}

type recordedContentPolicyFile struct {
	SourceSHA256 string `json:"source_sha256"`
	ContentBody  string `json:"content_body"`
}

// loadRecordedContentPolicyBody verifies the sha256 of rawSource against the
// eshu-collector-git-satellite recorded content fixture and returns the
// satellite-emitted content body for relativePath.
func loadRecordedContentPolicyBody(t *testing.T, relativePath, rawSource string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "content_policy_redacted.recorded.json"))
	if err != nil {
		t.Fatalf("read recorded content policy fixture: %v", err)
	}
	var fixture struct {
		Files map[string]recordedContentPolicyFile `json:"files"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal recorded content policy fixture: %v", err)
	}
	entry, ok := fixture.Files[relativePath]
	if !ok {
		t.Fatalf("recorded content policy fixture missing %q", relativePath)
	}
	sum := sha256.Sum256([]byte(rawSource))
	if got := hex.EncodeToString(sum[:]); got != entry.SourceSHA256 {
		t.Fatalf("%s sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite collect -sdk-stdio", relativePath, got, entry.SourceSHA256)
	}
	return entry.ContentBody
}

const policyFindingsYarnrc = `nodeLinker: node-modules
npmAuthToken: YarnTokSeed0123456789
npmScopes:
  acme:
    npmAuthToken: AKIAABCDEFGHIJKLMNOP
    npmRegistryServer: "https://ci:YarnPassSeed99@npm.example.com/"
# old token xoxb-0123456789abYarnSlackSeed
npmAuthIdent: "YarnIdentSeed0123456789"
unsafeHttpWhitelist:
  - "*.example.com"
npmPublishRegistry: "${NPM_PUBLISH}"
shortToken:
  npmAuthToken: abcde
`

const policyFindingsTfvars = `db_password = "TfPwSeed0123456789"
app_secrets = {
  stripe = "TfStripeSeed0123456789"
  token  = "TfTokSeed0123456789"
}
user_data = <<EOT
export PASSWORD=TfHeredocSeed0123
EOT
# legacy api_key = TfCommentSeed0123
endpoint = "https://svc:TfUrlSeed0123@db.example.com/x"
instance_count = 3
`

var policyFindingsSeeds = []string{
	"YarnTokSeed", "AKIAABCDEFGHIJKLMNOP", "YarnPassSeed", "YarnSlackSeed", "YarnIdentSeed",
	"TfPwSeed", "TfStripeSeed", "TfTokSeed", "TfHeredocSeed", "TfCommentSeed", "TfUrlSeed",
}

// TestRecordedSatelliteFixturesMatchSourceDigests hermetically verifies every
// satellite-recorded fixture used by live Postgres tests in this package so
// source-digest drift or JSON decoding regressions fail even without a live DB.
func TestRecordedSatelliteFixturesMatchSourceDigests(t *testing.T) {
	t.Parallel()

	yarnrc := loadRecordedContentPolicyBody(t, "web/.yarnrc.yml", policyFindingsYarnrc)
	tfvars := loadRecordedContentPolicyBody(t, "infra/terraform.tfvars", policyFindingsTfvars)
	npmrc := loadRecordedContentPolicyBody(t, policyUpgradePath, policyUpgradeBody)
	if yarnrc == "" || tfvars == "" || npmrc != "" {
		t.Fatalf("unexpected recorded policy bodies: yarnrc=%d tfvars=%d npmrc=%d", len(yarnrc), len(tfvars), len(npmrc))
	}
	for _, seed := range policyFindingsSeeds {
		if strings.Contains(yarnrc, seed) || strings.Contains(tfvars, seed) {
			t.Fatalf("recorded content policy fixture leaked seed %q", seed)
		}
	}

	if rows := testfixtures.ResolverParsedSwiftRows(t, "s", "g", testfixtures.ResolverSwiftPins); len(rows) != len(testfixtures.ResolverSwiftPins) {
		t.Fatalf("resolverSwiftPins rows = %d, want %d", len(rows), len(testfixtures.ResolverSwiftPins))
	}
	feedPins := testfixtures.ResolverSwiftFeedPins()
	if rows := testfixtures.ResolverParsedSwiftRows(t, "s", "g", feedPins); len(rows) != len(feedPins) {
		t.Fatalf("resolverSwiftFeedPins rows = %d, want %d", len(rows), len(feedPins))
	}

	jsKeys := loaderJSConsumerKeys(t)
	if len(jsKeys) < 2 {
		t.Fatalf("loaderJSConsumerKeys = %v, want at least 2 keys", jsKeys)
	}
	_ = loadRecordedLoaderFixture(t, "js_producer", map[string]string{"package.json": loaderJSManifest, "src/index.ts": loaderJSProducer}, "src/index.ts")
	_ = loadRecordedLoaderFixture(t, "php_instance_producer", map[string]string{
		"composer.json":  `{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}}}`,
		"src/Logger.php": "<?php\nnamespace Acme\\Logging;\n\nclass Logger\n{\n    public function info(string $message): void {}\n}\n",
	}, "src/Logger.php")
	_ = loadRecordedLoaderFixture(t, "php_instance_consumer", map[string]string{
		"composer.json": `{"name": "acme/app", "autoload": {"psr-4": {"App\\": "app/"}}}`,
		"composer.lock": `{"packages": [{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}}}]}`,
		"app/Service.php": "<?php\nnamespace App;\n\nuse Acme\\Logging\\Logger;\n\n" +
			"class Service\n{\n    public function run(): void\n    {\n        $logger = new Logger();\n        $logger->info('x');\n    }\n}\n",
	}, "app/Service.php")
	_ = loadRecordedLoaderFixture(t, "php_function_producer", map[string]string{
		"composer.json":     `{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}, "files": ["src/functions.php"]}}`,
		"src/functions.php": "<?php\nnamespace Acme\\Logging;\n\nfunction format_message(string $message): string { return $message; }\n",
	}, "src/functions.php")
	_ = loadRecordedLoaderFixture(t, "php_function_consumer", map[string]string{
		"composer.json": `{"name": "acme/app", "autoload": {"psr-4": {"App\\": "app/"}}}`,
		"composer.lock": `{"packages": [{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}}}]}`,
		"app/run.php":   "<?php\nnamespace App;\n\nuse function Acme\\Logging\\format_message;\n\nfunction run(): void\n{\n    format_message('y');\n}\n",
	}, "app/run.php")
}
