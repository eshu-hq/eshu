// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/e2e/corpus"
)

const (
	// DefaultCGOCFlags keeps CGO builds compatible with GCC 15 and tree-sitter
	// C grammars.
	DefaultCGOCFlags = "-O2 -g -std=gnu17"

	// DefaultGitCollectorImage pins the immutable container image for the Git
	// collector satellite on Linux hosts.
	DefaultGitCollectorImage = "ghcr.io/eshu-hq/eshu-collector-git:v0.3.3@sha256:895c9f7eb42cebcde3d5e85f2616fc00edf57dabf0cc6a9687a2409847f1885a"
	// DefaultGitCollectorRepo is the upstream repository for eshu-collector-git.
	DefaultGitCollectorRepo = "https://github.com/eshu-hq/eshu-collector-git.git"
	// DefaultGitCollectorRef pins the Git collector satellite commit when
	// building from source.
	DefaultGitCollectorRef = "4ba3ab8d4fa850cb4298c5cfcbc3bcb50b62b4cb"

	// DefaultAPIRepo is the upstream repository for eshu-api.
	DefaultAPIRepo = "https://github.com/eshu-hq/eshu-api.git"
	// DefaultAPIRef pins the eshu-api commit compatible with the current core
	// Postgres schema migrations for live query verification.
	DefaultAPIRef = "3a0c63ba76116650db8387be2da91a8d65cf14f2"

	// DefaultMCPRepo is the upstream repository for eshu-mcp.
	DefaultMCPRepo = "https://github.com/eshu-hq/eshu-mcp.git"
	// DefaultMCPRef pins the eshu-mcp commit (v0.3.1) used for live MCP checks.
	DefaultMCPRef = "b89c0f9e17b2bc52151d414304a0a9503bf05083"

	// DefaultCLIRepo is the upstream repository for eshu-cli.
	DefaultCLIRepo = "https://github.com/eshu-hq/eshu-cli.git"
	// DefaultCLIRef pins the eshu-cli commit used for live CLI parity checks.
	DefaultCLIRef = "cc53b547bc0daa29974b2f6d331c0ec305c60ee6"
)

// BinaryOptions controls how core and satellite binaries are located or built.
type BinaryOptions struct {
	RepoRoot        string
	WorkDir         string
	SkipSatellites  bool
	LocalSatellites bool
	SatellitesRoot  string
	NoDocker        bool
	Progress        io.Writer

	BootstrapBin    string
	IngesterBin     string
	ReducerBin      string
	GitCollectorBin string
	APIBin          string
	MCPBin          string
	CLIBin          string

	GitCollectorImage string
	GitCollectorRef   string
	APIRef            string
	MCPRef            string
	CLIRef            string
}

// Binaries holds absolute paths to all resolved core and satellite executables.
type Binaries struct {
	Bootstrap       string
	Ingester        string
	Reducer         string
	GitCollector    string
	API             string
	APIRolesDocPath string
	MCP             string
	CLI             string
}

