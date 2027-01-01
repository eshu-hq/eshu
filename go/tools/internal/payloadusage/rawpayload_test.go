// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadusage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRawPayloadConventionFailsOnNewRawRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeRawPayloadFixture(t, dir, "consumer.go", `package fixture

import "github.com/eshu-hq/eshu/go/internal/facts"

func repoID(env facts.Envelope) string {
	repoID, _ := env.Payload["repo_id"].(string)
	return repoID
}
`)

	findings, err := CheckRawPayloadConvention(RawPayloadConfig{
		RepoRoot:      dir,
		Dirs:          []string{dir},
		MaxExemptions: 0,
	})
	if err != nil {
		t.Fatalf("CheckRawPayloadConvention() error = %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %+v", len(findings), findings)
	}
	finding := findings[0]
	if finding.Path != "consumer.go" || finding.Accessor != rawPayloadIndexAccessor || finding.Key != "repo_id" {
		t.Fatalf("finding = %+v, want consumer.go payload_index repo_id", finding)
	}
}

func TestCheckRawPayloadConventionFailsOnAliasedPayloadRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeRawPayloadFixture(t, dir, "consumer.go", `package fixture

import "github.com/eshu-hq/eshu/go/internal/facts"

func repoID(env facts.Envelope) string {
	payload := env.Payload
	repoID, _ := payload["repo_id"].(string)
	return repoID
}
`)

	findings, err := CheckRawPayloadConvention(RawPayloadConfig{
		RepoRoot:      dir,
		Dirs:          []string{dir},
		MaxExemptions: 0,
	})
	if err != nil {
		t.Fatalf("CheckRawPayloadConvention() error = %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %+v", len(findings), findings)
	}
	finding := findings[0]
	if finding.Path != "consumer.go" || finding.Accessor != rawPayloadIndexAccessor || finding.Key != "repo_id" {
		t.Fatalf("finding = %+v, want consumer.go payload_index repo_id", finding)
	}
}

func TestCheckRawPayloadConventionFailsOnPayloadHelperKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeRawPayloadFixture(t, dir, "consumer.go", `package fixture

import "github.com/eshu-hq/eshu/go/internal/facts"

func repoID(env facts.Envelope) string {
	return requireString(env.Payload, "repo_id")
}

func requireString(payload map[string]any, key string) string {
	raw, _ := payload[key].(string)
	return raw
}
`)

	findings, err := CheckRawPayloadConvention(RawPayloadConfig{
		RepoRoot:      dir,
		Dirs:          []string{dir},
		MaxExemptions: 0,
	})
	if err != nil {
		t.Fatalf("CheckRawPayloadConvention() error = %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %+v", len(findings), findings)
	}
	finding := findings[0]
	if finding.Path != "consumer.go" || finding.Accessor != "requireString" || finding.Key != "repo_id" {
		t.Fatalf("finding = %+v, want consumer.go requireString repo_id", finding)
	}
}

func TestCheckRawPayloadConventionAllowsDecodeSeamFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeRawPayloadFixture(t, dir, "factschema_decode_fixture.go", `package fixture

import "github.com/eshu-hq/eshu/go/internal/facts"

func decode(env facts.Envelope) string {
	repoID, _ := env.Payload["repo_id"].(string)
	return repoID
}
`)

	findings, err := CheckRawPayloadConvention(RawPayloadConfig{
		RepoRoot:      dir,
		Dirs:          []string{dir},
		MaxExemptions: 0,
	})
	if err != nil {
		t.Fatalf("CheckRawPayloadConvention() error = %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("len(findings) = %d, want 0: %+v", len(findings), findings)
	}
}

func TestCheckRawPayloadConventionRejectsExemptionGrowth(t *testing.T) {
	t.Parallel()

	_, err := CheckRawPayloadConvention(RawPayloadConfig{
		RepoRoot:      t.TempDir(),
		Dirs:          nil,
		Exemptions:    []RawPayloadExemption{{Path: "consumer.go", Accessor: rawPayloadIndexAccessor, Key: "repo_id"}},
		MaxExemptions: 0,
	})
	if err == nil {
		t.Fatal("CheckRawPayloadConvention() error = nil, want exemption-growth error")
	}
	if !strings.Contains(err.Error(), "exemption list grew") {
		t.Fatalf("error = %v, want exemption-growth wording", err)
	}
}

func TestCheckRawPayloadConventionHonorsExplicitExemption(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeRawPayloadFixture(t, dir, "consumer.go", `package fixture

