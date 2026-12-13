// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package annotation builds the MCP annotations Eshu advertises on its tools.
//
// Every Eshu MCP tool is a read, so ApplyReadOnly sets the same four hints on
// each definition: readOnlyHint true, destructiveHint false, idempotentHint
// true, and openWorldHint false. The title comes from the tool name through
// Title. A tool that writes must not be passed to ApplyReadOnly.
package annotation