// ResolveBinaries locates pre-built overrides or builds all required core and
// satellite binaries into WorkDir/bin.
func ResolveBinaries(ctx context.Context, opts BinaryOptions) (Binaries, error) {
	if opts.RepoRoot == "" {
		return Binaries{}, errors.New("pipeline: RepoRoot is required")
	}
	if opts.WorkDir == "" {
		return Binaries{}, errors.New("pipeline: WorkDir is required")
	}
	binDir := filepath.Join(opts.WorkDir, "bin")
	if err := os.MkdirAll(binDir, 0o750); err != nil {
		return Binaries{}, fmt.Errorf("pipeline: create bin dir: %w", err)
	}
	satRoot := opts.SatellitesRoot
	if satRoot == "" {
		satRoot = filepath.Dir(opts.RepoRoot)
	}

	var out Binaries
	var err error

	if out.Bootstrap, err = resolveCoreBinary(ctx, opts.RepoRoot, binDir, "bootstrap-index", opts.BootstrapBin, opts.Progress); err != nil {
		return Binaries{}, err
	}
	if out.Ingester, err = resolveCoreBinary(ctx, opts.RepoRoot, binDir, "ingester", opts.IngesterBin, opts.Progress); err != nil {
		return Binaries{}, err
	}
	if out.Reducer, err = resolveCoreBinary(ctx, opts.RepoRoot, binDir, "reducer", opts.ReducerBin, opts.Progress); err != nil {
		return Binaries{}, err
	}

	if out.GitCollector, err = resolveGitCollector(ctx, opts, binDir, satRoot); err != nil {
		return Binaries{}, err
	}

	if opts.SkipSatellites {
		return out, nil
	}

	apiRef := firstNonEmpty(opts.APIRef, os.Getenv("ESHU_API_REF"), DefaultAPIRef)
	if out.API, err = resolveSatelliteBinary(ctx, satelliteSpec{
		name:       "eshu-api",
		flagPath:   opts.APIBin,
		envVar:     "ESHU_API_BIN",
		localDir:   filepath.Join(satRoot, "eshu-api"),
		useLocal:   opts.LocalSatellites,
		repoURL:    DefaultAPIRepo,
		ref:        apiRef,
		pkgPath:    "./cmd/eshu-api",
		outPath:    filepath.Join(binDir, "eshu-api"),
		workDir:    opts.WorkDir,
		cgoEnabled: false,
		progress:   opts.Progress,
	}); err != nil {
		return Binaries{}, err
	}
	for _, candidate := range []string{
		filepath.Join(opts.WorkDir, "src", "eshu-api", "docs", "reference", "postgres-roles.md"),
		filepath.Join(satRoot, "eshu-api", "docs", "reference", "postgres-roles.md"),
	} {
		if _, statErr := os.Stat(candidate); statErr == nil {
			out.APIRolesDocPath = candidate
			break
		}
	}

	mcpRef := firstNonEmpty(opts.MCPRef, os.Getenv("ESHU_MCP_REF"), DefaultMCPRef)
	if out.MCP, err = resolveSatelliteBinary(ctx, satelliteSpec{
		name:       "eshu-mcp",
		flagPath:   opts.MCPBin,
		envVar:     "ESHU_MCP_BIN",
		localDir:   filepath.Join(satRoot, "eshu-mcp"),
		useLocal:   opts.LocalSatellites,
		repoURL:    DefaultMCPRepo,
		ref:        mcpRef,
		pkgPath:    "./cmd/eshu-mcp",
		outPath:    filepath.Join(binDir, "eshu-mcp"),
		workDir:    opts.WorkDir,
		cgoEnabled: false,
		progress:   opts.Progress,
	}); err != nil {
		return Binaries{}, err
	}

	cliRef := firstNonEmpty(opts.CLIRef, os.Getenv("ESHU_CLI_REF"), DefaultCLIRef)
	if out.CLI, err = resolveSatelliteBinary(ctx, satelliteSpec{
		name:       "eshu-cli",
		flagPath:   opts.CLIBin,
		envVar:     "ESHU_CLI_BIN",
		localDir:   filepath.Join(satRoot, "eshu-cli"),
		useLocal:   opts.LocalSatellites,
		repoURL:    DefaultCLIRepo,
		ref:        cliRef,
		pkgPath:    "./cmd/eshu",
		outPath:    filepath.Join(binDir, "eshu"),
		workDir:    opts.WorkDir,
		cgoEnabled: false,
		progress:   opts.Progress,
	}); err != nil {
		return Binaries{}, err
	}

	return out, nil
}

type satelliteSpec struct {
	name       string
	flagPath   string
	envVar     string
	localDir   string
	useLocal   bool
	repoURL    string
	ref        string
	pkgPath    string
	outPath    string
	workDir    string
	cgoEnabled bool
	progress   io.Writer
}

func resolveCoreBinary(ctx context.Context, repoRoot, binDir, cmdName, override string, progress io.Writer) (string, error) {
	if override != "" {
		return verifyExecutable(cmdName, override)
	}
	outPath := filepath.Join(binDir, "eshu-"+cmdName)
	logProgress(progress, "building core binary %s", cmdName)
	if err := goBuild(ctx, filepath.Join(repoRoot, "go"), "./cmd/"+cmdName, outPath, true); err != nil {
		return "", fmt.Errorf("pipeline: build core %s: %w", cmdName, err)
	}
	return outPath, nil
}

