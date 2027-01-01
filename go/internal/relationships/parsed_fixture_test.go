// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	recordedParserVersion = "0.5.0"
	recordedParserCommit  = "d8dc9f4c"
	recordedRepoRoot      = "{{REPO_ROOT}}"
)

type recordedParserFixture struct {
	SchemaVersion       string         `json:"schema_version"`
	Language            string         `json:"language"`
	SourceFile          string         `json:"source_file"`
	SourceSHA256        string         `json:"source_sha256"`
	ParserVersion       string         `json:"parser_version"`
	ParserCommit        string         `json:"parser_commit"`
	SatelliteVersion    string         `json:"satellite_version"`
	ContentPolicyDigest string         `json:"content_policy_digest"`
	PayloadSHA256       string         `json:"payload_sha256"`
	Payload             map[string]any `json:"payload"`
}

func parsedFixtureKey(filePath, content string) string {
	sum := sha256.Sum256([]byte(filePath + "\n" + content))
	return hex.EncodeToString(sum[:])[:16]
}

func parsedFixturePath(filePath, content string) string {
	return filepath.Join("testdata", "recorded", "parsed_"+parsedFixtureKey(filePath, content)+".fixture.json")
}

func mustLoadParsedFileData(t testing.TB, filePath, content string) map[string]any {
	t.Helper()
	fixturePath := parsedFixturePath(filePath, content)
	payload, err := loadRecordedParserPayload(fixturePath, filePath, content, true)
	if err != nil {
		t.Fatalf("recorded parser fixture miss for %s: %v", filePath, err)
	}
	return payload
}

func loadRecordedParserPayload(fixturePath, filePath, content string, pathContentSHA bool) (map[string]any, error) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		return nil, err
	}
	var fixture recordedParserFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return nil, err
	}
	sumInput := []byte(content)
	if pathContentSHA {
		sumInput = []byte(filePath + "\n" + content)
	}
	sum := sha256.Sum256(sumInput)
	gotSHA := hex.EncodeToString(sum[:])
	if fixture.SourceSHA256 != gotSHA {
		return nil, errFixtureDrift{path: fixturePath, got: gotSHA, want: fixture.SourceSHA256}
	}
	if strings.TrimSpace(fixture.ParserVersion) == "" && strings.TrimSpace(fixture.SatelliteVersion) == "" {
		return nil, errFixtureMissingProvenance{path: fixturePath}
	}
	if fixture.Payload == nil {
		return nil, errFixtureNilPayload{path: fixturePath}
	}
	rehydrateRecordedRepoRoot(fixture.Payload, recordedRepoRoot)
	return fixture.Payload, nil
}

type errFixtureDrift struct {
	path, got, want string
}

func (e errFixtureDrift) Error() string {
	return "fixture " + e.path + " drifted from source: got " + e.got + " want " + e.want
}

type errFixtureMissingProvenance struct{ path string }

func (e errFixtureMissingProvenance) Error() string {
	return "fixture " + e.path + " missing parser_version/satellite_version provenance"
}

type errFixtureNilPayload struct{ path string }

func (e errFixtureNilPayload) Error() string {
	return "fixture " + e.path + " has nil payload"
}

func rehydrateRecordedRepoRoot(value any, repoRoot string) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if text, ok := child.(string); ok {
				typed[key] = strings.ReplaceAll(text, "{{REPO_ROOT}}", repoRoot)
				continue
			}
			rehydrateRecordedRepoRoot(child, repoRoot)
		}
	case []any:
		for i, child := range typed {
			if text, ok := child.(string); ok {
				typed[i] = strings.ReplaceAll(text, "{{REPO_ROOT}}", repoRoot)
				continue
			}
			rehydrateRecordedRepoRoot(child, repoRoot)
		}
	}
}

func envelopeContentIdentityForTest(envelope facts.Envelope) (string, string) {
	_, filePath, content := envelopeContentIdentity(envelope)
	return filePath, content
}

func attachRecordedParsedFileData(t testing.TB, envelopes []facts.Envelope) []facts.Envelope {
	t.Helper()
	out := make([]facts.Envelope, len(envelopes))
	copy(out, envelopes)
	for i := range out {
		if out[i].IsTombstone {
			continue
		}
		if len(envelopeParsedFileData(out[i])) > 0 {
			continue
		}
		filePath, content := envelopeContentIdentityForTest(out[i])
		if strings.TrimSpace(filePath) == "" || strings.TrimSpace(content) == "" {
			continue
		}
		payload := clonePayloadForTest(out[i].Payload)
		payload["parsed_file_data"] = mustLoadParsedFileData(t, filePath, content)
		out[i].Payload = payload
		if strings.TrimSpace(out[i].FactKind) == "" {
			out[i].FactKind = "file"
		}
	}
	return out
}

func clonePayloadForTest(payload map[string]any) map[string]any {
	if payload == nil {
		return map[string]any{}
	}
	cloned := make(map[string]any, len(payload)+1)
	for key, value := range payload {
		cloned[key] = value
	}
	return cloned
}

func discoverEvidence(t testing.TB, envelopes []facts.Envelope, catalog []CatalogEntry) []EvidenceFact {
	t.Helper()
	return DiscoverEvidence(attachRecordedParsedFileData(t, envelopes), catalog)
}

func discoverEvidenceWithStats(t testing.TB, envelopes []facts.Envelope, catalog []CatalogEntry) ([]EvidenceFact, DiscoveryStats) {
	t.Helper()
	return DiscoverEvidenceWithStats(attachRecordedParsedFileData(t, envelopes), catalog)
}

func resolveArgoCDGeneratorConfigRepos(t testing.TB, envelopes []facts.Envelope, catalog []CatalogEntry) []ArgoCDGeneratorConfigRef {
	t.Helper()
	return ResolveArgoCDGeneratorConfigRepos(attachRecordedParsedFileData(t, envelopes), catalog)
}
