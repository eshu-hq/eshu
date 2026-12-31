// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package bundled embeds the first-party correlation-pack/v1 documents and
// their manifest.yaml so the reducer binary ships them with no runtime file
// dependency.
//
// FS is the only export. The reducer loads it through
// rulepack.LoadEmbedded, which decodes the manifest, validates every pack
// against its grants, and compiles it. An empty manifest (the state before the
// first pack lands) loads as zero packs. This package imports nothing from the
// reducer, so it stays a leaf the loader can depend on.
package bundled