func resolveGitCollector(ctx context.Context, opts BinaryOptions, binDir, satRoot string) (string, error) {
	if opts.GitCollectorBin != "" {
		return verifyExecutable("eshu-collector-git-satellite", opts.GitCollectorBin)
	}
	if envPath := strings.TrimSpace(os.Getenv("ESHU_COLLECTOR_GIT_SATELLITE_BINARY")); envPath != "" {
		return verifyExecutable("ESHU_COLLECTOR_GIT_SATELLITE_BINARY", envPath)
	}

	outPath := filepath.Join(binDir, "eshu-collector-git-satellite")
	localDir := filepath.Join(satRoot, "eshu-collector-git")
	if opts.LocalSatellites {
		if info, err := os.Stat(localDir); err == nil && info.IsDir() {
			logProgress(opts.Progress, "building eshu-collector-git-satellite from local checkout %s", localDir)
			if err := goBuild(ctx, localDir, "./cmd/eshu-collector-git-satellite", outPath, true); err != nil {
				return "", fmt.Errorf("pipeline: build local eshu-collector-git-satellite: %w", err)
			}
			return outPath, nil
		}
	}

	// On Linux with Docker enabled, extract the pinned binary from the immutable
	// container image first (matching CI). On non-Linux hosts (e.g. macOS) a
	// Linux ELF container binary cannot execute natively, so build from the
	// pinned upstream commit instead.
	if runtime.GOOS == "linux" && !opts.NoDocker {
		image := firstNonEmpty(opts.GitCollectorImage, os.Getenv("ESHU_COLLECTOR_GIT_IMAGE"), DefaultGitCollectorImage)
		logProgress(opts.Progress, "extracting eshu-collector-git-satellite from %s", image)
		if err := extractBinaryFromImage(ctx, image, "/usr/local/bin/eshu-collector-git-satellite", outPath); err == nil {
			return outPath, nil
		}
	}

	ref := firstNonEmpty(opts.GitCollectorRef, os.Getenv("ESHU_COLLECTOR_GIT_REF"), DefaultGitCollectorRef)
	return resolveSatelliteBinary(ctx, satelliteSpec{
		name:       "eshu-collector-git-satellite",
		repoURL:    DefaultGitCollectorRepo,
		ref:        ref,
		pkgPath:    "./cmd/eshu-collector-git-satellite",
		outPath:    outPath,
		workDir:    opts.WorkDir,
		cgoEnabled: true,
		progress:   opts.Progress,
	})
}

func resolveSatelliteBinary(ctx context.Context, spec satelliteSpec) (string, error) {
	if spec.flagPath != "" {
		return verifyExecutable(spec.name, spec.flagPath)
	}
	if spec.envVar != "" {
		if envPath := strings.TrimSpace(os.Getenv(spec.envVar)); envPath != "" {
			return verifyExecutable(spec.envVar, envPath)
		}
	}
	if spec.useLocal && spec.localDir != "" {
		if info, err := os.Stat(spec.localDir); err == nil && info.IsDir() {
			logProgress(spec.progress, "building %s from local checkout %s", spec.name, spec.localDir)
			if err := goBuild(ctx, spec.localDir, spec.pkgPath, spec.outPath, spec.cgoEnabled); err != nil {
				return "", fmt.Errorf("pipeline: build local %s: %w", spec.name, err)
			}
			return spec.outPath, nil
		}
	}

	srcDir := filepath.Join(spec.workDir, "src", spec.name)
	logProgress(spec.progress, "cloning %s at pinned ref %s", spec.name, spec.ref)
	if err := shallowFetchPinnedRef(ctx, spec.repoURL, spec.ref, srcDir); err != nil {
		return "", fmt.Errorf("pipeline: fetch %s (%s): %w", spec.name, spec.ref, err)
	}
	logProgress(spec.progress, "building %s from pinned ref %s", spec.name, spec.ref)
	if err := goBuild(ctx, srcDir, spec.pkgPath, spec.outPath, spec.cgoEnabled); err != nil {
		return "", fmt.Errorf("pipeline: build %s (%s): %w", spec.name, spec.ref, err)
	}
	return spec.outPath, nil
}

