// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/collector/githost/preparse"
	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	discoveryIgnoredPathGlobsEnv   = "ESHU_DISCOVERY_IGNORED_PATH_GLOBS"
	discoveryPreservedPathGlobsEnv = "ESHU_DISCOVERY_PRESERVED_PATH_GLOBS"
	scipArtifactPathsEnv           = "ESHU_SCIP_ARTIFACT_PATHS"
	goTypesEnabledEnv              = "ESHU_GO_TYPES_ENABLED"
	defaultSnapshotSCIPWorkers     = 4
	hostContentVersionPrefix       = "git-satellite-host."
)

// scipIndexerBinaries maps SCIP language names to their indexer binary names
// without importing internal/parser/scip.
var scipIndexerBinaries = map[string]string{
	"python":     "scip-python",
	"typescript": "scip-typescript",
	"javascript": "scip-typescript",
	"go":         "scip-go",
	"rust":       "rust-analyzer",
	"java":       "scip-java",
	"cpp":        "scip-clang",
	"c":          "scip-clang",
}

var generationContentVersion = sync.OnceValue(func() string {
	registry := facts.SupportedSchemaVersions()
	kinds := make([]string, 0, len(registry))
	for kind := range registry {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	h := sha256.New()
	for _, kind := range kinds {
		_, _ = fmt.Fprintf(h, "%s=%s\n", kind, registry[kind])
	}
	return fmt.Sprintf("%spolicy=%s;schema=%x",
		hostContentVersionPrefix,
		contentpolicy.DefaultContentStorePathPatternDigest[:16],
		h.Sum(nil)[:8],
	)
})

// GenerationContentVersion returns the deterministic pure-Go content version
// folded into host-side pre-parse identities.
func GenerationContentVersion() string {
	return generationContentVersion()
}

// LoadDiscoveryOptionsFromEnv parses operator-supplied discovery path-glob
// overlays.
func LoadDiscoveryOptionsFromEnv(getenv func(string) string) (DiscoveryOptions, error) {
	if getenv == nil {
		return DiscoveryOptions{}, nil
	}
	ignored, err := parseDiscoveryIgnoredPathGlobs(getenv(discoveryIgnoredPathGlobsEnv))
	if err != nil {
		return DiscoveryOptions{}, err
	}
	preserved := parseDiscoveryPathGlobList(getenv(discoveryPreservedPathGlobsEnv))
	return DiscoveryOptions{
		IgnoredPathGlobs:   ignored,
		PreservedPathGlobs: preserved,
	}, nil
}

func parseDiscoveryIgnoredPathGlobs(raw string) ([]PathGlobRule, error) {
	entries := parseDiscoveryPathGlobList(raw)
	rules := make([]PathGlobRule, 0, len(entries))
	for _, entry := range entries {
		pattern, reason, _ := strings.Cut(entry, "=")
		pattern = strings.TrimSpace(pattern)
		reason = strings.TrimSpace(reason)
		if pattern == "" {
			return nil, fmt.Errorf("%s contains an ignored glob with empty pattern", discoveryIgnoredPathGlobsEnv)
		}
		if reason == "" {
			reason = "env-ignore"
		}
		rules = append(rules, PathGlobRule{Pattern: pattern, Reason: reason})
	}
	return rules, nil
}

func parseDiscoveryPathGlobList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n'
	})
	values := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		values = append(values, field)
	}
	return values
}

// LoadSnapshotSCIPConfig parses the SCIP environment contract for the Git host.
func LoadSnapshotSCIPConfig(getenv func(string) string) SnapshotSCIPConfig {
	languages := defaultSnapshotSCIPLanguages()
	if getenv != nil {
		if raw := strings.TrimSpace(getenv("SCIP_LANGUAGES")); raw != "" {
			languages = languages[:0]
			for _, item := range strings.Split(raw, ",") {
				item = strings.TrimSpace(strings.ToLower(item))
				if item != "" {
					languages = append(languages, item)
				}
			}
		}
		return SnapshotSCIPConfig{
			Enabled:       scipEnabledFromEnv(getenv("SCIP_INDEXER")),
			Languages:     languages,
			Workers:       scipWorkersFromEnv(getenv("SCIP_WORKERS")),
			ArtifactPaths: parseDiscoveryPathGlobList(getenv(scipArtifactPathsEnv)),
		}
	}
	return SnapshotSCIPConfig{
		Languages: languages,
		Workers:   defaultSnapshotSCIPWorkers,
	}
}

