// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package corpus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	synthgcp "github.com/eshu-hq/eshu/go/tools/internal/synth/gcp"
)

// ErrDigestMismatch indicates that one or more computed corpus digests do not
// match the pinned fixture manifest. Verification always fails closed on this
// error unless UpdateManifest is explicitly enabled.
var ErrDigestMismatch = errors.New("corpus fixture manifest digest mismatch")

// DigestMismatchError carries the structured reason for one manifest
// verification failure while unwrapping to ErrDigestMismatch.
type DigestMismatchError struct {
	Target   string
	Expected string
	Actual   string
}

// Error formats the mismatch clearly for operators and CI logs.
func (e *DigestMismatchError) Error() string {
	return fmt.Sprintf("%s: %s expected=%q actual=%q", ErrDigestMismatch.Error(), e.Target, e.Expected, e.Actual)
}

// Unwrap allows errors.Is(err, ErrDigestMismatch).
func (e *DigestMismatchError) Unwrap() error {
	return ErrDigestMismatch
}

// Manifest is the committed fail-closed digest pin file stored at
// testdata/e2e/fixture-manifest.json.
type Manifest struct {
	SchemaVersion        string                `json:"schema_version"`
	Description          string                `json:"description"`
	SDKFactschemaVersion string                `json:"sdk_factschema_version"`
	GitRepositories      []GitRepoPin          `json:"git_repositories"`
	FixturePackGroups    []FixturePackGroupPin `json:"fixture_pack_groups"`
	SyntheticGCP         SyntheticGCPPin       `json:"synthetic_gcp"`
}

// GitRepoPin pins one curated repository fixture staged into a local Git
// repository for end-to-end indexing.
type GitRepoPin struct {
	Name          string `json:"name"`
	SourceRelPath string `json:"source_rel_path"`
	FileCount     int    `json:"file_count"`
	TreeSHA256    string `json:"tree_sha256"`
	WithSubmodule bool   `json:"with_submodule,omitempty"`
	WithTags      bool   `json:"with_tags,omitempty"`
}

// FixturePackGroupPin pins one producer-verified SDK fixturepack fact group.
type FixturePackGroupPin struct {
	Name      string   `json:"name"`
	ScopeID   string   `json:"scope_id"`
	FactKinds []string `json:"fact_kinds"`
	FactCount int      `json:"fact_count"`
	SHA256    string   `json:"sha256"`
}

// SyntheticGCPPin pins the deterministic seeded GCP cloud corpus generator.
type SyntheticGCPPin struct {
	Seed          uint64 `json:"seed"`
	GitHubOrg     string `json:"github_org"`
	ProjectID     string `json:"project_id"`
	ResourceCount int    `json:"resource_count"`
	ScopeCount    int    `json:"scope_count"`
	FactCount     int    `json:"fact_count"`
	SHA256        string `json:"sha256"`
}

// BuildOptions controls corpus verification, staging, and manifest maintenance.
type BuildOptions struct {
	// RepoRoot is the root directory of the Eshu repository checkout.
	RepoRoot string
	// ManifestPath is the path to fixture-manifest.json.
	ManifestPath string
	// StageDir, when non-empty, receives deterministic local Git checkouts of
	// every curated repository fixture.
	StageDir string
	// UpdateManifest overwrites ManifestPath with freshly computed digests
	// instead of verifying against the committed file. Keep false for normal
	// verification runs.
	UpdateManifest bool
}

// Bundle holds the verified corpus manifest, staged repository directory, and
// pre-built scope generations ready for direct ingestion.
type Bundle struct {
	Manifest      Manifest
	StagedRepoDir string
	RepoHeadSHAs  map[string]string
	Generations   []collector.CollectedGeneration
}

// LoadManifest reads and parses a fixture manifest from path.
func LoadManifest(path string) (Manifest, error) {
	// #nosec G304 -- operator-supplied manifest path.
	raw, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("corpus: read manifest %q: %w", path, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("corpus: parse manifest %q: %w", path, err)
	}
	if m.SchemaVersion == "" {
		return Manifest{}, fmt.Errorf("corpus: manifest %q missing schema_version", path)
	}
	return m, nil
}

