// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8280 disposable PostgreSQL 18 proof that the unchanged production loader returns the producer file facts for every new parser-stamped key form (JS/TS static methods of a named and a default export, a PHP instance method, a PHP use function function) and both candidates when a mirror repository publishes the same package; producer and consumer payloads come from parser.DefaultEngine; enrolled in the live-postgres-readiness runner; about 0.1 s on a local PostgreSQL 18.6 on 2026-10-17; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// These tests prove on real Postgres that the production loader, unchanged by
// #8280, loads the producer file facts for every new key form, one test per
// shape. Producer and consumer payloads come from parser.DefaultEngine, so the
// keys the consumer asks for are exactly the ones the parser stamps.

const (
	loaderJSManifest = `{"name": "@acme/log", "main": "dist/index.js"}`
	loaderJSProducer = "export class Logger {\n  static create() { return new Logger(); }\n}\n\n" +
		"export default class Client {\n  static connect() {}\n}\n"
	loaderJSConsumer = "import { Logger } from \"@acme/log\";\nimport Client from \"@acme/log\";\n\n" +
		"export function run() {\n  Logger.create();\n  Client.connect();\n}\n"
)

// seedLoaderJSProducer stores the JS producer as an active scope with its
// package.json.
func seedLoaderJSProducer(t *testing.T, ctx context.Context, database db.Executor, suffix string, now time.Time) {
	t.Helper()
	producer := loadRecordedLoaderFixture(t, "js_producer", map[string]string{"package.json": loaderJSManifest, "src/index.ts": loaderJSProducer}, "src/index.ts")
	scope, repo, generation := "scope:js-log"+suffix, "repository:r_js_log"+suffix, "generation-js-log"+suffix
	seedActiveCodeCallSymbolRepositoryScope(t, ctx, database, scope, repo, generation, now)
	seedActiveCodeCallSymbolManifest(t, ctx, database, repo, "package.json", loaderJSManifest, generation, now)
	seedParsedFileFact(t, ctx, database, "fact-js-log"+suffix, scope, generation, "src/index.ts", producer, now)
}

func loaderJSConsumerKeys(t *testing.T) []string {
	t.Helper()
	return callPackageKeys(loadRecordedLoaderFixture(t, "js_consumer", map[string]string{
		"package.json": `{"name": "acme-app", "dependencies": {"@acme/log": "1.0.0"}}`,
		"src/app.ts":   loaderJSConsumer,
	}, "src/app.ts"))
}

// assertLoaderLoads fails unless consumerKeys holds each key and the loader
// returns exactly wantIDs for it.
func assertLoaderLoads(t *testing.T, ctx context.Context, store *FactStore, consumerKeys []string, want map[string][]string) {
	t.Helper()
	for key, wantIDs := range want {
		if !slices.Contains(consumerKeys, key) {
			t.Fatalf("consumer parse keys = %v, want %q among them", consumerKeys, key)
		}
		loaded, err := store.LoadActiveCodeCallSymbolDefinitionFacts(ctx, []string{key})
		if err != nil {
			t.Fatalf("LoadActiveCodeCallSymbolDefinitionFacts(%q) error = %v, want nil", key, err)
		}
		if got := factIDs(loaded); !reflect.DeepEqual(got, wantIDs) {
			t.Errorf("LoadActiveCodeCallSymbolDefinitionFacts(%q) fact ids = %#v, want %#v", key, got, wantIDs)
		}
	}
}

func TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesStaticMemberKeys(t *testing.T) {
	ctx, database := openActiveCodeCallSymbolContentSchema(t)
	now := time.Now().UTC()
	seedLoaderJSProducer(t, ctx, database, "", now)
	store := NewFactStore(SQLDB{DB: database})
	consumerKeys := loaderJSConsumerKeys(t)
	assertLoaderLoads(t, ctx, store, consumerKeys, map[string][]string{
		"package:@acme/log#Logger.create":   {"fact-js-log"},
		"package:@acme/log#default.connect": {"fact-js-log"},
	})

	// A mirror that publishes the same npm package makes the key ambiguous: the
	// loader returns both candidates, and the reducer resolves neither.
	seedLoaderJSProducer(t, ctx, database, "-mirror", now.Add(time.Second))
	assertLoaderLoads(t, ctx, store, consumerKeys, map[string][]string{
		"package:@acme/log#Logger.create": {"fact-js-log", "fact-js-log-mirror"},
	})
}

func TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesPHPInstanceKeys(t *testing.T) {
	ctx, database := openActiveCodeCallSymbolContentSchema(t)
	now := time.Now().UTC()
	const manifest = `{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}}}`
	producer := loadRecordedLoaderFixture(t, "php_instance_producer", map[string]string{
		"composer.json":  manifest,
		"src/Logger.php": "<?php\nnamespace Acme\\Logging;\n\nclass Logger\n{\n    public function info(string $message): void {}\n}\n",
	}, "src/Logger.php")
	consumer := loadRecordedLoaderFixture(t, "php_instance_consumer", map[string]string{
		"composer.json": `{"name": "acme/app", "autoload": {"psr-4": {"App\\": "app/"}}}`,
		"composer.lock": `{"packages": [{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}}}]}`,
		"app/Service.php": "<?php\nnamespace App;\n\nuse Acme\\Logging\\Logger;\n\n" +
			"class Service\n{\n    public function run(): void\n    {\n        $logger = new Logger();\n        $logger->info('x');\n    }\n}\n",
	}, "app/Service.php")
	seedActiveCodeCallSymbolRepositoryScope(t, ctx, database, "scope:php-log", "repository:r_php_log", "generation-php-log", now)
	seedActiveCodeCallSymbolManifest(t, ctx, database, "repository:r_php_log", "composer.json", manifest, "generation-php-log", now)
	seedParsedFileFact(t, ctx, database, "fact-php-logger", "scope:php-log", "generation-php-log", "src/Logger.php", producer, now)
	assertLoaderLoads(t, ctx, NewFactStore(SQLDB{DB: database}), callPackageKeys(consumer), map[string][]string{
		`package:acme/logging#Acme\Logging\Logger->info`: {"fact-php-logger"},
	})
}

