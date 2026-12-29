// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// TypedFileStringSlice mirrors a tolerant string slice: only real strings
// survive, everything else is skipped rather than failing the whole decode,
// and non-arrays decode as absent without an error.
type TypedFileStringSlice = contractsupply.TypedFileStringSlice

// TypedFileImport holds the only import-row keys any of the three readers
// consume: source/name/alias/import_type/lang (JS/TS+Python) plus
// full_import_name (JVM).
type TypedFileImport = contractsupply.TypedFileImport

// TypedFileCall holds the only call-row keys consumed: full_name/name/lang
// (JS/TS+Python) plus inferred_obj_type (JVM).
type TypedFileCall = contractsupply.TypedFileCall

// TypedFileSCIPCall holds the only SCIP-row keys consumed: package,
// package_name, import_source, callee_package, callee_symbol (JS/TS) plus
// callee_name (JVM).
type TypedFileSCIPCall = contractsupply.TypedFileSCIPCall

// TypedFileEntity holds the only entity keys consumed: decorators
// (Python functions/classes buckets).
type TypedFileEntity = contractsupply.TypedFileEntity

// TypedParsedFileData holds the only parsed_file_data keys consumed:
// language/lang plus the five buckets above. Every other parser key is
// skipped by the decoder and never allocated as map/object graphs.
type TypedParsedFileData = contractsupply.TypedParsedFileData

// TypedFilePayload holds the only envelope-payload keys consumed: repo_id,
// repository_id (JS/TS fallback), relative_path (JVM), parsed_file_data.
type TypedFilePayload = contractsupply.TypedFilePayload

// Typed file-payload decoding lives in the storage-layer payload package
// (payloadstore.DecodeTypedFilePayload and friends): only storage
// production code consumes it, and storage cannot import the reducer tree.
// This file keeps the shared typed-view aliases the fold and the evidence
// builders read.