// WriteManifest writes m as indented canonical JSON to path.
func WriteManifest(path string, m Manifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("corpus: create manifest dir: %w", err)
	}
	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("corpus: marshal manifest: %w", err)
	}
	encoded = append(encoded, '\n')
	// #nosec G306 -- committed test fixture metadata, non-secret.
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		return fmt.Errorf("corpus: write manifest %q: %w", path, err)
	}
	return nil
}

// VerifyAndBuild builds all three producer-verified corpus sources, checks
// their canonical SHA-256 digests against ManifestPath (failing closed on any
// mismatch unless UpdateManifest is true), and optionally stages local Git
// repositories into StageDir.
func VerifyAndBuild(opts BuildOptions) (*Bundle, error) {
	if opts.RepoRoot == "" {
		return nil, errors.New("corpus: RepoRoot is required")
	}
	if opts.ManifestPath == "" {
		return nil, errors.New("corpus: ManifestPath is required")
	}

	repoPins, err := computeGitRepoPins(opts.RepoRoot, defaultRepoFixtures)
	if err != nil {
		return nil, err
	}

	packGenerations, packPins, err := buildFixturePackGenerations(defaultFixturePackGroups)
	if err != nil {
		return nil, err
	}

	gcpGenerations, gcpPin, err := buildSyntheticGCPGenerations()
	if err != nil {
		return nil, err
	}

	computed := Manifest{
		SchemaVersion:        "1",
		Description:          "Pinned SHA-256 digests for curated end-to-end integration corpus inputs: local Git fixtures, SDK fixturepack payloads, and seeded synthetic GCP cloud data.",
		SDKFactschemaVersion: SDKFactschemaVersion,
		GitRepositories:      repoPins,
		FixturePackGroups:    packPins,
		SyntheticGCP:         gcpPin,
	}

	if opts.UpdateManifest {
		if err := WriteManifest(opts.ManifestPath, computed); err != nil {
			return nil, err
		}
	} else {
		expected, err := LoadManifest(opts.ManifestPath)
		if err != nil {
			return nil, err
		}
		if err := VerifyManifest(expected, computed); err != nil {
			return nil, err
		}
	}

	repoHeadSHAs := make(map[string]string, len(defaultRepoFixtures))
	if opts.StageDir != "" {
		if err := os.MkdirAll(opts.StageDir, 0o750); err != nil {
			return nil, fmt.Errorf("corpus: create stage dir %q: %w", opts.StageDir, err)
		}
		for _, spec := range defaultRepoFixtures {
			dest := filepath.Join(opts.StageDir, spec.Name)
			sha, err := stageGitFixture(opts.RepoRoot, spec, dest)
			if err != nil {
				return nil, fmt.Errorf("corpus: stage git fixture %q: %w", spec.Name, err)
			}
			repoHeadSHAs[spec.Name] = sha
		}
	}

	allGenerations := make([]collector.CollectedGeneration, 0, len(packGenerations)+len(gcpGenerations))
	allGenerations = append(allGenerations, packGenerations...)
	allGenerations = append(allGenerations, gcpGenerations...)

	return &Bundle{
		Manifest:      computed,
		StagedRepoDir: opts.StageDir,
		RepoHeadSHAs:  repoHeadSHAs,
		Generations:   allGenerations,
	}, nil
}

// VerifyManifest compares expected against actual and returns a wrapped
// DigestMismatchError on any version, seed, entry set, or SHA-256 divergence.
func VerifyManifest(expected, actual Manifest) error {
	if expected.SDKFactschemaVersion != actual.SDKFactschemaVersion {
		return &DigestMismatchError{
			Target:   "sdk_factschema_version",
			Expected: expected.SDKFactschemaVersion,
			Actual:   actual.SDKFactschemaVersion,
		}
	}

	if err := verifyGitRepoPins(expected.GitRepositories, actual.GitRepositories); err != nil {
		return err
	}
	if err := verifyFixturePackPins(expected.FixturePackGroups, actual.FixturePackGroups); err != nil {
		return err
	}
	if expected.SyntheticGCP.Seed != actual.SyntheticGCP.Seed {
		return &DigestMismatchError{
			Target:   "synthetic_gcp.seed",
			Expected: fmt.Sprintf("%d", expected.SyntheticGCP.Seed),
			Actual:   fmt.Sprintf("%d", actual.SyntheticGCP.Seed),
		}
	}
	if expected.SyntheticGCP.SHA256 != actual.SyntheticGCP.SHA256 {
		return &DigestMismatchError{
			Target:   "synthetic_gcp.sha256",
			Expected: expected.SyntheticGCP.SHA256,
			Actual:   actual.SyntheticGCP.SHA256,
		}
	}
	return nil
}

