// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// BuildOptions selects which host binaries BuildBinaries compiles.
type BuildOptions struct {
	NeedStandardReducer bool
	NeedTeethReducer    bool
	NeedFaultReducer    bool
}

// Binaries holds paths to compiled host service binaries for one conformance run.
type Binaries struct {
	Ingester     string
	Reducer      string
	ReducerTeeth string
	ReducerFault string
}

// FindRepoRoot walks upward from startDir (or the current working directory
// when empty) until it locates the Eshu repository root containing both
// go/go.mod and go/tools/go.mod.
func FindRepoRoot(startDir string) (string, error) {
	dir := strings.TrimSpace(startDir)
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolve working directory: %w", err)
		}
		dir = wd
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path %q: %w", dir, err)
	}
	for {
		goMod := filepath.Join(abs, "go", "go.mod")
		toolsMod := filepath.Join(abs, "go", "tools", "go.mod")
		if fileExists(goMod) && fileExists(toolsMod) {
			return abs, nil
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", fmt.Errorf("repository root (containing go/go.mod and go/tools/go.mod) not found above %q", dir)
		}
		abs = parent
	}
}

// BuildBinaries compiles the requested host service binaries once into binDir.
func BuildBinaries(ctx context.Context, repoRoot, binDir string, opts BuildOptions) (Binaries, error) {
	if err := os.MkdirAll(binDir, 0o750); err != nil {
		return Binaries{}, fmt.Errorf("create binary output dir %q: %w", binDir, err)
	}
	goDir := filepath.Join(repoRoot, "go")

	var bins Binaries
	bins.Ingester = filepath.Join(binDir, "eshu-ingester")
	if err := buildGoBinary(ctx, goDir, "./cmd/ingester", bins.Ingester, ""); err != nil {
		return Binaries{}, fmt.Errorf("build ingester: %w", err)
	}

	if opts.NeedStandardReducer {
		bins.Reducer = filepath.Join(binDir, "eshu-reducer")
		if err := buildGoBinary(ctx, goDir, "./cmd/reducer", bins.Reducer, ""); err != nil {
			return Binaries{}, fmt.Errorf("build reducer: %w", err)
		}
	}
	if opts.NeedTeethReducer {
		bins.ReducerTeeth = filepath.Join(binDir, "eshu-reducer-teeth")
		if err := buildGoBinary(ctx, goDir, "./cmd/reducer", bins.ReducerTeeth, "ifadeterminismteeth"); err != nil {
			return Binaries{}, fmt.Errorf("build determinism-teeth reducer: %w", err)
		}
	}
	if opts.NeedFaultReducer {
		bins.ReducerFault = filepath.Join(binDir, "eshu-reducer-fault")
		if err := buildGoBinary(ctx, goDir, "./cmd/reducer", bins.ReducerFault, "ifafaultinjection"); err != nil {
			return Binaries{}, fmt.Errorf("build fault-injection reducer: %w", err)
		}
	}
	return bins, nil
}

func buildGoBinary(ctx context.Context, moduleDir, pkgPath, outPath, buildTags string) error {
	args := []string{"build"}
	if buildTags != "" {
		args = append(args, "-tags", buildTags)
	}
	args = append(args, "-o", outPath, pkgPath)

	// #nosec G204 -- arguments are internal package paths and output binary paths under a temp directory.
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = moduleDir
	cmd.Env = cgoBuildEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// cgoBuildEnv enables CGO and ensures -std=gnu17 is present in CGO_CFLAGS so
// C dependencies compile cleanly on GCC 15 and recent Apple Clang toolchains.
func cgoBuildEnv() []string {
	const defaultFlags = "-O2 -g -std=gnu17"
	cflags := strings.TrimSpace(os.Getenv("CGO_CFLAGS"))
	switch {
	case cflags == "":
		cflags = defaultFlags
	case !strings.Contains(cflags, "-std="):
		cflags += " -std=gnu17"
	}

	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CGO_ENABLED=") || strings.HasPrefix(kv, "CGO_CFLAGS=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "CGO_ENABLED=1", "CGO_CFLAGS="+cflags)
	return env
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