func verifyExecutable(label, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("pipeline: resolve %s path %q: %w", label, path, err)
	}
	// #nosec G703 -- abs is a resolved executable path supplied by CLI/env override for test binaries.
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("pipeline: stat %s binary %q: %w", label, abs, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("pipeline: %s binary %q is a directory", label, abs)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("pipeline: %s binary %q is not executable", label, abs)
	}
	return abs, nil
}

func goBuild(ctx context.Context, modDir, pkgPath, outPath string, cgoEnabled bool) error {
	// #nosec G204 -- fixed go toolchain invocation with program-constructed paths.
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", outPath, pkgPath)
	cmd.Dir = modDir
	env := stripEnvKeys(os.Environ(), "CGO_ENABLED", "CGO_CFLAGS")
	if cgoEnabled {
		env = append(env, "CGO_ENABLED=1", "CGO_CFLAGS="+DefaultCGOCFlags)
	} else {
		env = append(env, "CGO_ENABLED=0")
	}
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build %s in %q: %w (output: %s)", pkgPath, modDir, err, strings.TrimSpace(out.String()))
	}
	return nil
}

func shallowFetchPinnedRef(ctx context.Context, repoURL, ref, destDir string) error {
	if err := os.RemoveAll(destDir); err != nil {
		return fmt.Errorf("pipeline: clean clone dir %q: %w", destDir, err)
	}
	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return fmt.Errorf("pipeline: create clone dir %q: %w", destDir, err)
	}
	steps := [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", repoURL},
		{"fetch", "--depth", "1", "origin", ref},
		{"checkout", "-q", "FETCH_HEAD"},
	}
	for _, args := range steps {
		stepCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		// #nosec G204 -- fixed git binary with program-constructed arguments.
		cmd := exec.CommandContext(stepCtx, "git", append([]string{"-c", "core.attributesFile=/dev/null"}, args...)...)
		cmd.Dir = destDir
		cmd.Env = corpus.SanitizedGitEnv("GIT_TERMINAL_PROMPT=0")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		cancel()
		if err != nil {
			return fmt.Errorf("git %s: %w (output: %s)", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
		}
	}
	return nil
}

func extractBinaryFromImage(ctx context.Context, image, containerPath, hostPath string) error {
	// #nosec G204,G702 -- fixed docker CLI with pinned image reference.
	createCmd := exec.CommandContext(ctx, "docker", "create", image)
	cidBytes, err := createCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker create %s: %w (%s)", image, err, strings.TrimSpace(string(cidBytes)))
	}
	cid := strings.TrimSpace(string(cidBytes))
	defer func() {
		// #nosec G204,G702 -- cleanup of container created above.
		_ = exec.Command("docker", "rm", "-f", cid).Run()
	}()

	// #nosec G204,G702 -- copy extracted binary from container created above.
	cpCmd := exec.CommandContext(ctx, "docker", "cp", cid+":"+containerPath, hostPath)
	if out, err := cpCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker cp %s: %w (%s)", containerPath, err, strings.TrimSpace(string(out)))
	}
	// #nosec G302 -- extracted executable needs execute permission.
	if err := os.Chmod(hostPath, 0o755); err != nil {
		return fmt.Errorf("pipeline: chmod extracted binary %q: %w", hostPath, err)
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func stripEnvKeys(env []string, drop ...string) []string {
	dropSet := make(map[string]struct{}, len(drop))
	for _, k := range drop {
		dropSet[k] = struct{}{}
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if _, remove := dropSet[key]; remove {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func logProgress(w io.Writer, format string, args ...any) {
	if w != nil {
		_, _ = fmt.Fprintf(w, "e2e: "+format+"\n", args...)
	}
}