func computeGitRepoPins(repoRoot string, specs []repoFixtureSpec) ([]GitRepoPin, error) {
	pins := make([]GitRepoPin, 0, len(specs))
	for _, spec := range specs {
		digest, count, err := hashFixtureTree(repoRoot, spec)
		if err != nil {
			return nil, err
		}
		pins = append(pins, GitRepoPin{
			Name:          spec.Name,
			SourceRelPath: spec.SourceRelPath,
			FileCount:     count,
			TreeSHA256:    digest,
			WithSubmodule: spec.WithSubmodule,
			WithTags:      spec.WithTags,
		})
	}
	sort.Slice(pins, func(i, j int) bool { return pins[i].Name < pins[j].Name })
	return pins, nil
}

func buildSyntheticGCPGenerations() ([]collector.CollectedGeneration, SyntheticGCPPin, error) {
	profile := synthgcp.DefaultDemoOrgProfile()
	generated, err := synthgcp.GenerateDemoOrgCassette(profile)
	if err != nil {
		return nil, SyntheticGCPPin{}, fmt.Errorf("corpus: generate synthetic GCP cassette: %w", err)
	}
	file, err := cassette.ParseAndValidate(generated.Bytes)
	if err != nil {
		return nil, SyntheticGCPPin{}, fmt.Errorf("corpus: parse synthetic GCP cassette: %w", err)
	}

	src := &cassette.Source{File: file}
	ctx := context.Background()
	var generations []collector.CollectedGeneration
	factCount := 0
	for {
		gen, ok, err := src.Next(ctx)
		if err != nil {
			return nil, SyntheticGCPPin{}, fmt.Errorf("corpus: replay synthetic GCP cassette: %w", err)
		}
		if !ok {
			break
		}
		factCount += gen.FactCount()
		generations = append(generations, gen)
	}

	pin := SyntheticGCPPin{
		Seed:          profile.Seed,
		GitHubOrg:     profile.GitHubOrg,
		ProjectID:     profile.ProjectID,
		ResourceCount: profile.ResourceCount,
		ScopeCount:    len(generations),
		FactCount:     factCount,
		SHA256:        sha256Hex(generated.Bytes),
	}
	return generations, pin, nil
}

func verifyGitRepoPins(expected, actual []GitRepoPin) error {
	if len(expected) != len(actual) {
		return &DigestMismatchError{
			Target:   "git_repositories.count",
			Expected: fmt.Sprintf("%d", len(expected)),
			Actual:   fmt.Sprintf("%d", len(actual)),
		}
	}
	expByName := make(map[string]GitRepoPin, len(expected))
	for _, pin := range expected {
		expByName[pin.Name] = pin
	}
	for _, got := range actual {
		want, ok := expByName[got.Name]
		if !ok {
			return &DigestMismatchError{
				Target:   "git_repositories." + got.Name,
				Expected: "<present>",
				Actual:   "<unexpected>",
			}
		}
		if want.TreeSHA256 != got.TreeSHA256 {
			return &DigestMismatchError{
				Target:   "git_repositories." + got.Name + ".tree_sha256",
				Expected: want.TreeSHA256,
				Actual:   got.TreeSHA256,
			}
		}
	}
	return nil
}

func verifyFixturePackPins(expected, actual []FixturePackGroupPin) error {
	if len(expected) != len(actual) {
		return &DigestMismatchError{
			Target:   "fixture_pack_groups.count",
			Expected: fmt.Sprintf("%d", len(expected)),
			Actual:   fmt.Sprintf("%d", len(actual)),
		}
	}
	expByName := make(map[string]FixturePackGroupPin, len(expected))
	for _, pin := range expected {
		expByName[pin.Name] = pin
	}
	for _, got := range actual {
		want, ok := expByName[got.Name]
		if !ok {
			return &DigestMismatchError{
				Target:   "fixture_pack_groups." + got.Name,
				Expected: "<present>",
				Actual:   "<unexpected>",
			}
		}
		if want.SHA256 != got.SHA256 {
			return &DigestMismatchError{
				Target:   "fixture_pack_groups." + got.Name + ".sha256",
				Expected: want.SHA256,
				Actual:   got.SHA256,
			}
		}
	}
	return nil
}
