// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package config serves POST /api/v0/deployment-config/query, returning
// bounded, metadata-only structural entities extracted from Java deployment
// XML, .properties, and Jinja2 server templates while withholding all source
// bodies and secret literals.
package config
