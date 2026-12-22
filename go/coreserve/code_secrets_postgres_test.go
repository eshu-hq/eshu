// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const (
	hardcodedSecretsRoute         = "/api/v0/code/security/secrets/investigate"
	hardcodedSecretsEnvelopeMIME  = "application/eshu.envelope+json"
	hardcodedSecretsFailedMessage = "hardcoded secret investigation read failed"
)

// TestCodeHardcodedSecretsLegacyScanConsumerLive mounts the hardcoded-secrets
// investigation route over NewCodeContentReader under the exact
// CodeContentReadGrants role (the v0.8.0 consolidated manifest carrying the
// hardcoded-secret read grants, with no probe extras) and proves the
// legacy-scan branch end to end on live PostgreSQL:
//
//   - content_file_secret_lines_state is set to 'not_built' (the canonical
//     non-ready state checked by secretlines.ReadyWithRowQueryer, which selects
//     the legacy content_files scan whenever state <> 'ready').
//   - One content_files row with a synthetic secret sentinel is seeded under
//     SET LOCAL eshu.secret_lines_derive = 'deferred' so
//     content_file_secret_lines holds zero rows for that repository, making a
//     side-table answer impossible.
//   - POST /api/v0/code/security/secrets/investigate serves HTTP 200 with
//     read_path = "legacy_scan", the redacted finding, and no raw sentinel.
//   - Dropping content_file_secret_lines from the role still serves HTTP 200,
//     proving the legacy path never touches the side table.
//   - Dropping any single column read by the legacy path
//     (content_file_secret_lines_state.{singleton,state} or
//     content_files.{repo_id,relative_path,language,content}) fails the route
//     with HTTP 500 and the fixed error message, and ProbeAdminMutationSchema
//     reports incompatible/privilege_missing on a dropped legacy column.
//   - Writes through the reader pool are refused with SQLSTATE 42501.
//
// It needs a database already bootstrapped by core at the pinned parent commit
// and the disposable opt-in; see openLiveConsumer.
func TestCodeHardcodedSecretsLegacyScanConsumerLive(t *testing.T) {
	c := openLiveConsumer(t)
	grants := coreserve.CodeContentReadGrants()

	setSecretLinesNotBuilt(t, c)
	repo, relPath, sentinel := seedLegacySecretFile(t, c)
	body := fmt.Sprintf(`{"repo_id":%q,"language":"go","limit":5}`, repo)

	role := createGrantRole(c.ctx, t, c.admin, grants)
	pool := boundedRolePool(c.ctx, t, c.cfg, role, c.logger)
	mux := mountCodeHardcodedSecretsLive(t, pool)

	t.Run("exact_manifest_serves_legacy_scan_200", func(t *testing.T) {
		code, resp := postHardcodedSecretsLive(t, mux, body)
		if code != http.StatusOK {
			t.Fatalf("secrets investigate = %d %s; want 200", code, resp)
		}
		assertLegacyScanSecretResponse(t, resp, repo, relPath, sentinel)
	})

	t.Run("without_side_table_grant_still_serves_legacy_scan_200", func(t *testing.T) {
		noSideGrants := withoutGrantRow(t, grants, "content_file_secret_lines")
		noSidePool := boundedRolePool(c.ctx, t, c.cfg, createGrantRole(c.ctx, t, c.admin, noSideGrants), c.logger)
		noSideMux := mountCodeHardcodedSecretsLive(t, noSidePool)
		code, resp := postHardcodedSecretsLive(t, noSideMux, body)
		if code != http.StatusOK {
			t.Fatalf("secrets investigate without content_file_secret_lines grant = %d %s; want 200", code, resp)
		}
		assertLegacyScanSecretResponse(t, resp, repo, relPath, sentinel)
	})

	legacyColumns := []struct {
		table  string
		column string
	}{
		{table: "content_file_secret_lines_state", column: "singleton"},
		{table: "content_file_secret_lines_state", column: "state"},
		{table: "content_files", column: "repo_id"},
		{table: "content_files", column: "relative_path"},
		{table: "content_files", column: "language"},
		{table: "content_files", column: "content"},
	}
	for _, tc := range legacyColumns {
		t.Run("dropped_"+tc.table+"_"+tc.column+"_fails_500", func(t *testing.T) {
			narrow := dropGrantColumn(t, grants, tc.table, tc.column)
			narrowPool := boundedRolePool(c.ctx, t, c.cfg, createGrantRole(c.ctx, t, c.admin, narrow), c.logger)
			narrowMux := mountCodeHardcodedSecretsLive(t, narrowPool)
			code, resp := postHardcodedSecretsLive(t, narrowMux, body)
			if code != http.StatusInternalServerError {
				t.Fatalf("secrets investigate without %s.%s = %d %s; want 500", tc.table, tc.column, code, resp)
			}
			if !strings.Contains(resp, hardcodedSecretsFailedMessage) {
				t.Errorf("secrets investigate without %s.%s body = %s; want %q", tc.table, tc.column, resp, hardcodedSecretsFailedMessage)
			}
			if strings.Contains(resp, sentinel) {
				t.Errorf("secrets investigate error without %s.%s leaked raw sentinel", tc.table, tc.column)
			}
		})
	}

	t.Run("probe_rejects_dropped_legacy_column", func(t *testing.T) {
		requireVerdict(c.ctx, t, c.rolePool(t, grants), grants, coreserve.AdminMutationSchemaCompatible)
		narrow := dropGrantColumn(t, grants, "content_files", "content")
		report := requireVerdict(c.ctx, t, c.rolePool(t, narrow), grants, coreserve.AdminMutationSchemaIncompatible)
		if !hasFinding(report, coreserve.AdminMutationFindingPrivilegeMissing) {
			t.Fatalf("probe without content_files.content findings = %+v; want privilege_missing", report.Findings)
		}
	})

	t.Run("reader_pool_refuses_writes", func(t *testing.T) {
		_, err := pool.ExecContext(c.ctx, `UPDATE content_file_secret_lines_state SET state = 'ready' WHERE singleton = TRUE`)
		requireSQLState(t, err, "42501", "update content_file_secret_lines_state through reader pool")

		_, err = pool.ExecContext(c.ctx, `DELETE FROM content_files WHERE repo_id = $1`, repo)
		requireSQLState(t, err, "42501", "delete content_files through reader pool")
	})
}