// LoadGoTypesEnabledFromEnv parses the tri-state ESHU_GO_TYPES_ENABLED env var.
// Absent or blank returns nil so the satellite default (enabled) applies;
// explicit false disables the pure-Go go/types pass.
func LoadGoTypesEnabledFromEnv(getenv func(string) string) *bool {
	if getenv == nil {
		return nil
	}
	raw := strings.ToLower(strings.TrimSpace(getenv(goTypesEnabledEnv)))
	switch raw {
	case "1", "true", "yes", "on":
		v := true
		return &v
	case "0", "false", "no", "off":
		v := false
		return &v
	default:
		return nil
	}
}

func defaultSnapshotSCIPLanguages() []string {
	return []string{"python", "typescript", "javascript", "go", "rust", "java", "cpp", "c"}
}

func scipEnabledFromEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func scipWorkersFromEnv(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultSnapshotSCIPWorkers
	}
	workers, err := strconv.Atoi(raw)
	if err != nil || workers < 1 {
		return defaultSnapshotSCIPWorkers
	}
	return workers
}

// LoadEmitDataflowGate parses the affirmative-only ESHU_EMIT_DATAFLOW contract.
func LoadEmitDataflowGate(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv("ESHU_EMIT_DATAFLOW"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// PreparseConfigFor builds the pre-parse configuration from the satellite
// options and RepoSyncConfig so host skip decisions and stamped identities
// stay locked to the exact collection configuration.
func PreparseConfigFor(
	opts SatelliteOptions,
	sync RepoSyncConfig,
	lookPath func(string) (string, error),
	readFile func(string) ([]byte, error),
) preparse.Config {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if readFile == nil {
		readFile = os.ReadFile
	}
	config := preparse.Config{
		EmitDataflow:       opts.EmitDataflow,
		SCIPEnabled:        opts.SCIP.Enabled,
		SCIPArtifactPaths:  append([]string(nil), opts.SCIP.ArtifactPaths...),
		GoTypesDisabled:    opts.GoTypesEnabled != nil && !*opts.GoTypesEnabled,
		DependencyMode:     sync.DependencyMode,
		DependencyName:     sync.DependencyName,
		DependencyLanguage: sync.DependencyLanguage,
		GitlabHost:         effectiveGitlabHost(sync),
	}
	for _, artifactPath := range opts.SCIP.ArtifactPaths {
		trimmed := strings.TrimSpace(artifactPath)
		if trimmed == "" {
			continue
		}
		if content, err := readFile(trimmed); err == nil {
			config.SCIPArtifactDigests = append(config.SCIPArtifactDigests, fmt.Sprintf("%s|%x|false", trimmed, sha256.Sum256(content)))
		} else {
			config.SCIPArtifactDigests = append(config.SCIPArtifactDigests, fmt.Sprintf("%s||true", trimmed))
		}
	}
	for _, rule := range opts.DiscoveryOptions.IgnoredPathGlobs {
		config.IgnoredPathGlobs = append(config.IgnoredPathGlobs, rule.Pattern+"="+rule.Reason)
	}
	config.PreservedPathGlobs = append(config.PreservedPathGlobs, opts.DiscoveryOptions.PreservedPathGlobs...)
	if !opts.SCIP.Enabled {
		return config
	}
	config.SCIPLanguages = append(config.SCIPLanguages, opts.SCIP.Languages...)
	for _, language := range opts.SCIP.Languages {
		binary, ok := scipIndexerBinaries[strings.ToLower(strings.TrimSpace(language))]
		if !ok {
			continue
		}
		binaryResult := preparse.BinaryStat{Language: language, Missing: true}
		if path, err := lookPath(binary); err == nil {
			if content, err := readFile(path); err == nil {
				binaryResult = preparse.BinaryStat{
					Language: language,
					Digest:   fmt.Sprintf("%x", sha256.Sum256(content)),
				}
			}
		}
		config.SCIPBinaries = append(config.SCIPBinaries, binaryResult)
	}
	return config
}