func TestReducerContentionGateActiveCodeCallSymbolLoaderResolvesPHPFunctionKeys(t *testing.T) {
	ctx, database := openActiveCodeCallSymbolContentSchema(t)
	now := time.Now().UTC()
	const manifest = `{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}, "files": ["src/functions.php"]}}`
	producer := loadRecordedLoaderFixture(t, "php_function_producer", map[string]string{
		"composer.json":     manifest,
		"src/functions.php": "<?php\nnamespace Acme\\Logging;\n\nfunction format_message(string $message): string { return $message; }\n",
	}, "src/functions.php")
	consumer := loadRecordedLoaderFixture(t, "php_function_consumer", map[string]string{
		"composer.json": `{"name": "acme/app", "autoload": {"psr-4": {"App\\": "app/"}}}`,
		"composer.lock": `{"packages": [{"name": "acme/logging", "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}}}]}`,
		"app/run.php":   "<?php\nnamespace App;\n\nuse function Acme\\Logging\\format_message;\n\nfunction run(): void\n{\n    format_message('y');\n}\n",
	}, "app/run.php")
	seedActiveCodeCallSymbolRepositoryScope(t, ctx, database, "scope:php-log", "repository:r_php_log", "generation-php-log", now)
	seedActiveCodeCallSymbolManifest(t, ctx, database, "repository:r_php_log", "composer.json", manifest, "generation-php-log", now)
	seedParsedFileFact(t, ctx, database, "fact-php-functions", "scope:php-log", "generation-php-log", "src/functions.php", producer, now)
	assertLoaderLoads(t, ctx, NewFactStore(SQLDB{DB: database}), callPackageKeys(consumer), map[string][]string{
		`package:acme/logging#function:Acme\Logging\format_message`: {"fact-php-functions"},
	})
}

// loadRecordedLoaderFixture verifies every source file's sha256 against the
// eshu-collector-git-satellite recorded fixture and returns its parsed_file_data
// for relativePath.
func loadRecordedLoaderFixture(t *testing.T, fixtureName string, files map[string]string, relativePath string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "active_symbol_loader_member_keys.recorded.json"))
	if err != nil {
		t.Fatalf("read recorded fixture: %v", err)
	}
	var bundle struct {
		Fixtures map[string]struct {
			RelativePath   string            `json:"relative_path"`
			SourceSHA256   map[string]string `json:"source_sha256"`
			ParsedFileData map[string]any    `json:"parsed_file_data"`
		} `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatalf("unmarshal recorded fixture: %v", err)
	}
	recorded, ok := bundle.Fixtures[fixtureName]
	if !ok {
		t.Fatalf("recorded fixture missing %q", fixtureName)
	}
	if recorded.RelativePath != relativePath {
		t.Fatalf("fixture %q relative_path = %q, want %q", fixtureName, recorded.RelativePath, relativePath)
	}
	if len(files) != len(recorded.SourceSHA256) {
		t.Fatalf("fixture %q file count = %d, recorded = %d", fixtureName, len(files), len(recorded.SourceSHA256))
	}
	for path, body := range files {
		sum := sha256.Sum256([]byte(body))
		if got, want := hex.EncodeToString(sum[:]), recorded.SourceSHA256[path]; got != want {
			t.Fatalf("fixture %q %s sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite record -tree", fixtureName, path, got, want)
		}
	}
	return recorded.ParsedFileData
}

// callPackageKeys returns the package_export_symbol of every call in payload.
func callPackageKeys(payload map[string]any) []string {
	rawCalls, _ := payload["function_calls"].([]any)
	var keys []string
	for _, entry := range rawCalls {
		call, _ := entry.(map[string]any)
		if key, _ := call["package_export_symbol"].(string); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// seedParsedFileFact stores one active file fact whose parsed_file_data is a
// real parser payload.
func seedParsedFileFact(t *testing.T, ctx context.Context, database db.Executor, factID, scopeID, generationID, relativePath string, parsed map[string]any, observedAt time.Time) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"repo_id":          scopeID,
		"relative_path":    relativePath,
		"parsed_file_data": parsed,
	})
	if err != nil {
		t.Fatalf("marshal payload %q: %v", factID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload
) VALUES ($1, $2, $3, 'file', fact_domain_family('file'), 'file:' || $2 || ':' || $4, 'git', $4, $5, $5, $6::jsonb)`,
		factID, scopeID, generationID, relativePath, observedAt, string(payload)); err != nil {
		t.Fatalf("insert fact %q: %v", factID, err)
	}
}