func mountCodeHardcodedSecretsLive(t *testing.T, pool *sql.DB) *http.ServeMux {
	t.Helper()
	store := coreserve.NewCodeContentReader(pool, nil)
	if store == nil {
		t.Fatal("NewCodeContentReader(role pool) = nil; want a store")
	}
	mux := http.NewServeMux()
	if err := coreserve.MountCodeHardcodedSecrets(mux, coreserve.CodeHardcodedSecretsDeps{Content: store}); err != nil {
		t.Fatalf("MountCodeHardcodedSecrets: %v", err)
	}
	return mux
}

func postHardcodedSecretsLive(t *testing.T, mux http.Handler, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, hardcodedSecretsRoute, strings.NewReader(body))
	req.Header.Set("Accept", hardcodedSecretsEnvelopeMIME)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// setSecretLinesNotBuilt forces content_file_secret_lines_state to 'not_built'
// so ReadyWithRowQueryer reports false and selects the legacy scan, restoring
// the prior singleton state on cleanup so sibling live tests see the original
// fixture state.
func setSecretLinesNotBuilt(t *testing.T, c *liveConsumer) {
	t.Helper()
	var prevState string
	hadRow := true
	err := c.admin.QueryRowContext(c.ctx,
		`SELECT state FROM content_file_secret_lines_state WHERE singleton = TRUE`,
	).Scan(&prevState)
	if errors.Is(err, sql.ErrNoRows) {
		hadRow = false
	} else if err != nil {
		t.Fatalf("read prior content_file_secret_lines_state: %v", err)
	}

	if _, err := c.admin.ExecContext(c.ctx, `
INSERT INTO content_file_secret_lines_state (singleton, state)
VALUES (TRUE, 'not_built')
ON CONFLICT (singleton) DO UPDATE SET state = 'not_built'`); err != nil {
		t.Fatalf("set content_file_secret_lines_state to not_built: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if hadRow {
			if _, err := c.admin.ExecContext(cleanupCtx,
				`UPDATE content_file_secret_lines_state SET state = $1 WHERE singleton = TRUE`, prevState); err != nil {
				t.Errorf("restore content_file_secret_lines_state=%q: %v", prevState, err)
			}
			return
		}
		if _, err := c.admin.ExecContext(cleanupCtx,
			`DELETE FROM content_file_secret_lines_state WHERE singleton = TRUE`); err != nil {
			t.Errorf("delete seeded content_file_secret_lines_state: %v", err)
		}
	})
}

