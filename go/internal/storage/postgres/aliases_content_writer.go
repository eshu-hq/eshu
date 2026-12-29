// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import contentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/content"

// Compatibility aliases for the content subpackage. Existing callers
// keep using the root package surface until a later repoint moves them
// to the subpackage import directly.

// ConfigArtifactDeriver aliases the content subpackage type of the same name.
type ConfigArtifactDeriver = contentstore.ConfigArtifactDeriver

// ContentPolicyRawRowsStore aliases the content subpackage type of the same name.
type ContentPolicyRawRowsStore = contentstore.ContentPolicyRawRowsStore

// ContentStore aliases the content subpackage type of the same name.
type ContentStore = contentstore.ContentStore

// EntityContentRow aliases the content subpackage type of the same name.
type EntityContentRow = contentstore.EntityContentRow

// FileContentRow aliases the content subpackage type of the same name.
type FileContentRow = contentstore.FileContentRow

// ContentWriter aliases the content subpackage type of the same name.
type ContentWriter = contentstore.ContentWriter

// RefDeltaStore aliases the content subpackage type of the same name.
type RefDeltaStore = contentstore.RefDeltaStore

// RefFileDelta aliases the content subpackage type of the same name.
type RefFileDelta = contentstore.RefFileDelta

// NewConfigArtifactWriteDeriver aliases the content subpackage var of the same name.
var NewConfigArtifactWriteDeriver = contentstore.NewConfigArtifactWriteDeriver

// NewContentPolicyRawRowsStore aliases the content subpackage var of the same name.
var NewContentPolicyRawRowsStore = contentstore.NewContentPolicyRawRowsStore

// NewContentWriter aliases the content subpackage var of the same name.
var NewContentWriter = contentstore.NewContentWriter

// NewRefDeltaStore aliases the content subpackage var of the same name.
var NewRefDeltaStore = contentstore.NewRefDeltaStore

// RefDeltaSchemaSQL aliases the content subpackage var of the same name.
var RefDeltaSchemaSQL = contentstore.RefDeltaSchemaSQL
