// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package bundled

import "embed"

// FS holds every file in this directory tree at build time: manifest.yaml and
// each first-party pack document beside it (for example aws/s3_logs_to.yaml).
// The pattern is a directory glob, so a pack added later is embedded without
// editing this file, and an empty bundle still compiles.
//
//go:embed *
var FS embed.FS
