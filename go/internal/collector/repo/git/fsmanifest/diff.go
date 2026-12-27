// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fsmanifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
)

// ObservedFile describes one included regular file observed during a walk.
type ObservedFile struct {
	AbsPath       string
	Size          int64
	MtimeUnixNano int64
}

// DiffOptions configures one stat-first manifest diff pass.
type DiffOptions struct {
	FilesystemRoot   string
	FilesystemDirect bool
	RepoID           string
	SourceRoot       string
	IgnoreDigest     string
	ForceFull        bool
	FallbackReason   string
	HashFile         func(relPath, absPath string) (string, error)
}

// DiffResult summarizes the outcome of diffing observed files against a prior manifest.
type DiffResult struct {
	Manifest        RepoManifest
	ChangedRelPaths []string
	DeletedRelPaths []string
	FallbackToFull  bool
	FallbackReason  string
	MtimeRefreshed  bool
	HashedCount     int
}

// ComputeIgnoreDigest hashes the sorted (relative path, file bytes) pairs of
// all ignore-control files (.gitignore, .eshuignore) governing a repository.
func ComputeIgnoreDigest(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(files[k])
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// HashFileSHA256 computes the lowercase hex SHA-256 digest of the file at absPath.
func HashFileSHA256(absPath string) (string, error) {
	file, err := os.Open(absPath) // #nosec G304 -- internal repository file hash
	if err != nil {
		return "", fmt.Errorf("open %q for sha256: %w", absPath, err)
	}
	defer func() { _ = file.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", fmt.Errorf("hash %q: %w", absPath, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// DiffObservedFiles performs a stat-first diff of observed files against prior.
// Matching (size, mtime_unix_nano) entries reuse the prior SHA-256 without
// reading the file. Mismatched stat entries are hashed; an identical SHA-256
// records an mtime-only refresh without marking the file changed.
func DiffObservedFiles(
	prior *RepoManifest,
	observed map[string]ObservedFile,
	opts DiffOptions,
) (DiffResult, error) {
	hashFn := opts.HashFile
	if hashFn == nil {
		hashFn = func(_ string, absPath string) (string, error) {
			return HashFileSHA256(absPath)
		}
	}

	canonicalFSRoot := cleanPath(opts.FilesystemRoot)
	canonicalSourceRoot := cleanPath(opts.SourceRoot)

	fallbackToFull := opts.ForceFull
	fallbackReason := opts.FallbackReason
	if !fallbackToFull {
		switch {
		case prior == nil:
			fallbackToFull = true
			fallbackReason = "manifest_missing"
		case prior.Version != SchemaVersion:
			fallbackToFull = true
			fallbackReason = "manifest_version_mismatch"
		case prior.FilesystemRoot != canonicalFSRoot ||
			prior.FilesystemDirect != opts.FilesystemDirect ||
			prior.SourceRoot != canonicalSourceRoot:
			fallbackToFull = true
			fallbackReason = "manifest_scope_mismatch"
		case prior.IgnoreDigest != opts.IgnoreDigest:
			fallbackToFull = true
			fallbackReason = "ignore_rules_changed"
		}
	}

	relPaths := make([]string, 0, len(observed))
	for rel := range observed {
		relPaths = append(relPaths, rel)
	}
	sort.Strings(relPaths)

	nextFiles := make(map[string]FileEntry, len(observed))
	var changed []string
	var deleted []string
	mtimeRefreshed := false
	hashedCount := 0

	for _, rel := range relPaths {
		obs := observed[rel]
		if !fallbackToFull && prior != nil {
			if prev, ok := prior.Files[rel]; ok &&
				prev.Size == obs.Size &&
				prev.MtimeUnixNano == obs.MtimeUnixNano &&
				prev.SHA256 != "" {
				nextFiles[rel] = prev
				continue
			}
		}

		digest, err := hashFn(rel, obs.AbsPath)
		if err != nil {
			if !fallbackToFull {
				fallbackToFull = true
				fallbackReason = "hash_read_error"
				changed = nil
				mtimeRefreshed = false
			}
			continue
		}
		hashedCount++
		entry := FileEntry{
			Size:          obs.Size,
			MtimeUnixNano: obs.MtimeUnixNano,
			SHA256:        digest,
		}
		nextFiles[rel] = entry

		if !fallbackToFull && prior != nil {
			if prev, ok := prior.Files[rel]; ok && prev.SHA256 == digest {
				mtimeRefreshed = true
				continue
			}
			changed = append(changed, rel)
		}
	}

	if !fallbackToFull && prior != nil {
		for rel := range prior.Files {
			if _, ok := nextFiles[rel]; !ok {
				deleted = append(deleted, rel)
			}
		}
		sort.Strings(deleted)

		touched := len(changed) + len(deleted)
		if len(prior.Files) > 0 && float64(touched) >= FallbackTouchRatio*float64(len(prior.Files)) {
			fallbackToFull = true
			fallbackReason = "delta_exceeds_base_half"
			changed = nil
			deleted = nil
		}
	}

	manifest := RepoManifest{
		Version:          SchemaVersion,
		FilesystemRoot:   canonicalFSRoot,
		FilesystemDirect: opts.FilesystemDirect,
		RepoID:           opts.RepoID,
		SourceRoot:       canonicalSourceRoot,
		IgnoreDigest:     opts.IgnoreDigest,
		Files:            nextFiles,
	}
	return DiffResult{
		Manifest:        manifest,
		ChangedRelPaths: changed,
		DeletedRelPaths: deleted,
		FallbackToFull:  fallbackToFull,
		FallbackReason:  fallbackReason,
		MtimeRefreshed:  mtimeRefreshed,
		HashedCount:     hashedCount,
	}, nil
}
