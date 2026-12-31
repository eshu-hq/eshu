// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// readCapped reads at most limit bytes and fails when the file is larger, so
// the size is bounded BEFORE any YAML decode allocates.
func readCapped(r io.Reader, limit int64, what string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", what, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrManifest, what, limit)
	}
	return data, nil
}

// compileManifest decodes every entry's pack through read and compiles it.
func compileManifest(m Manifest, src Source, read func(name string) ([]byte, error)) ([]CompiledPack, error) {
	out := make([]CompiledPack, 0, len(m.Packs))
	domains := map[string]string{}
	for _, e := range m.Packs {
		if !fs.ValidPath(e.File) || e.File == "." {
			return nil, fmt.Errorf("%w: pack file %q must be a clean relative path inside the pack directory", ErrManifest, e.File)
		}
		data, err := read(e.File)
		if err != nil {
			return nil, fmt.Errorf("%w: pack %q: %w", ErrManifest, e.File, err)
		}
		p, err := pack.Decode(data)
		if err != nil {
			return nil, fmt.Errorf("pack %q: %w", e.File, err)
		}
		cp, err := Compile(p, e, src)
		if err != nil {
			return nil, fmt.Errorf("pack %q: %w", e.File, err)
		}
		if prev, dup := domains[e.Domain]; dup {
			return nil, fmt.Errorf("%w: domain %q is declared by both %q and %q", ErrManifest, e.Domain, prev, e.File)
		}
		domains[e.Domain] = e.File
		out = append(out, cp)
	}
	return out, nil
}

// LoadEmbedded compiles the first-party packs listed in the manifest at the
// root of fsys (the //go:embed bundle). A bundle with no manifest holds no
// packs and loads as empty.
func LoadEmbedded(fsys fs.FS) ([]CompiledPack, error) {
	f, err := fsys.Open(ManifestFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: open embedded manifest: %w", ErrManifest, err)
	}
	defer func() { _ = f.Close() }()
	data, err := readCapped(f, MaxManifestBytes, "embedded manifest")
	if err != nil {
		return nil, err
	}
	m, err := DecodeManifest(data)
	if err != nil {
		return nil, err
	}
	return compileManifest(m, SourceEmbedded, func(name string) ([]byte, error) {
		pf, err := fsys.Open(path.Clean(name))
		if err != nil {
			return nil, err
		}
		defer func() { _ = pf.Close() }()
		return readCapped(pf, MaxPackFileBytes, name)
	})
}

// LoadExternal compiles the operator's opt-in pack directory. It fails closed:
// every pack needs a digest pin that matches its canonical digest, and the
// schema, grant, and registry checks of Compile all apply. Files are opened
// through an os.Root, so a path outside the directory or a symlink that leaves
// it is refused by the kernel-level traversal check; a non-regular file (a
// symlink, device, or pipe) is refused too. Sizes are capped before decode.
func LoadExternal(dir string) ([]CompiledPack, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: open external pack directory: %w", ErrManifest, err)
	}
	defer func() { _ = root.Close() }()
	read := func(name string, limit int64) ([]byte, error) {
		info, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", name)
		}
		f, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		return readCapped(f, limit, name)
	}
	data, err := read(ManifestFileName, MaxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: external manifest: %w", ErrManifest, err)
	}
	m, err := DecodeManifest(data)
	if err != nil {
		return nil, err
	}
	return compileManifest(m, SourceExternal, func(name string) ([]byte, error) { return read(name, MaxPackFileBytes) })
}