// seedLegacySecretFile inserts one content_files row with a synthetic password
// literal while migration 138's derivation trigger is deferred for the
// transaction, then asserts zero side-table rows exist for the repository.
func seedLegacySecretFile(t *testing.T, c *liveConsumer) (repo, relPath, sentinel string) {
	t.Helper()
	suffix := randomSuffix(t)
	repo = "repo-secrets-" + suffix
	relPath = "cmd/api/config.go"
	sentinel = "legacy-s3cr3t-" + suffix
	content := "package config\n\nconst db_password = \"" + sentinel + "\"\n"

	tx, err := c.admin.BeginTx(c.ctx, nil)
	if err != nil {
		t.Fatalf("begin seed tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(c.ctx, `SET LOCAL eshu.secret_lines_derive = 'deferred'`); err != nil {
		t.Fatalf("set deferred derivation: %v", err)
	}
	if _, err := tx.ExecContext(c.ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, language, indexed_at)
VALUES ($1, $2, $3, $4, 3, 'go', $5)`,
		repo, relPath, content, "sha256-"+suffix, time.Now().UTC()); err != nil {
		t.Fatalf("seed content_files: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed tx: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := c.admin.ExecContext(cleanupCtx, `DELETE FROM content_files WHERE repo_id = $1`, repo); err != nil {
			t.Errorf("cleanup seeded content_files for %s: %v", repo, err)
		}
	})

	var sideRows int
	if err := c.admin.QueryRowContext(c.ctx,
		`SELECT count(*) FROM content_file_secret_lines WHERE repo_id = $1`, repo,
	).Scan(&sideRows); err != nil {
		t.Fatalf("count side-table rows for %s: %v", repo, err)
	}
	if sideRows != 0 {
		t.Fatalf("content_file_secret_lines rows for %s = %d; want 0 so only legacy scan can serve findings", repo, sideRows)
	}
	return repo, relPath, sentinel
}

type legacySecretEnvelope struct {
	Data struct {
		Count    int `json:"count"`
		Coverage struct {
			ReadPath    string   `json:"read_path"`
			Limitations []string `json:"limitations"`
		} `json:"coverage"`
		Findings []struct {
			RepoID          string `json:"repo_id"`
			RelativePath    string `json:"relative_path"`
			Language        string `json:"language"`
			LineNumber      int    `json:"line_number"`
			FindingKind     string `json:"finding_kind"`
			RedactedExcerpt string `json:"redacted_excerpt"`
			Suppressed      bool   `json:"suppressed"`
		} `json:"findings"`
	} `json:"data"`
	Truth struct {
		Capability string `json:"capability"`
		Reason     string `json:"reason"`
	} `json:"truth"`
}

func assertLegacyScanSecretResponse(t *testing.T, raw, repo, relPath, sentinel string) {
	t.Helper()
	if strings.Contains(raw, sentinel) {
		t.Fatalf("response body leaked raw sentinel")
	}
	var env legacySecretEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("unmarshal response: %v (body=%s)", err, raw)
	}
	if env.Data.Coverage.ReadPath != "legacy_scan" {
		t.Errorf("coverage.read_path = %q; want %q (body=%s)", env.Data.Coverage.ReadPath, "legacy_scan", raw)
	}
	if len(env.Data.Coverage.Limitations) == 0 || !strings.Contains(strings.Join(env.Data.Coverage.Limitations, " "), "content_files") {
		t.Errorf("coverage.limitations = %v; want legacy content_files note", env.Data.Coverage.Limitations)
	}
	if env.Truth.Capability != "security.hardcoded_secrets" {
		t.Errorf("truth.capability = %q; want security.hardcoded_secrets", env.Truth.Capability)
	}
	if !strings.Contains(env.Truth.Reason, "legacy content scan") {
		t.Errorf("truth.reason = %q; want legacy content scan notice", env.Truth.Reason)
	}
	if env.Data.Count != 1 || len(env.Data.Findings) != 1 {
		t.Fatalf("findings count = %d (len=%d); want 1 (body=%s)", env.Data.Count, len(env.Data.Findings), raw)
	}
	f := env.Data.Findings[0]
	if f.RepoID != repo || f.RelativePath != relPath || f.Language != "go" || f.LineNumber != 3 || f.FindingKind != "password_literal" || f.Suppressed {
		t.Errorf("finding = %+v; want repo=%q path=%q lang=go line=3 kind=password_literal suppressed=false", f, repo, relPath)
	}
	if !strings.Contains(f.RedactedExcerpt, "[REDACTED]") {
		t.Errorf("redacted_excerpt = %q; want [REDACTED]", f.RedactedExcerpt)
	}
}
