// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
)

func payloadInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		n, err := strconv.Atoi(typed.String())
		return n, err == nil
	default:
		return 0, false
	}
}

func TestSatelliteDeduplicatesRepeatedClaimsAndManifestEntities(t *testing.T) {
	t.Parallel()

	t.Run("stream_validator_rejects_conflicting_duplicate_keys", func(t *testing.T) {
		t.Parallel()

		contract := DefaultContract()
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		sdkReq, err := buildSDKRequest(context.Background(), sampleRequest(), contract, now)
		if err != nil {
			t.Fatalf("buildSDKRequest() error = %v", err)
		}
		sv, err := sdkcollector.NewValidator(contract).NewStreamValidator(sdkReq.Claim)
		if err != nil {
			t.Fatalf("NewStreamValidator() error = %v", err)
		}
		src := sdkcollector.SourceRef{
			SourceSystem: sdkReq.Claim.SourceSystem,
			ScopeID:      sdkReq.Claim.Scope.ID,
			GenerationID: sdkReq.Claim.GenerationID,
			URI:          "https://github.com/acme/demo-repo",
			RecordID:     "doc-1",
		}

		firstClaim := sdkcollector.Fact{
			Kind:             "documentation_claim_candidate",
			SchemaVersion:    "1.0.0",
			StableKey:        "claim-dup-1",
			SourceConfidence: sdkcollector.SourceConfidenceDerived,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"claim_text":      "ESHU_API_URL",
				"source_metadata": map[string]any{"claim_line": "2"},
			},
		}
		firstClaim.SourceRef.FactKey = firstClaim.StableKey
		if err := sv.ValidateFact(firstClaim); err != nil {
			t.Fatalf("first ValidateFact(claim) error = %v", err)
		}
		secondClaim := firstClaim
		secondClaim.Payload = map[string]any{
			"claim_text":      "ESHU_API_URL",
			"source_metadata": map[string]any{"claim_line": "4"},
		}
		if err := sv.ValidateFact(secondClaim); !errors.Is(err, sdkcollector.ErrInvalidFact) {
			t.Fatalf("conflicting duplicate claim ValidateFact() error = %v, want ErrInvalidFact", err)
		}

		firstEntity := sdkcollector.Fact{
			Kind:             "content_entity",
			SchemaVersion:    "1.0.0",
			StableKey:        "content_entity:content-entity:e_dup1",
			SourceConfidence: sdkcollector.SourceConfidenceObserved,
			ObservedAt:       now,
			SourceRef:        src,
			Payload: map[string]any{
				"entity_name": "requests",
				"start_line":  2,
				"end_line":    2,
			},
		}
		firstEntity.SourceRef.FactKey = firstEntity.StableKey
		if err := sv.ValidateFact(firstEntity); err != nil {
			t.Fatalf("first ValidateFact(content_entity) error = %v", err)
		}
		secondEntity := firstEntity
		secondEntity.Payload = map[string]any{
			"entity_name": "requests",
			"start_line":  5,
			"end_line":    5,
		}
		if err := sv.ValidateFact(secondEntity); !errors.Is(err, sdkcollector.ErrInvalidFact) {
			t.Fatalf("conflicting duplicate content_entity ValidateFact() error = %v, want ErrInvalidFact", err)
		}
	})

	t.Run("live_satellite_v021_deduplicates_duplicate_inputs", func(t *testing.T) {
		t.Parallel()

		bin := strings.TrimSpace(os.Getenv(BinaryEnv))
		if bin == "" {
			t.Skipf("set %s to run live satellite deduplication verification", BinaryEnv)
		}

		repoDir := t.TempDir()
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = repoDir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		runGit("init", "-b", "main")
		readme := "# Setup\nSet ESHU_API_URL before starting demo-repo.\nMore context.\nSet ESHU_API_URL again for retries.\n"
		reqs := "# deps\nrequests==2.32.0\n# dup\n\nrequests==2.32.0\n"
		if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte(readme), 0o600); err != nil {
			t.Fatalf("write README.md: %v", err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "requirements.txt"), []byte(reqs), 0o600); err != nil {
			t.Fatalf("write requirements.txt: %v", err)
		}
		runGit("add", ".")
		runGit("commit", "-m", "init duplicate claim and manifest fixtures")

		req := sampleRequest()
		req.RepoPath = repoDir
		req.RemoteURL = "https://github.com/acme/demo-repo.git"
		req.DisplayName = "demo-repo"

		gen, err := (Client{BinaryPath: bin}).StreamRepository(context.Background(), req)
		if err != nil {
			t.Fatalf("live StreamRepository() error = %v", err)
		}

		seenKeys := make(map[string]struct{})
		var claimLines []string
		var requestStartLines []int
		for env := range gen.Facts {
			key := env.FactKind + "\x00" + env.StableFactKey
			if _, dup := seenKeys[key]; dup {
				t.Errorf("duplicate streamed fact key %q (%s)", env.StableFactKey, env.FactKind)
			}
			seenKeys[key] = struct{}{}

			switch env.FactKind {
			case "documentation_claim_candidate":
				if env.Payload["claim_text"] == "ESHU_API_URL" {
					if meta, ok := env.Payload["source_metadata"].(map[string]any); ok {
						if line, ok := meta["claim_line"].(string); ok {
							claimLines = append(claimLines, line)
						}
					}
				}
			case "content_entity":
				if env.Payload["entity_name"] == "requests" {
					if line, ok := payloadInt(env.Payload["start_line"]); ok {
						requestStartLines = append(requestStartLines, line)
					}
				}
			}
		}
		if err := gen.FactStreamErr(); err != nil {
			t.Fatalf("live FactStreamErr() = %v, want nil (v0.2.1 deduplication)", err)
		}
		if len(claimLines) != 1 || claimLines[0] != "1" {
			t.Fatalf("ESHU_API_URL claim_lines = %v, want [\"1\"] (first section-body occurrence wins)", claimLines)
		}
		if len(requestStartLines) != 1 || requestStartLines[0] != 2 {
			t.Fatalf("requests content_entity start_lines = %v, want [2] (first occurrence wins)", requestStartLines)
		}
	})
}