import "github.com/eshu-hq/eshu/go/internal/facts"

func repoID(env facts.Envelope) string {
	return payloadString(env.Payload, "repo_id")
}
`)

	findings, err := CheckRawPayloadConvention(RawPayloadConfig{
		RepoRoot: dir,
		Dirs:     []string{dir},
		Exemptions: []RawPayloadExemption{
			{Path: "consumer.go", Accessor: "payloadString", Key: "repo_id"},
		},
		MaxExemptions: 1,
	})
	if err != nil {
		t.Fatalf("CheckRawPayloadConvention() error = %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("len(findings) = %d, want 0: %+v", len(findings), findings)
	}
}

func TestGateFailsOnNewRawRead(t *testing.T) {
	t.Parallel()

	reducerDir := writeDecodeSurface(t, fixtureDecodeFile, `package reducer

import "github.com/eshu-hq/eshu/go/internal/facts"

func reduce(env facts.Envelope) string {
	resource, _ := decodeAWSResource(env)
	return resource.ResourceID
}
`)
	relationshipsDir := t.TempDir()
	writeRawPayloadFixture(t, relationshipsDir, "raw_consumer.go", `package relationships

import "github.com/eshu-hq/eshu/go/internal/facts"

func repoID(env facts.Envelope) string {
	repoID, _ := env.Payload["repo_id"].(string)
	return repoID
}
`)

	_, _, err := Gate(Paths{
		RepoRoot:         repoRoot(t),
		ReducerDir:       reducerDir,
		ProjectorDir:     t.TempDir(),
		QueryDir:         t.TempDir(),
		LoaderDir:        t.TempDir(),
		RelationshipsDir: relationshipsDir,
		ReplayDir:        t.TempDir(),
	})
	if err == nil {
		t.Fatal("Gate() error = nil, want raw payload convention failure")
	}
	if !strings.Contains(err.Error(), "raw fact payload") || !strings.Contains(err.Error(), "raw_consumer.go") {
		t.Fatalf("Gate() error = %v, want raw payload finding naming raw_consumer.go", err)
	}
}

func writeRawPayloadFixture(t *testing.T, dir string, name string, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
		t.Fatalf("write raw payload fixture: %v", err)
	}
}

// TestDefaultRawPayloadExemptionsAllPointAtExistingFiles fails when a source
// file moves or is deleted but its exemption stays behind. An exemption for a
// path that no longer exists silently stops covering the read that moved with
// the code, and the scan then reports it as a new violation only on the next
// full-repository run.
func TestDefaultRawPayloadExemptionsAllPointAtExistingFiles(t *testing.T) {
	t.Parallel()

	root := repoRoot(t)
	for _, exemption := range defaultRawPayloadExemptions() {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(exemption.Path))); err != nil {
			t.Errorf("exemption %+v points at a missing file: %v", exemption, err)
		}
	}
}

// TestDefaultRawPayloadConfigCoversTheRepositoryReads runs the production
// ratchet over the real tree. Folding the byte-citation helpers into
// evidence_canonical.go (issue #12641) moved the commit_sha read; the
// exemption must follow it, so the scan finds nothing uncovered.
func TestDefaultRawPayloadConfigCoversTheRepositoryReads(t *testing.T) {
	t.Parallel()

	findings, err := CheckRawPayloadConvention(DefaultRawPayloadConfig(Paths{RepoRoot: repoRoot(t)}))
	if err != nil {
		t.Fatalf("CheckRawPayloadConvention() error = %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("len(findings) = %d, want 0 (every raw read covered by an exemption): %+v", len(findings), findings)
	}
}

// TestDefaultRawPayloadExemptionsFollowTheCommitSHAReadToItsNewFile pins the
// moved exemption: commit_sha is read in evidence_canonical.go, not in the
// evidence_byte_citation.go file it was folded out of.
func TestDefaultRawPayloadExemptionsFollowTheCommitSHAReadToItsNewFile(t *testing.T) {
	t.Parallel()

	const (
		current = "go/internal/relationships/evidence_canonical.go"
		removed = "go/internal/relationships/evidence_byte_citation.go"
	)
	var foundCurrent bool
	for _, exemption := range defaultRawPayloadExemptions() {
		if exemption.Path == removed {
			t.Errorf("exemption %+v still names the removed file %s", exemption, removed)
		}
		if exemption.Path == current && exemption.Key == "commit_sha" && exemption.Accessor == rawPayloadIndexAccessor {
			foundCurrent = true
		}
	}
	if !foundCurrent {
		t.Fatalf("no commit_sha index-accessor exemption for %s", current)
	}
}

func TestDefaultRawPayloadExemptionsPointAtIntentsSubpackage(t *testing.T) {
	t.Parallel()

	var foundStore, foundHistory bool
	for _, exemption := range defaultRawPayloadExemptions() {
		if strings.HasPrefix(exemption.Path, "go/internal/storage/postgres/shared_intents") {
			t.Errorf("exemption %+v still names vacated root file", exemption)
		}
		if exemption.Path == "go/internal/storage/postgres/intents/store.go" && exemption.Key == "acceptance_unit_id" {
			foundStore = true
		}
		if exemption.Path == "go/internal/storage/postgres/intents/history.go" && exemption.Key == "intent_type" {
			foundHistory = true
		}
	}
	if !foundStore || !foundHistory {
		t.Fatalf("missing intents subpackage exemptions: store=%v history=%v", foundStore, foundHistory)
	}
}

func TestDefaultRawPayloadExemptionsPointAtContractRelationshipCatalog(t *testing.T) {
	t.Parallel()

	const (
		current = "go/internal/contract/relationship/catalog.go"
		removed = "go/internal/relationships/catalog.go"
	)
	var count int
	for _, exemption := range defaultRawPayloadExemptions() {
		if exemption.Path == removed {
			t.Errorf("exemption %+v still names the removed shim %s", exemption, removed)
		}
		if exemption.Path == current && exemption.Accessor == "catalogPayloadString" {
			count++
		}
	}
	if count == 0 {
		t.Fatalf("no catalogPayloadString exemptions found for %s", current)
	}
}

func TestDefaultRawPayloadExemptionsPointAtFactsKeysSubpackage(t *testing.T) {
	t.Parallel()

	vacatedStems := []string{
		"alert_reconciliation_keys",
		"package_manifest_consumption_keys",
		"package_registry_identity_keys",
		"relationship_reference_keys",
	}
	wantFiles := map[string]bool{
		"go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go": false,
		"go/internal/storage/postgres/facts/keys/package_manifest_consumption.go":  false,
		"go/internal/storage/postgres/facts/keys/package_registry_identity.go":     false,
		"go/internal/storage/postgres/facts/keys/relationship_reference.go":        false,
	}
	for _, exemption := range defaultRawPayloadExemptions() {
		for _, stem := range vacatedStems {
			if strings.HasPrefix(exemption.Path, "go/internal/storage/postgres/"+stem) {
				t.Errorf("exemption %+v still names vacated root file", exemption)
			}
		}
		if _, ok := wantFiles[exemption.Path]; ok {
			wantFiles[exemption.Path] = true
		}
	}
	for path, found := range wantFiles {
		if !found {
			t.Errorf("missing facts/keys exemption for %s", path)
		}
	}
}

func TestDefaultRawPayloadExemptionsPointAtServiceEvidenceSubpackage(t *testing.T) {
	t.Parallel()

	vacatedStems := []string{
		"incident_routing_evidence_loader",
		"service_vulnerability_advisory_loader",
	}
	wantFiles := map[string]bool{
		"go/internal/storage/postgres/serviceevidence/incident_routing_evidence_loader.go":      false,
		"go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go": false,
	}
	for _, exemption := range defaultRawPayloadExemptions() {
		for _, stem := range vacatedStems {
			if strings.HasPrefix(exemption.Path, "go/internal/storage/postgres/"+stem) {
				t.Errorf("exemption %+v still names vacated root file", exemption)
			}
		}
		if _, ok := wantFiles[exemption.Path]; ok {
			wantFiles[exemption.Path] = true
		}
	}
	for path, found := range wantFiles {
		if !found {
			t.Errorf("missing serviceevidence exemption for %s", path)
		}
	}
}

func TestDefaultRawPayloadExemptionsPointAtFactsStoreSubpackage(t *testing.T) {
	t.Parallel()

	vacatedStem := "active_code_call_symbol_legs"
	wantPath := "go/internal/storage/postgres/facts/store/active_code_call_symbol_legs.go"
	found := 0
	for _, exemption := range defaultRawPayloadExemptions() {
		if strings.HasPrefix(exemption.Path, "go/internal/storage/postgres/"+vacatedStem) {
			t.Errorf("exemption %+v still names vacated root file", exemption)
		}
		if exemption.Path == wantPath {
			found++
		}
	}
	if found != 2 {
		t.Errorf("facts/store active_code_call_symbol_legs.go exemptions = %d, want 2", found)
	}
}
